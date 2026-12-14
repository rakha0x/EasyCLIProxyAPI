package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestExecuteFallsBackOn499(t *testing.T) {
	// Case A: HTTP 499 + context-canceled body on #1, success on #2
	calls := 0
	router := configuredCombo(t, "enabled: true\ncombos:\n  - name: c\n    models:\n      - {provider: a, model: first}\n      - {provider: b, model: second}\n", func(method string, data []byte) ([]byte, error) {
		if method == pluginabi.MethodHostAuthModels {
			return catalogFor("a/first", "b/second"), nil
		}
		calls++
		var req hostExecCall
		_ = json.Unmarshal(data, &req)
		if req.Model == "first" {
			body, _ := json.Marshal(pluginapi.HostModelExecutionResponse{StatusCode: 499, Body: []byte("context canceled")})
			return body, nil
		}
		body, _ := json.Marshal(pluginapi.HostModelExecutionResponse{StatusCode: 200, Body: []byte(`{"ok":true}`)})
		return body, nil
	})
	body, _ := json.Marshal(map[string]any{"model": "c"})
	exec, _ := json.Marshal(rpcExecutorRequest{
		ExecutorRequest: pluginapi.ExecutorRequest{Model: "c", SourceFormat: "openai", Format: "openai", OriginalRequest: body},
	})
	_, err := router.dispatch(pluginabi.MethodExecutorExecute, exec)
	t.Logf("caseA calls=%d err=%v", calls, err)
	if calls != 2 {
		t.Errorf("CASE A RED: expected fallback to #2 (calls=2), got calls=%d err=%v", calls, err)
	}

	// Case B: transport error wrapping context.Canceled on #1
	callsB := 0
	routerB := configuredCombo(t, "enabled: true\ncombos:\n  - name: c\n    models:\n      - {provider: a, model: first}\n      - {provider: b, model: second}\n", func(method string, data []byte) ([]byte, error) {
		if method == pluginabi.MethodHostAuthModels {
			return catalogFor("a/first", "b/second"), nil
		}
		callsB++
		var req hostExecCall
		_ = json.Unmarshal(data, &req)
		if req.Model == "first" {
			return nil, context.Canceled
		}
		body, _ := json.Marshal(pluginapi.HostModelExecutionResponse{StatusCode: 200, Body: []byte(`{"ok":true}`)})
		return body, nil
	})
	_, errB := routerB.dispatch(pluginabi.MethodExecutorExecute, exec)
	t.Logf("caseB calls=%d err=%v", callsB, errB)
	if callsB != 2 {
		t.Errorf("CASE B RED: expected fallback to #2 (calls=2), got calls=%d err=%v", callsB, errB)
	}

	// Direct gate probes
	policy := defaultConfiguration().Fallback
	t.Logf("statusPattern on transport msg: %q", statusPattern.FindStringSubmatch("Post http://127.0.0.1:43117/v1/chat/completions: context canceled"))
	t.Logf("statusFromError ctx-canceled-msg=%d", statusFromError(errors.New("Post http://127.0.0.1:43117/v1/chat/completions: context canceled")))
	t.Logf("statusFromError context.Canceled=%d", statusFromError(context.Canceled))
	t.Logf("shouldFallback(499, ctxErr)=%v", shouldFallback(499, statusError{status: 499, message: "host model a/first returned status 499: context canceled"}, policy))
	t.Logf("shouldFallback(0, context.Canceled)=%v", shouldFallback(0, context.Canceled, policy))
}

func TestExecuteFallsBackOnTimeout(t *testing.T) {
	combo := `enabled: true
combos:
  - name: c
    models:
      - {provider: a, model: first}
      - {provider: b, model: second}
fallback:
  enabled: true
  timeout_seconds: 1
`
	calls := 0
	var callsMu sync.Mutex
	router := configuredCombo(t, combo, func(method string, data []byte) ([]byte, error) {
		if method == pluginabi.MethodHostAuthModels {
			return catalogFor("a/first", "b/second"), nil
		}
		callsMu.Lock()
		calls++
		callsMu.Unlock()
		var req hostExecCall
		_ = json.Unmarshal(data, &req)
		if req.Model == "first" {
			time.Sleep(3 * time.Second) // exceeds the 1s attempt timeout
			body, _ := json.Marshal(pluginapi.HostModelExecutionResponse{StatusCode: 200, Body: []byte(`{"slow":true}`)})
			return body, nil
		}
		body, _ := json.Marshal(pluginapi.HostModelExecutionResponse{StatusCode: 200, Body: []byte(`{"ok":true}`)})
		return body, nil
	})
	body, _ := json.Marshal(map[string]any{"model": "c"})
	exec, _ := json.Marshal(rpcExecutorRequest{
		ExecutorRequest: pluginapi.ExecutorRequest{Model: "c", SourceFormat: "openai", Format: "openai", OriginalRequest: body},
	})
	result, err := router.dispatch(pluginabi.MethodExecutorExecute, exec)
	if err != nil {
		callsMu.Lock()
		t.Fatalf("expected fallback success, got err=%v (calls=%d)", err, calls)
		callsMu.Unlock()
	}
	resp, ok := result.(pluginapi.ExecutorResponse)
	if !ok || string(resp.Payload) != `{"ok":true}` {
		t.Fatalf("expected #2 payload, got %+v", result)
	}
	callsMu.Lock()
	if calls != 2 {
		t.Fatalf("expected fallback to #2 (calls=2), got calls=%d", calls)
	}
	callsMu.Unlock()
}

func TestExecuteTimeoutDisabledStillWaits(t *testing.T) {
	combo := `enabled: true
combos:
  - name: c
    models:
      - {provider: a, model: first}
      - {provider: b, model: second}
fallback:
  enabled: true
  timeout_seconds: 0
`
	calls := 0
	router := configuredCombo(t, combo, func(method string, data []byte) ([]byte, error) {
		if method == pluginabi.MethodHostAuthModels {
			return catalogFor("a/first", "b/second"), nil
		}
		calls++
		time.Sleep(300 * time.Millisecond)
		body, _ := json.Marshal(pluginapi.HostModelExecutionResponse{StatusCode: 200, Body: []byte(`{"slow":true}`)})
		return body, nil
	})
	body, _ := json.Marshal(map[string]any{"model": "c"})
	exec, _ := json.Marshal(rpcExecutorRequest{
		ExecutorRequest: pluginapi.ExecutorRequest{Model: "c", SourceFormat: "openai", Format: "openai", OriginalRequest: body},
	})
	result, err := router.dispatch(pluginabi.MethodExecutorExecute, exec)
	if err != nil {
		t.Fatalf("disabled timeout must not interrupt #1: err=%v", err)
	}
	resp, ok := result.(pluginapi.ExecutorResponse)
	if !ok || string(resp.Payload) != `{"slow":true}` {
		t.Fatalf("expected #1 payload, got %+v", result)
	}
	if calls != 1 {
		t.Fatalf("expected no fallback (calls=1), got calls=%d", calls)
	}
}

func TestSingleModelComboSkipsTimeout(t *testing.T) {
	combo := `enabled: true
combos:
  - name: single
    models:
      - {provider: a, model: only}
fallback:
  enabled: true
  timeout_seconds: 1
`
	calls := 0
	router := configuredCombo(t, combo, func(method string, data []byte) ([]byte, error) {
		if method == pluginabi.MethodHostAuthModels {
			return catalogFor("a/only"), nil
		}
		calls++
		time.Sleep(1500 * time.Millisecond)
		body, _ := json.Marshal(pluginapi.HostModelExecutionResponse{StatusCode: 200, Body: []byte(`{"ok":true}`)})
		return body, nil
	})
	body, _ := json.Marshal(map[string]any{"model": "single"})
	exec, _ := json.Marshal(rpcExecutorRequest{
		ExecutorRequest: pluginapi.ExecutorRequest{Model: "single", SourceFormat: "openai", Format: "openai", OriginalRequest: body},
	})
	result, err := router.dispatch(pluginabi.MethodExecutorExecute, exec)
	if err != nil {
		t.Fatalf("single-model combo must not time out: err=%v", err)
	}
	resp, ok := result.(pluginapi.ExecutorResponse)
	if !ok || string(resp.Payload) != `{"ok":true}` {
		t.Fatalf("expected payload, got %+v", result)
	}
	if calls != 1 {
		t.Fatalf("expected 1 call, got %d", calls)
	}
}
