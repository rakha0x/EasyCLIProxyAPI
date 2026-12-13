package main

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

const probeComboConfig = `enabled: true
combos:
  - name: operator
    strategy: fallback
    models:
      - {provider: acp, model: claude-sonnet-5-5-low}
      - {provider: acp, model: fallback-model}
`

func probeExec() pluginapi.ExecutorRequest {
	return pluginapi.ExecutorRequest{
		Model:           "operator",
		Format:          "openai",
		OriginalRequest: []byte(`{"model":"operator","messages":[]}`),
	}
}

func probeCatalog(t *testing.T, call hostCaller) []byte {
	t.Helper()
	data, err := call(pluginabi.MethodHostAuthModels, []byte(`{}`))
	if err != nil {
		t.Fatalf("catalog call failed: %v", err)
	}
	return data
}

// stubHost returns a hostCaller whose execute_stream/read behavior is scripted
// per candidate index (0 = primary, 1+ = fallback candidate).
func stubHost(t *testing.T, onExec func(candidate int) (started any, err error), onRead func(candidate int, n int) (chunk any, err error)) (hostCaller, *int) {
	t.Helper()
	var mu sync.Mutex
	execCount := 0
	readCounts := map[int]int{}
	must := func(v any) []byte {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	call := func(method string, payload []byte) ([]byte, error) {
		switch method {
		case pluginabi.MethodHostAuthModels:
			return must(pluginapi.HostAuthModelsResponse{Credentials: []pluginapi.HostAuthModels{
				{Provider: "acp", Models: []string{"claude-sonnet-5-5-low", "fallback-model"}},
			}}), nil
		case pluginabi.MethodHostModelExecuteStream:
			mu.Lock()
			cand := execCount
			execCount++
			mu.Unlock()
			started, err := onExec(cand)
			if err != nil {
				return nil, err
			}
			return must(started), nil
		case pluginabi.MethodHostModelStreamRead:
			mu.Lock()
			cand := execCount - 1
			readCounts[cand]++
			n := readCounts[cand]
			mu.Unlock()
			chunk, err := onRead(cand, n)
			if err != nil {
				return nil, err
			}
			return must(chunk), nil
		case pluginabi.MethodHostModelStreamClose, pluginabi.MethodHostStreamEmit, pluginabi.MethodHostStreamClose:
			return []byte(`{}`), nil
		}
		return nil, fmt.Errorf("unexpected method %s", method)
	}
	return call, &execCount
}

func okStarted(id string) pluginapi.HostModelStreamResponse {
	return pluginapi.HostModelStreamResponse{StatusCode: 200, StreamID: id}
}

func doneRead(payload string) pluginapi.HostModelStreamReadResponse {
	return pluginapi.HostModelStreamReadResponse{Payload: []byte(payload), Done: true}
}

func TestStreamFallsBackBeforeFirstChunk(t *testing.T) {
	streamErr := "Post http://127.0.0.1:43117/v1/chat/completions: context canceled"
	cases := map[string]struct {
		onExec func(cand int) (any, error)
		onRead func(cand int, n int) (any, error)
		// wantFallback is false once a payload reached the client: bytes
		// already emitted can never be replaced by candidate #2.
		wantFallback bool
	}{
		"start-status-499": {
			wantFallback: true,
			onExec: func(cand int) (any, error) {
				if cand == 0 {
					return pluginapi.HostModelStreamResponse{StatusCode: 499, StreamID: "s0"}, nil
				}
				return okStarted("s1"), nil
			},
			onRead: func(cand, n int) (any, error) { return doneRead("hello"), nil },
		},
		"chunk-error-string-before-payload": {
			wantFallback: true,
			onExec:       func(cand int) (any, error) { return okStarted(fmt.Sprintf("s%d", cand)), nil },
			onRead: func(cand, n int) (any, error) {
				if cand == 0 {
					return pluginapi.HostModelStreamReadResponse{Error: streamErr}, nil
				}
				return doneRead("hello"), nil
			},
		},
		"go-context-canceled-before-payload": {
			wantFallback: true,
			onExec:       func(cand int) (any, error) { return okStarted(fmt.Sprintf("s%d", cand)), nil },
			onRead: func(cand, n int) (any, error) {
				if cand == 0 {
					return nil, fmt.Errorf("Post http://127.0.0.1:43117/v1/chat/completions: %w", context.Canceled)
				}
				return doneRead("hello"), nil
			},
		},
		"error-after-first-payload": {
			onExec: func(cand int) (any, error) { return okStarted(fmt.Sprintf("s%d", cand)), nil },
			onRead: func(cand, n int) (any, error) {
				if cand == 0 && n == 1 {
					return pluginapi.HostModelStreamReadResponse{Payload: []byte("partial")}, nil
				}
				if cand == 0 {
					return pluginapi.HostModelStreamReadResponse{Error: streamErr}, nil
				}
				return doneRead("hello"), nil
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			call, execCount := stubHost(t, tc.onExec, tc.onRead)
			r := configuredCombo(t, probeComboConfig, call)
			err := r.runStream(probeExec(), "cb", "ps", r.config)
			t.Logf("case=%s execStreamCalls=%d runStreamErr=%v", name, *execCount, err)
			if tc.wantFallback && *execCount < 2 {
				t.Errorf("NO FALLBACK: candidate #2 never attempted (execStreamCalls=%d, err=%v)", *execCount, err)
			}
			if !tc.wantFallback && *execCount != 1 {
				t.Errorf("POST-EMIT MUST NOT FALL BACK: got execStreamCalls=%d, want 1", *execCount)
			}
		})
	}
}

func TestCancelStringClassification(t *testing.T) {
	streamErr := "Post http://127.0.0.1:43117/v1/chat/completions: context canceled"
	for name, err := range map[string]error{
		"chunk-string-via-errors.New": fmt.Errorf("%s", streamErr),
		"wrapped-context-canceled":    fmt.Errorf("Post http://127.0.0.1:43117/v1/chat/completions: %w", context.Canceled),
	} {
		t.Run(name, func(t *testing.T) {
			t.Logf("statusFromError=%d isNet=%v", statusFromError(err), isNetworkError(err))
		})
	}
}

const timeoutComboConfig = `enabled: true
combos:
  - name: operator
    strategy: fallback
    models:
      - {provider: acp, model: claude-sonnet-5-5-low}
      - {provider: acp, model: fallback-model}
fallback:
  enabled: true
  timeout_seconds: 1
`

func TestStreamFallsBackOnFirstByteTimeout(t *testing.T) {
	call, execCount := stubHost(t,
		func(cand int) (any, error) { return okStarted(fmt.Sprintf("s%d", cand)), nil },
		func(cand, n int) (any, error) {
			if cand == 0 {
				time.Sleep(3 * time.Second) // never beats the 1s first-byte deadline
				return doneRead("slow"), nil
			}
			return doneRead("hello"), nil
		})
	r := configuredCombo(t, timeoutComboConfig, call)
	if err := r.runStream(probeExec(), "cb", "ps", r.config); err != nil {
		t.Fatalf("expected fallback success, got err=%v (execStreamCalls=%d)", err, *execCount)
	}
	if *execCount != 2 {
		t.Fatalf("expected fallback to #2 (execStreamCalls=2), got %d", *execCount)
	}
}

func TestStreamSlowAfterFirstChunkIsNotKilled(t *testing.T) {
	call, execCount := stubHost(t,
		func(cand int) (any, error) { return okStarted(fmt.Sprintf("s%d", cand)), nil },
		func(cand, n int) (any, error) {
			if cand == 0 && n == 1 {
				return pluginapi.HostModelStreamReadResponse{Payload: []byte("partial")}, nil
			}
			if cand == 0 {
				time.Sleep(3 * time.Second) // past the deadline, but bytes already emitted
				return doneRead("tail"), nil
			}
			return doneRead("hello"), nil
		})
	r := configuredCombo(t, timeoutComboConfig, call)
	if err := r.runStream(probeExec(), "cb", "ps", r.config); err != nil {
		t.Fatalf("emitting stream must not be killed: err=%v", err)
	}
	if *execCount != 1 {
		t.Fatalf("must not fall back after first chunk (execStreamCalls=1), got %d", *execCount)
	}
}

func TestStreamFallsBackOnStartTimeout(t *testing.T) {
	call, execCount := stubHost(t,
		func(cand int) (any, error) {
			if cand == 0 {
				time.Sleep(3 * time.Second) // establishment never beats the 1s deadline
				return okStarted("s0"), nil
			}
			return okStarted("s1"), nil
		},
		func(cand, n int) (any, error) { return doneRead("hello"), nil })
	r := configuredCombo(t, timeoutComboConfig, call)
	if err := r.runStream(probeExec(), "cb", "ps", r.config); err != nil {
		t.Fatalf("expected fallback success, got err=%v (execStreamCalls=%d)", err, *execCount)
	}
	if *execCount != 2 {
		t.Fatalf("expected fallback to #2 (execStreamCalls=2), got %d", *execCount)
	}
}
