package main

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"sort"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

//go:embed web/console.html
var consoleHTML []byte

const (
	consoleBasePath     = "/plugins/model-combo-router"
	consoleResourcePath = "/v0/resource/plugins/model-combo-router/console"
	statusRoutePath     = "/v0/management/plugins/model-combo-router/status"
	validateRoutePath   = "/v0/management/plugins/model-combo-router/validate"
)

type validateResponse struct {
	OK     bool           `json:"ok"`
	Config *configuration `json:"config,omitempty"`
	Error  string         `json:"error,omitempty"`
}

type consoleStatusResponse struct {
	Enabled    bool             `json:"enabled"`
	Priority   int              `json:"priority"`
	Combos     []combo          `json:"combos"`
	Fallback   fallbackSettings `json:"fallback"`
	Candidates []string         `json:"candidates"`
}

func (r *comboRouter) managementRegister() pluginapi.ManagementRegistrationResponse {
	return pluginapi.ManagementRegistrationResponse{
		Resources: []pluginapi.ResourceRoute{
			{
				Path:        "/console",
				Menu:        "Model Combos",
				Description: "Manage model combos, fallback policy, and live candidate status.",
			},
		},
		Routes: []pluginapi.ManagementRoute{
			{
				Method: http.MethodGet,
				Path:   consoleBasePath + "/status",
			},
			{
				Method: http.MethodPost,
				Path:   consoleBasePath + "/validate",
			},
		},
	}
}

func (r *comboRouter) managementHandle(data []byte) (any, error) {
	var req pluginapi.ManagementRequest
	if err := json.Unmarshal(data, &req); err != nil {
		return nil, err
	}
	path := strings.TrimSpace(req.Path)
	if idx := strings.IndexByte(path, '?'); idx >= 0 {
		path = path[:idx]
	}
	path = strings.TrimRight(path, "/")

	switch {
	case strings.EqualFold(req.Method, http.MethodGet):
		switch {
		case path == consoleResourcePath || path == "/console":
			html := strings.ReplaceAll(string(consoleHTML), "__BASE__", consoleBasePath)
			return pluginapi.ManagementResponse{
				StatusCode: http.StatusOK,
				Headers: http.Header{
					"Content-Type":  {"text/html; charset=utf-8"},
					"Cache-Control": {"no-store"},
				},
				Body: []byte(html),
			}, nil
		case path == statusRoutePath || path == "/status" || path == consoleBasePath+"/status":
			return r.handleStatus(), nil
		}
	case strings.EqualFold(req.Method, http.MethodPost):
		if path == validateRoutePath || path == "/validate" || path == consoleBasePath+"/validate" {
			return handleValidate(req.Body), nil
		}
	}

	return pluginapi.ManagementResponse{
		StatusCode: http.StatusNotFound,
		Headers: http.Header{
			"Content-Type": {"application/json; charset=utf-8"},
		},
		Body: []byte(`{"ok":false,"error":"not found"}`),
	}, nil
}

func handleValidate(body []byte) pluginapi.ManagementResponse {
	cfg, err := parseConfiguration(body)
	if err != nil {
		return jsonManagementResponse(http.StatusBadRequest, validateResponse{
			OK:    false,
			Error: err.Error(),
		})
	}
	if cfg.Combos == nil {
		cfg.Combos = []combo{}
	}
	return jsonManagementResponse(http.StatusOK, validateResponse{
		OK:     true,
		Config: &cfg,
	})
}

func jsonManagementResponse(status int, payload any) pluginapi.ManagementResponse {
	body, err := json.Marshal(payload)
	if err != nil {
		return pluginapi.ManagementResponse{
			StatusCode: http.StatusInternalServerError,
			Headers: http.Header{
				"Content-Type": {"application/json; charset=utf-8"},
			},
			Body: []byte(`{"ok":false,"error":"failed to marshal response"}`),
		}
	}
	return pluginapi.ManagementResponse{
		StatusCode: status,
		Headers: http.Header{
			"Content-Type":  {"application/json; charset=utf-8"},
			"Cache-Control": {"no-store"},
		},
		Body: body,
	}
}

func (r *comboRouter) handleStatus() pluginapi.ManagementResponse {
	r.mu.Lock()
	cfg := r.config
	r.mu.Unlock()

	normalizeConfiguration(&cfg)

	combos := make([]combo, len(cfg.Combos))
	for i, c := range cfg.Combos {
		models := make([]comboTarget, len(c.Models))
		copy(models, c.Models)
		c.Models = models
		combos[i] = c
	}

	fb := cfg.Fallback
	if fb.FallbackOnStatus == nil {
		fb.FallbackOnStatus = []int{}
	}
	if fb.NoFallbackOnStatus == nil {
		fb.NoFallbackOnStatus = []int{}
	}

	candidates := []string{}
	if cat := r.catalog(); len(cat) > 0 {
		candidates = make([]string, 0, len(cat))
		for k := range cat {
			candidates = append(candidates, k)
		}
		sort.Strings(candidates)
	}

	payload := consoleStatusResponse{
		Enabled:    cfg.Enabled,
		Priority:   cfg.Priority,
		Combos:     combos,
		Fallback:   fb,
		Candidates: candidates,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return pluginapi.ManagementResponse{
			StatusCode: http.StatusInternalServerError,
			Headers: http.Header{
				"Content-Type": {"application/json; charset=utf-8"},
			},
			Body: []byte(`{"ok":false,"error":"failed to marshal status"}`),
		}
	}
	return pluginapi.ManagementResponse{
		StatusCode: http.StatusOK,
		Headers: http.Header{
			"Content-Type":  {"application/json; charset=utf-8"},
			"Cache-Control": {"no-store"},
		},
		Body: body,
	}
}
