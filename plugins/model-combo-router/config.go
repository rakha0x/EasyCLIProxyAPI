package main

import (
	"fmt"
	"net/http"
	"strings"

	"gopkg.in/yaml.v3"
)

var defaultFallbackOnStatus = []int{401, 403, 408, 409, 429, 499, 500, 502, 503, 504}
var defaultNoFallbackOnStatus = []int{400, 404, 422}

// defaultFallbackTimeoutSeconds bounds one candidate attempt. It sits well
// below the 100s Cloudflare cap so a stalled primary still leaves room for #2.
const defaultFallbackTimeoutSeconds = 60

const defaultFallbackCooldownSeconds = 60

// comboTarget is one provider/model candidate inside a combo.
type comboTarget struct {
	Provider string `yaml:"provider" json:"provider"`
	Model    string `yaml:"model" json:"model"`
}

type combo struct {
	Name        string        `yaml:"name" json:"name"`
	Strategy    string        `yaml:"strategy" json:"strategy"`
	StickyLimit int           `yaml:"sticky_limit" json:"sticky_limit"`
	Models      []comboTarget `yaml:"models" json:"models"`
}

type fallbackSettings struct {
	Enabled            bool  `yaml:"enabled" json:"enabled"`
	FallbackOnStatus   []int `yaml:"fallback_on_status" json:"fallback_on_status"`
	NoFallbackOnStatus []int `yaml:"no_fallback_on_status" json:"no_fallback_on_status"`
	CooldownSeconds    int   `yaml:"cooldown_seconds" json:"cooldown_seconds"`
	// TimeoutSeconds bounds one candidate attempt (0 = disabled).
	// Streaming attempts are bounded until the first payload chunk only;
	// a slow-but-emitting stream is never killed mid-generation.
	TimeoutSeconds int `yaml:"timeout_seconds" json:"timeout_seconds"`
}

type configuration struct {
	Enabled  bool             `yaml:"enabled" json:"enabled"`
	Priority int              `yaml:"priority" json:"priority"`
	Combos   []combo          `yaml:"combos" json:"combos"`
	Fallback fallbackSettings `yaml:"fallback" json:"fallback"`
}

func defaultConfiguration() configuration {
	return configuration{
		Fallback: fallbackSettings{
			Enabled:            true,
			FallbackOnStatus:   append([]int(nil), defaultFallbackOnStatus...),
			NoFallbackOnStatus: append([]int(nil), defaultNoFallbackOnStatus...),
			CooldownSeconds:    defaultFallbackCooldownSeconds,
			TimeoutSeconds:     defaultFallbackTimeoutSeconds,
		},
	}
}

func parseConfiguration(data []byte) (configuration, error) {
	cfg := defaultConfiguration()
	if strings.TrimSpace(string(data)) != "" {
		if err := yaml.Unmarshal(data, &cfg); err != nil {
			return configuration{}, fmt.Errorf("invalid model-combo-router config: %w", err)
		}
	}
	normalizeConfiguration(&cfg)
	if err := validateConfiguration(cfg); err != nil {
		return configuration{}, err
	}
	return cfg, nil
}

func normalizeConfiguration(cfg *configuration) {
	if cfg == nil {
		return
	}
	for i := range cfg.Combos {
		c := &cfg.Combos[i]
		c.Name = strings.TrimSpace(c.Name)
		c.Strategy = strings.ToLower(strings.TrimSpace(c.Strategy))
		if c.Strategy == "" {
			c.Strategy = "fallback"
		}
		if c.StickyLimit <= 0 {
			c.StickyLimit = 1
		}
		for j := range c.Models {
			c.Models[j].Provider = strings.TrimSpace(c.Models[j].Provider)
			c.Models[j].Model = strings.TrimSpace(c.Models[j].Model)
		}
	}
	// Older UI saves wrote explicit empty status lists, which yaml-unmarshal
	// keeps as-is and would silently disable status-based fallback. An empty
	// list with fallback enabled means "defaults", not "nothing retries".
	if cfg.Fallback.Enabled {
		if len(cfg.Fallback.FallbackOnStatus) == 0 {
			cfg.Fallback.FallbackOnStatus = append([]int(nil), defaultFallbackOnStatus...)
		}
		if len(cfg.Fallback.NoFallbackOnStatus) == 0 {
			cfg.Fallback.NoFallbackOnStatus = append([]int(nil), defaultNoFallbackOnStatus...)
		}
	}
}

func validateConfiguration(cfg configuration) error {
	if !cfg.Enabled {
		return nil
	}
	if err := validateStatusCodes("fallback.fallback_on_status", cfg.Fallback.FallbackOnStatus); err != nil {
		return err
	}
	if err := validateStatusCodes("fallback.no_fallback_on_status", cfg.Fallback.NoFallbackOnStatus); err != nil {
		return err
	}
	if cfg.Fallback.CooldownSeconds < 0 {
		return fmt.Errorf("fallback.cooldown_seconds must be >= 0")
	}
	if cfg.Fallback.TimeoutSeconds < 0 || cfg.Fallback.TimeoutSeconds > 3600 {
		return fmt.Errorf("fallback.timeout_seconds must be 0 (disabled) or 1..3600")
	}
	seen := map[string]bool{}
	for i, c := range cfg.Combos {
		prefix := fmt.Sprintf("model-combo-router combos[%d]", i)
		if c.Name == "" || strings.TrimSpace(c.Name) != c.Name || len(c.Name) > 128 {
			return fmt.Errorf("%s requires a nonempty model identifier (max 128 characters)", prefix)
		}
		if strings.EqualFold(c.Name, "auto") {
			return fmt.Errorf("%s name auto is reserved by the kernel", prefix)
		}
		lower := strings.ToLower(c.Name)
		if seen[lower] {
			return fmt.Errorf("%s duplicates combo name %q", prefix, c.Name)
		}
		seen[lower] = true
		if c.Strategy != "fallback" && c.Strategy != "round-robin" {
			return fmt.Errorf("%s strategy must be fallback or round-robin", prefix)
		}
		if len(c.Models) == 0 {
			return fmt.Errorf("%s requires at least one model", prefix)
		}
		if len(c.Models) > 32 {
			return fmt.Errorf("%s allows at most 32 models", prefix)
		}
		dup := map[string]bool{}
		for _, m := range c.Models {
			if m.Provider == "" || m.Model == "" {
				return fmt.Errorf("%s targets require provider and model", prefix)
			}
			if strings.EqualFold(m.Model, c.Name) {
				return fmt.Errorf("%s target model must not equal the combo name (recursion)", prefix)
			}
			key := strings.ToLower(m.Provider + "/" + m.Model)
			if dup[key] {
				return fmt.Errorf("%s duplicates target %q", prefix, m.Provider+"/"+m.Model)
			}
			dup[key] = true
		}
	}
	return nil
}

func validateStatusCodes(field string, codes []int) error {
	for _, code := range codes {
		if code < http.StatusContinue || code > 599 {
			return fmt.Errorf("%s contains invalid HTTP status %d", field, code)
		}
	}
	return nil
}

func findCombo(cfg configuration, name string) (combo, bool) {
	name = strings.TrimSpace(name)
	for _, c := range cfg.Combos {
		if c.Name == name {
			return c, true
		}
	}
	return combo{}, false
}
