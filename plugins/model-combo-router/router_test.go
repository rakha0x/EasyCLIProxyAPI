package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

const validComboConfig = `enabled: true
combos:
  - name: premium-coding
    strategy: fallback
    models:
      - {provider: codex, model: gpt-5.2-codex}
      - {provider: local, model: glm-4.7}
  - name: budget
    strategy: round-robin
    sticky_limit: 2
    models:
      - {provider: local, model: cheap-a}
      - {provider: local, model: cheap-b}
`

func configuredCombo(t *testing.T, config string, call hostCaller) *comboRouter {
	t.Helper()
	router := newComboRouter(call)
	data, _ := json.Marshal(map[string]any{"schema_version": 6, "config_yaml": []byte(config)})
	if _, err := router.dispatch(pluginabi.MethodPluginRegister, data); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(router.stop)
	return router
}

func catalogFor(pairs ...string) []byte {
	byProvider := map[string][]string{}
	for _, pair := range pairs {
		parts := strings.SplitN(pair, "/", 2)
		if len(parts) != 2 {
			continue
		}
		byProvider[parts[0]] = append(byProvider[parts[0]], parts[1])
	}
	creds := []pluginapi.HostAuthModels{}
	for provider, models := range byProvider {
		creds = append(creds, pluginapi.HostAuthModels{Provider: provider, Models: models})
	}
	data, _ := json.Marshal(pluginapi.HostAuthModelsResponse{Credentials: creds})
	return data
}

func catalogBytes(models ...string) []byte {
	data, _ := json.Marshal(pluginapi.HostAuthModelsResponse{Credentials: []pluginapi.HostAuthModels{{Provider: "local", Models: models}}})
	return data
}

func TestParseConfigurationValid(t *testing.T) {
	cfg, err := parseConfiguration([]byte(validComboConfig))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Combos) != 2 || cfg.Combos[0].Strategy != "fallback" || cfg.Combos[1].StickyLimit != 2 {
		t.Fatalf("unexpected config: %+v", cfg.Combos)
	}
}

func TestParseConfigurationInvalid(t *testing.T) {
	for name, config := range map[string]string{
		"auto":        "enabled: true\ncombos:\n  - {name: auto, models: [{provider: a, model: b}]}\n",
		"duplicate":   "enabled: true\ncombos:\n  - {name: x, models: [{provider: a, model: b}]}\n  - {name: X, models: [{provider: a, model: c}]}\n",
		"strategy":    "enabled: true\ncombos:\n  - {name: x, strategy: smart, models: [{provider: a, model: b}]}\n",
		"empty-model": "enabled: true\ncombos:\n  - {name: x, models: [{provider: a, model: ''}]}\n",
		"recursive":   "enabled: true\ncombos:\n  - {name: x, models: [{provider: a, model: x}]}\n",
		"dup-target":  "enabled: true\ncombos:\n  - {name: x, models: [{provider: a, model: b}, {provider: A, model: B}]}\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseConfiguration([]byte(config)); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestRouteBypassAndHandled(t *testing.T) {
	router := configuredCombo(t, validComboConfig, func(string, []byte) ([]byte, error) {
		return nil, errors.New("must not call")
	})
	for _, model := range []string{"other", "", "PREMIUM-CODING"} {
		if router.route(pluginapi.ModelRouteRequest{RequestedModel: model}).Handled {
			t.Fatalf("model %q must bypass", model)
		}
	}
	got := router.route(pluginapi.ModelRouteRequest{RequestedModel: "premium-coding"})
	if !got.Handled || got.TargetKind != pluginapi.ModelRouteTargetExecutor || got.Target != pluginIdentifier {
		t.Fatalf("unexpected route: %+v", got)
	}
}

func TestRouteDisabledBypass(t *testing.T) {
	router := configuredCombo(t, "enabled: false\n", func(string, []byte) ([]byte, error) {
		return nil, errors.New("must not call")
	})
	if router.route(pluginapi.ModelRouteRequest{RequestedModel: "premium-coding"}).Handled {
		t.Fatal("disabled plugin must bypass")
	}
}

func TestRoundRobinSticky(t *testing.T) {
	router := configuredCombo(t, validComboConfig, nil)
	combo, _ := findCombo(router.config, "budget")
	var got []string
	for range 6 {
		order := router.orderedTargets(router.config, combo)
		got = append(got, order[0].Model)
	}
	want := []string{"cheap-a", "cheap-a", "cheap-b", "cheap-b", "cheap-a", "cheap-a"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("sticky rotation = %v, want %v", got, want)
		}
	}
}

func TestFallbackOrdered(t *testing.T) {
	router := configuredCombo(t, validComboConfig, nil)
	combo, _ := findCombo(router.config, "premium-coding")
	order := router.orderedTargets(router.config, combo)
	if len(order) != 2 || order[0].Model != "gpt-5.2-codex" || order[1].Model != "glm-4.7" {
		t.Fatalf("fallback order changed: %+v", order)
	}
}

func TestShouldFallbackMatrix(t *testing.T) {
	policy := defaultConfiguration().Fallback
	for status, want := range map[int]bool{429: true, 502: true, 503: true, 499: true, 404: false, 422: false} {
		if shouldFallback(status, nil, policy) != want {
			t.Fatalf("status %d: got %v want %v", status, !want, want)
		}
	}
	if !shouldFallback(400, errors.New("prompt is too long for context window"), policy) {
		t.Fatal("context-window 400 must fall back")
	}
	if shouldFallback(400, errors.New("bad request"), policy) {
		t.Fatal("plain 400 must not fall back")
	}
	if !shouldFallback(0, errors.New("quota exhausted"), policy) {
		t.Fatal("quota error must fall back")
	}
	if !shouldFallback(0, errors.New("Post http://127.0.0.1:43117/v1/chat/completions: context canceled"), policy) {
		t.Fatal("string-wrapped context canceled must fall back")
	}
	explicit := policy
	explicit.NoFallbackOnStatus = append(append([]int(nil), policy.NoFallbackOnStatus...), 499)
	if shouldFallback(499, nil, explicit) {
		t.Fatal("explicit 499 opt-out must be honored")
	}
	off := policy
	off.Enabled = false
	if shouldFallback(429, nil, off) {
		t.Fatal("disabled policy must not fall back")
	}
}

func TestExecuteFallsBackOnQuota(t *testing.T) {
	calls := 0
	router := configuredCombo(t, `enabled: true
combos:
  - name: premium-coding
    models:
      - {provider: codex, model: first}
      - {provider: local, model: second}
`, func(method string, data []byte) ([]byte, error) {
		if method == pluginabi.MethodHostAuthModels {
			return catalogFor("codex/first", "local/second"), nil
		}
		calls++
		var req hostExecCall
		if err := json.Unmarshal(data, &req); err != nil {
			t.Fatal(err)
		}
		if req.Model == "first" && req.ForcedProvider == "codex" {
			body, _ := json.Marshal(pluginapi.HostModelExecutionResponse{StatusCode: 429, Body: []byte("quota")})
			return body, nil
		}
		if req.Model == "second" {
			body, _ := json.Marshal(pluginapi.HostModelExecutionResponse{StatusCode: 200, Body: []byte(`{"ok":true}`)})
			return body, nil
		}
		t.Fatalf("unexpected attempt: %+v", req)
		return nil, errors.New("unexpected")
	})
	body, _ := json.Marshal(map[string]any{"model": "premium-coding", "messages": []any{}})
	exec, _ := json.Marshal(rpcExecutorRequest{
		ExecutorRequest: pluginapi.ExecutorRequest{Model: "premium-coding", SourceFormat: "openai", Format: "openai", OriginalRequest: body},
	})
	result, err := router.dispatch(pluginabi.MethodExecutorExecute, exec)
	if err != nil {
		t.Fatal(err)
	}
	resp, ok := result.(pluginapi.ExecutorResponse)
	if !ok || string(resp.Payload) != `{"ok":true}` {
		t.Fatalf("unexpected result: %+v err=%v", result, err)
	}
	if calls != 2 {
		t.Fatalf("expected 2 attempts, got %d", calls)
	}
	meta := resp.Metadata
	if meta["combo"] != "premium-coding" || meta["selected_model"] != "local/second" {
		t.Fatalf("unexpected metadata: %+v", meta)
	}
}

func TestExecuteStopsOnTerminal(t *testing.T) {
	calls := 0
	router := configuredCombo(t, `enabled: true
combos:
  - name: c
    models:
      - {provider: a, model: first}
      - {provider: b, model: second}
`, func(method string, data []byte) ([]byte, error) {
		if method == pluginabi.MethodHostAuthModels {
			return catalogFor("a/first", "b/second"), nil
		}
		calls++
		body, _ := json.Marshal(pluginapi.HostModelExecutionResponse{StatusCode: 404, Body: []byte("nope")})
		return body, nil
	})
	body, _ := json.Marshal(map[string]any{"model": "c"})
	exec, _ := json.Marshal(rpcExecutorRequest{
		ExecutorRequest: pluginapi.ExecutorRequest{Model: "c", SourceFormat: "openai", Format: "openai", OriginalRequest: body},
	})
	if _, err := router.dispatch(pluginabi.MethodExecutorExecute, exec); err == nil {
		t.Fatal("expected terminal error")
	}
	if calls != 1 {
		t.Fatalf("terminal status must stop the chain, calls=%d", calls)
	}
}

func TestExecuteCooldownSkipsPrimary(t *testing.T) {
	var first string
	router := configuredCombo(t, `enabled: true
combos:
  - name: c
    models:
      - {provider: a, model: first}
      - {provider: b, model: second}
`, func(method string, data []byte) ([]byte, error) {
		if method == pluginabi.MethodHostAuthModels {
			return catalogFor("a/first", "b/second"), nil
		}
		var req hostExecCall
		_ = json.Unmarshal(data, &req)
		if first == "" {
			first = req.Model
		}
		body, _ := json.Marshal(pluginapi.HostModelExecutionResponse{StatusCode: 429, Body: []byte("quota")})
		return body, nil
	})
	body, _ := json.Marshal(map[string]any{"model": "c"})
	mkExec := func() []byte {
		exec, _ := json.Marshal(rpcExecutorRequest{
			ExecutorRequest: pluginapi.ExecutorRequest{Model: "c", SourceFormat: "openai", Format: "openai", OriginalRequest: append([]byte(nil), body...)},
		})
		return exec
	}
	_, _ = router.dispatch(pluginabi.MethodExecutorExecute, mkExec())
	first = ""
	_, _ = router.dispatch(pluginabi.MethodExecutorExecute, mkExec())
	if first == "first" {
		t.Fatal("primary on cooldown must be skipped")
	}
	if !strings.Contains(first, "second") {
		t.Fatalf("expected fallback attempt, got %q", first)
	}
}

func TestRegistrationDeclaresExecutorFormats(t *testing.T) {
	reg := registration()
	data, err := json.Marshal(reg)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Capabilities map[string]any `json:"capabilities"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Capabilities["executor"] != true || decoded.Capabilities["model_router"] != true {
		t.Fatalf("capabilities missing: %+v", decoded.Capabilities)
	}
	for _, key := range []string{"executor_input_formats", "executor_output_formats"} {
		raw, ok := decoded.Capabilities[key]
		if !ok {
			t.Fatalf("%s missing", key)
		}
		items, ok := raw.([]any)
		if !ok || len(items) == 0 {
			t.Fatalf("%s must be a nonempty list, got %#v", key, raw)
		}
	}
}

func TestFilterAttemptsKeepsProviderPrefixTargets(t *testing.T) {
	// Host registers acp/ models under its own provider key; the combo target
	// uses the acp/ model prefix as provider. Exact-only comparison dropped
	// the primary, leaving no candidate to fall back to.
	catalog := map[string]bool{
		"openai-compatible-ecpa-antigravity-acp/acp/claude-sonnet-5-5-low": true,
		"codex/gpt-5.2": true,
	}
	attempts := []comboTarget{
		{Provider: "acp", Model: "claude-sonnet-5-5-low"},
		{Provider: "codex", Model: "gpt-5.2"},
	}
	got := filterAttempts(catalog, attempts)
	if len(got) != 2 {
		t.Fatalf("expected both candidates kept, got %+v", got)
	}
	if got[0] != attempts[0] || got[1] != attempts[1] {
		t.Fatalf("order must be preserved, got %+v", got)
	}
	if got := filterAttempts(catalog, []comboTarget{{Provider: "nope", Model: "missing"}}); len(got) != 0 {
		t.Fatalf("unregistered candidate must be dropped, got %+v", got)
	}
}

func TestNormalizeRestoresEmptyFallbackLists(t *testing.T) {
	cfg, err := parseConfiguration([]byte(`enabled: true
combos:
  - name: c
    models:
      - {provider: a, model: first}
      - {provider: b, model: second}
fallback:
  enabled: true
  cooldown_seconds: 60
  fallback_on_status: []
  no_fallback_on_status: []
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Fallback.FallbackOnStatus) == 0 || len(cfg.Fallback.NoFallbackOnStatus) == 0 {
		t.Fatalf("empty saved lists must be restored to defaults, got %+v", cfg.Fallback)
	}
	if !shouldFallback(499, nil, cfg.Fallback) || !shouldFallback(429, nil, cfg.Fallback) {
		t.Fatal("restored defaults must cover 499 and 429")
	}
}

func TestConcurrencySlotsAboveEightAndBusyLimit(t *testing.T) {
	started := make(chan struct{}, defaultMaxConcurrency)
	release := make(chan struct{})

	router := newComboRouter(func(method string, data []byte) ([]byte, error) {
		switch method {
		case pluginabi.MethodHostAuthModels:
			return []byte(`{"credentials":[]}`), nil
		case pluginabi.MethodHostModelExecute:
			started <- struct{}{}
			<-release
			return json.Marshal(pluginapi.HostModelExecutionResponse{
				StatusCode: 200,
				Body:       []byte(`{"id":"ok"}`),
			})
		default:
			return nil, nil
		}
	})
	router.config = configuration{
		Enabled: true,
		Combos: []combo{{
			Name:     "scout",
			Strategy: "fallback",
			Models:   []comboTarget{{Provider: "p", Model: "m"}},
		}},
	}

	reqBytes, err := json.Marshal(rpcExecutorRequest{
		ExecutorRequest: pluginapi.ExecutorRequest{
			Model:   "scout",
			Payload: []byte(`{"model":"scout"}`),
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	errs := make(chan error, defaultMaxConcurrency)
	for i := 0; i < defaultMaxConcurrency; i++ {
		go func() {
			_, errExec := router.execute(reqBytes)
			errs <- errExec
		}()
	}

	for i := 0; i < defaultMaxConcurrency; i++ {
		<-started
	}

	_, errBusy := router.execute(reqBytes)
	if errBusy == nil || errBusy.Error() != "model-combo-router is busy" {
		close(release)
		t.Fatalf("expected busy error when all %d slots are occupied, got %v", defaultMaxConcurrency, errBusy)
	}

	close(release)
	for i := 0; i < defaultMaxConcurrency; i++ {
		if errExec := <-errs; errExec != nil {
			t.Fatalf("unexpected error from concurrent execute: %v", errExec)
		}
	}
}
