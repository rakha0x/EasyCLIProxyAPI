package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestRegistrationIncludesManagementAPI(t *testing.T) {
	regBytes, err := json.Marshal(registration())
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Capabilities map[string]any `json:"capabilities"`
	}
	if err := json.Unmarshal(regBytes, &decoded); err != nil {
		t.Fatal(err)
	}
	if got, ok := decoded.Capabilities["management_api"].(bool); !ok || !got {
		t.Fatalf("expected capabilities.management_api=true, got %v", decoded.Capabilities["management_api"])
	}
}

func TestManagementRegister(t *testing.T) {
	router := configuredCombo(t, validComboConfig, nil)
	raw, err := router.dispatch(pluginabi.MethodManagementRegister, []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	resp, ok := raw.(pluginapi.ManagementRegistrationResponse)
	if !ok {
		t.Fatalf("expected ManagementRegistrationResponse, got %T", raw)
	}
	if len(resp.Resources) != 1 {
		t.Fatalf("expected 1 resource, got %d", len(resp.Resources))
	}
	res := resp.Resources[0]
	if res.Path != "/console" || res.Menu != "Model Combos" || res.Description == "" {
		t.Fatalf("unexpected resource: %+v", res)
	}
	if len(resp.Routes) != 2 {
		t.Fatalf("expected 2 routes, got %+v", resp.Routes)
	}
	if resp.Routes[0].Method != http.MethodGet || resp.Routes[0].Path != "/plugins/model-combo-router/status" {
		t.Fatalf("unexpected first route: %+v", resp.Routes[0])
	}
	if resp.Routes[1].Method != http.MethodPost || resp.Routes[1].Path != "/plugins/model-combo-router/validate" {
		t.Fatalf("unexpected second route: %+v", resp.Routes[1])
	}
}

func TestManagementHandleConsoleHTML(t *testing.T) {
	router := configuredCombo(t, validComboConfig, nil)
	for _, path := range []string{
		"/v0/resource/plugins/model-combo-router/console",
		"/v0/resource/plugins/model-combo-router/console/",
		"/console",
	} {
		reqBytes, _ := json.Marshal(pluginapi.ManagementRequest{
			Method: http.MethodGet,
			Path:   path,
		})
		raw, err := router.dispatch(pluginabi.MethodManagementHandle, reqBytes)
		if err != nil {
			t.Fatalf("path %s failed: %v", path, err)
		}
		resp, ok := raw.(pluginapi.ManagementResponse)
		if !ok {
			t.Fatalf("expected ManagementResponse, got %T", raw)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("path %s: expected 200, got %d", path, resp.StatusCode)
		}
		if ct := resp.Headers.Get("Content-Type"); ct != "text/html; charset=utf-8" {
			t.Fatalf("path %s: unexpected Content-Type %q", path, ct)
		}
		if cc := resp.Headers.Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("path %s: unexpected Cache-Control %q", path, cc)
		}
		body := string(resp.Body)
		if !strings.Contains(body, "Model Combos") {
			t.Fatalf("path %s: expected HTML body to contain Model Combos", path)
		}
		if strings.Contains(body, `const RAW_BASE = "__BASE__"`) {
			t.Fatalf("path %s: expected __BASE__ placeholder to be replaced", path)
		}
		if !strings.Contains(body, "/plugins/model-combo-router") {
			t.Fatalf("path %s: expected replaced base /plugins/model-combo-router", path)
		}
		if strings.Contains(body, "/v0/resource/plugins/model-combo-router/api/") || strings.Contains(body, `"/v0/resource" + BASE + "/api/`) {
			t.Fatalf("path %s: unexpected /v0/resource API fetch string in HTML", path)
		}
	}
}

func TestManagementHandleStatusJSON(t *testing.T) {
	t.Run("with candidates via /v0/management/plugins/model-combo-router/status", func(t *testing.T) {
		router := configuredCombo(t, validComboConfig, func(method string, data []byte) ([]byte, error) {
			if method == pluginabi.MethodHostAuthModels {
				return catalogFor("codex/gpt-5.2-codex", "local/glm-4.7"), nil
			}
			return nil, nil
		})
		reqBytes, _ := json.Marshal(pluginapi.ManagementRequest{
			Method: http.MethodGet,
			Path:   "/v0/management/plugins/model-combo-router/status",
		})
		raw, err := router.dispatch(pluginabi.MethodManagementHandle, reqBytes)
		if err != nil {
			t.Fatal(err)
		}
		resp := raw.(pluginapi.ManagementResponse)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200, got %d", resp.StatusCode)
		}
		if ct := resp.Headers.Get("Content-Type"); ct != "application/json; charset=utf-8" {
			t.Fatalf("unexpected Content-Type %q", ct)
		}
		var status consoleStatusResponse
		if err := json.Unmarshal(resp.Body, &status); err != nil {
			t.Fatal(err)
		}
		if !status.Enabled || len(status.Combos) != 2 {
			t.Fatalf("unexpected status payload: %+v", status)
		}
		if len(status.Candidates) != 2 || status.Candidates[0] != "codex/gpt-5.2-codex" || status.Candidates[1] != "local/glm-4.7" {
			t.Fatalf("unexpected candidates: %v", status.Candidates)
		}
	})

	t.Run("nil catalog returns empty candidates slice via bare /status", func(t *testing.T) {
		router := configuredCombo(t, validComboConfig, nil)
		reqBytes, _ := json.Marshal(pluginapi.ManagementRequest{
			Method: http.MethodGet,
			Path:   "/status",
		})
		raw, err := router.dispatch(pluginabi.MethodManagementHandle, reqBytes)
		if err != nil {
			t.Fatal(err)
		}
		resp := raw.(pluginapi.ManagementResponse)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200, got %d", resp.StatusCode)
		}
		var bodyMap map[string]any
		if err := json.Unmarshal(resp.Body, &bodyMap); err != nil {
			t.Fatal(err)
		}
		cands, ok := bodyMap["candidates"].([]any)
		if !ok || len(cands) != 0 {
			t.Fatalf("expected empty JSON array for candidates, got %#v", bodyMap["candidates"])
		}
	})
}

func TestManagementHandleValidate(t *testing.T) {
	router := configuredCombo(t, validComboConfig, nil)

	t.Run("valid JSON config", func(t *testing.T) {
		reqBytes, _ := json.Marshal(pluginapi.ManagementRequest{
			Method: http.MethodPost,
			Path:   "/v0/management/plugins/model-combo-router/validate",
			Body: []byte(`{
				"enabled": true,
				"priority": 10,
				"combos": [{
					"name": "coding",
					"models": [{"provider": "codex", "model": "gpt-5.2-codex"}]
				}]
			}`),
		})
		raw, err := router.dispatch(pluginabi.MethodManagementHandle, reqBytes)
		if err != nil {
			t.Fatal(err)
		}
		resp := raw.(pluginapi.ManagementResponse)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200, got %d (%s)", resp.StatusCode, string(resp.Body))
		}
		var out validateResponse
		if err := json.Unmarshal(resp.Body, &out); err != nil {
			t.Fatal(err)
		}
		if !out.OK || out.Config == nil || len(out.Config.Combos) != 1 {
			t.Fatalf("unexpected validate response: %+v", out)
		}
		if out.Config.Combos[0].Strategy != "fallback" || out.Config.Combos[0].StickyLimit != 1 {
			t.Fatalf("expected normalized defaults, got %+v", out.Config.Combos[0])
		}
	})

	tooManyTargets := make([]comboTarget, 33)
	for i := range tooManyTargets {
		tooManyTargets[i] = comboTarget{Provider: "codex", Model: string(rune('a'+i/26)) + string(rune('a'+i%26))}
	}
	tooManyJSON, _ := json.Marshal(configuration{
		Enabled: true,
		Combos: []combo{{
			Name:   "big",
			Models: tooManyTargets,
		}},
	})

	for _, tc := range []struct {
		name string
		body []byte
	}{
		{
			name: "reserved auto name",
			body: []byte(`{"enabled":true,"combos":[{"name":"auto","models":[{"provider":"codex","model":"gpt-5.2-codex"}]}]}`),
		},
		{
			name: "duplicate combo name",
			body: []byte(`{"enabled":true,"combos":[{"name":"dup","models":[{"provider":"codex","model":"a"}]},{"name":"DUP","models":[{"provider":"codex","model":"b"}]}]}`),
		},
		{
			name: "recursion target equals combo name",
			body: []byte(`{"enabled":true,"combos":[{"name":"loop","models":[{"provider":"codex","model":"loop"}]}]}`),
		},
		{
			name: "more than 32 targets",
			body: tooManyJSON,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reqBytes, _ := json.Marshal(pluginapi.ManagementRequest{
				Method: http.MethodPost,
				Path:   "/v0/management/plugins/model-combo-router/validate",
				Body:   tc.body,
			})
			raw, err := router.dispatch(pluginabi.MethodManagementHandle, reqBytes)
			if err != nil {
				t.Fatal(err)
			}
			resp := raw.(pluginapi.ManagementResponse)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d (%s)", resp.StatusCode, string(resp.Body))
			}
			var out validateResponse
			if err := json.Unmarshal(resp.Body, &out); err != nil {
				t.Fatal(err)
			}
			if out.OK || out.Error == "" {
				t.Fatalf("expected ok=false with error, got %+v", out)
			}
		})
	}
}

func TestManagementHandleNotFound(t *testing.T) {
	router := configuredCombo(t, validComboConfig, nil)
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/v0/resource/plugins/model-combo-router/unknown"},
		{http.MethodGet, "/v0/resource/plugins/model-combo-router/api/state"},
		{http.MethodPost, "/v0/resource/plugins/model-combo-router/api/validate"},
		{http.MethodPost, "/v0/resource/plugins/model-combo-router/console"},
		{http.MethodPost, "/v0/management/plugins/model-combo-router/status"},
	} {
		reqBytes, _ := json.Marshal(pluginapi.ManagementRequest{
			Method: tc.method,
			Path:   tc.path,
		})
		raw, err := router.dispatch(pluginabi.MethodManagementHandle, reqBytes)
		if err != nil {
			t.Fatalf("%s %s failed: %v", tc.method, tc.path, err)
		}
		resp := raw.(pluginapi.ManagementResponse)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s %s: expected 404, got %d", tc.method, tc.path, resp.StatusCode)
		}
		if string(resp.Body) != `{"ok":false,"error":"not found"}` {
			t.Fatalf("%s %s: unexpected body %q", tc.method, tc.path, string(resp.Body))
		}
	}
}
