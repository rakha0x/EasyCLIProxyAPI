package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

type hostCaller func(string, []byte) ([]byte, error)

const (
	pluginIdentifier      = "model-combo-router"
	defaultMaxConcurrency = 64
)

type rotationState struct {
	index    int
	useCount int
}

type cooldownStore struct {
	mu    sync.Mutex
	until map[string]time.Time
}

func newCooldownStore() *cooldownStore {
	return &cooldownStore{until: map[string]time.Time{}}
}

func (c *cooldownStore) active(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	expiry, ok := c.until[key]
	if !ok {
		return false
	}
	if time.Now().After(expiry) {
		delete(c.until, key)
		return false
	}
	return true
}

func (c *cooldownStore) mark(key string, duration time.Duration) {
	if duration <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.until[key] = time.Now().Add(duration)
}

func (c *cooldownStore) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.until = map[string]time.Time{}
}

type comboRouter struct {
	mu        sync.Mutex
	config    configuration
	closed    bool
	paused    bool
	workers   sync.WaitGroup
	slots     chan struct{}
	call      hostCaller
	rotMu     sync.Mutex
	rotation  map[string]*rotationState
	cooldowns *cooldownStore
}

func newComboRouter(call hostCaller) *comboRouter {
	return &comboRouter{
		call:      call,
		slots:     make(chan struct{}, defaultMaxConcurrency),
		rotation:  map[string]*rotationState{},
		cooldowns: newCooldownStore(),
	}
}

func (r *comboRouter) stop() {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	r.workers.Wait()
}

func (r *comboRouter) pause() {
	r.mu.Lock()
	r.paused = true
	r.mu.Unlock()
	r.workers.Wait()
}

func (r *comboRouter) resetEphemeral() {
	r.rotMu.Lock()
	r.rotation = map[string]*rotationState{}
	r.rotMu.Unlock()
	r.cooldowns.clear()
}

func (r *comboRouter) dispatch(method string, data []byte) (any, error) {
	switch method {
	case pluginabi.MethodPluginRegister, pluginabi.MethodPluginReconfigure:
		var request struct {
			ConfigYAML    []byte `json:"config_yaml"`
			SchemaVersion uint32 `json:"schema_version"`
		}
		if err := json.Unmarshal(data, &request); err != nil {
			return nil, err
		}
		if request.SchemaVersion < 6 {
			return nil, errors.New("model-combo-router requires host schema >= 6 (kernel >= 8.0.48 recommended)")
		}
		config, err := parseConfiguration(request.ConfigYAML)
		if err != nil {
			return nil, err
		}
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			return nil, errors.New("plugin is stopping")
		}
		r.config = config
		r.paused = false
		r.mu.Unlock()
		r.resetEphemeral()
		return registration(), nil
	case pluginabi.MethodPluginQuiesce:
		r.pause()
		return struct{}{}, nil
	case pluginabi.MethodPluginShutdown:
		r.stop()
		return struct{}{}, nil
	case pluginabi.MethodModelRoute:
		var request struct {
			pluginapi.ModelRouteRequest
			CallbackID string `json:"host_callback_id"`
		}
		if err := json.Unmarshal(data, &request); err != nil {
			return nil, err
		}
		return r.route(request.ModelRouteRequest), nil
	case pluginabi.MethodExecutorIdentifier:
		return map[string]string{"identifier": pluginIdentifier}, nil
	case pluginabi.MethodExecutorExecute:
		return r.execute(data)
	case pluginabi.MethodExecutorExecuteStream:
		return r.executeStream(data)
	case pluginabi.MethodExecutorCountTokens:
		return pluginapi.ExecutorResponse{Payload: []byte(`{"input_tokens":0}`)}, nil
	case pluginabi.MethodManagementRegister:
		return r.managementRegister(), nil
	case pluginabi.MethodManagementHandle:
		return r.managementHandle(data)
	default:
		return nil, fmt.Errorf("unsupported method %s", method)
	}
}

func (r *comboRouter) snapshot() (configuration, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.paused {
		return configuration{}, false
	}
	return r.config, true
}

// route answers the host's routing question. It is intentionally cheap: exact
// combo-name match only, no host calls. Unknown models bypass the plugin.
func (r *comboRouter) route(request pluginapi.ModelRouteRequest) pluginapi.ModelRouteResponse {
	config, ok := r.snapshot()
	if !ok || !config.Enabled {
		return pluginapi.ModelRouteResponse{}
	}
	name := strings.TrimSpace(request.RequestedModel)
	if name == "" {
		return pluginapi.ModelRouteResponse{}
	}
	combo, found := findCombo(config, name)
	if !found {
		return pluginapi.ModelRouteResponse{}
	}
	return pluginapi.ModelRouteResponse{
		Handled:    true,
		TargetKind: pluginapi.ModelRouteTargetExecutor,
		Target:     pluginIdentifier,
		Reason:     pluginIdentifier + ":combo " + combo.Name,
	}
}

type rpcExecutorRequest struct {
	pluginapi.ExecutorRequest
	StreamID       string `json:"stream_id,omitempty"`
	HostCallbackID string `json:"host_callback_id,omitempty"`
}

type hostExecCall struct {
	pluginapi.HostModelExecutionRequest
	HostCallbackID string `json:"host_callback_id,omitempty"`
}

// execute runs one combo synchronously: try candidates in strategy order,
// falling back on quota/rate-limit/transport failures. Terminal statuses
// (400/404/422 without context-window signal) stop the chain.
func (r *comboRouter) execute(data []byte) (any, error) {
	var req rpcExecutorRequest
	if err := json.Unmarshal(data, &req); err != nil {
		return nil, err
	}
	config, ok := r.snapshot()
	if !ok {
		return nil, errors.New("plugin is stopping")
	}
	if !config.Enabled {
		return nil, errors.New("model-combo-router is disabled")
	}
	select {
	case r.slots <- struct{}{}:
		r.workers.Add(1)
	default:
		return nil, errors.New("model-combo-router is busy")
	}
	defer func() { <-r.slots; r.workers.Done() }()

	name := strings.TrimSpace(req.Model)
	if name == "" {
		name = requestedModelFromBody(req.OriginalRequest)
		if name == "" {
			name = requestedModelFromBody(req.Payload)
		}
	}
	combo, found := findCombo(config, name)
	if !found {
		return nil, fmt.Errorf("no combo matched model %q", name)
	}
	bodyInfo := requestBodyInfo(req.ExecutorRequest)
	attempts := r.orderedTargets(config, combo)
	if len(attempts) == 0 {
		return nil, fmt.Errorf("combo %q produced no model attempts", combo.Name)
	}
	policy := config.Fallback
	primaryKey := cooldownKey(combo.Name, attempts[0])
	if len(attempts) > 1 && r.cooldowns.active(primaryKey) {
		attempts = append([]comboTarget(nil), attempts[1:]...)
	}

	catalog := r.catalog()
	if catalog != nil {
		filtered := filterAttempts(catalog, attempts)
		if len(filtered) == 0 {
			return nil, fmt.Errorf("combo %q has no registered candidates", combo.Name)
		}
		attempts = filtered
	}

	primary := attempts[0]
	var lastErr error
	for index, target := range attempts {
		body := requestBodyForModel(bodyInfo.Body, target.Model)
		entry := firstNonEmpty(bodyInfo.EntryProtocol, "openai")
		resp, errCall := r.callHostExecuteWithTimeout(attemptTimeout(policy, index < len(attempts)-1), func() (pluginapi.HostModelExecutionResponse, error) {
			return r.callHostExecute(req.HostCallbackID, req.ExecutorRequest, target, entry, firstNonEmpty(bodyInfo.ResponseProtocol, entry), false, body)
		})
		status := responseStatus(resp.StatusCode, errCall)
		if errCall == nil && successStatus(status) {
			return pluginapi.ExecutorResponse{
				Payload: resp.Body,
				Headers: cloneHeader(resp.Headers),
				Metadata: attemptMetadata(combo, attempts, target, index,
					len(attempts) > 0 && !equalTarget(attempts[0], primary) || index > 0),
			}, nil
		}
		if errCall == nil {
			errCall = hostModelStatusError(target, status, resp.Body)
		}
		lastErr = errCall
		allowed := shouldFallback(status, errCall, policy)
		if allowed && equalTarget(target, primary) {
			r.cooldowns.mark(primaryKey, fallbackCooldownDuration(policy))
		}
		if index == len(attempts)-1 || !allowed {
			return nil, errCall
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("combo %q execution failed", combo.Name)
}

// executeStream starts async fan-out over combo candidates and returns the
// plugin stream headers immediately. Fallback happens only before the first
// chunk is emitted to the client.
func (r *comboRouter) executeStream(data []byte) (any, error) {
	var req rpcExecutorRequest
	if err := json.Unmarshal(data, &req); err != nil {
		return nil, err
	}
	streamID := strings.TrimSpace(req.StreamID)
	if streamID == "" {
		return nil, errors.New("stream_id is required for executor.execute_stream")
	}
	config, ok := r.snapshot()
	if !ok {
		return nil, errors.New("plugin is stopping")
	}
	if !config.Enabled {
		return nil, errors.New("model-combo-router is disabled")
	}
	select {
	case r.slots <- struct{}{}:
		r.workers.Add(1)
	default:
		return nil, errors.New("model-combo-router is busy")
	}
	go func(exec pluginapi.ExecutorRequest, callbackID, pluginStreamID string, cfg configuration) {
		defer func() {
			if recovered := recover(); recovered != nil {
				closePluginStream(r.call, pluginStreamID, fmt.Sprintf("stream orchestration panic: %v", recovered))
			}
			<-r.slots
			r.workers.Done()
		}()
		if errRun := r.runStream(exec, callbackID, pluginStreamID, cfg); errRun != nil {
			closePluginStream(r.call, pluginStreamID, errRun.Error())
			return
		}
		closePluginStream(r.call, pluginStreamID, "")
	}(req.ExecutorRequest, req.HostCallbackID, streamID, config)
	return map[string]any{"headers": http.Header{"Content-Type": []string{"text/event-stream"}}}, nil
}

func (r *comboRouter) runStream(exec pluginapi.ExecutorRequest, callbackID, pluginStreamID string, config configuration) error {
	name := strings.TrimSpace(exec.Model)
	if name == "" {
		name = requestedModelFromBody(exec.OriginalRequest)
		if name == "" {
			name = requestedModelFromBody(exec.Payload)
		}
	}
	combo, found := findCombo(config, name)
	if !found {
		return fmt.Errorf("no combo matched model %q", name)
	}
	bodyInfo := requestBodyInfo(exec)
	attempts := r.orderedTargets(config, combo)
	if len(attempts) == 0 {
		return fmt.Errorf("combo %q produced no model attempts", combo.Name)
	}
	policy := config.Fallback
	primaryKey := cooldownKey(combo.Name, attempts[0])
	if len(attempts) > 1 && r.cooldowns.active(primaryKey) {
		attempts = append([]comboTarget(nil), attempts[1:]...)
	}
	catalog := r.catalog()
	if catalog != nil {
		filtered := filterAttempts(catalog, attempts)
		if len(filtered) == 0 {
			return fmt.Errorf("combo %q has no registered candidates", combo.Name)
		}
		attempts = filtered
	}
	primary := attempts[0]
	var lastErr error
	for index, target := range attempts {
		body := requestBodyForModel(bodyInfo.Body, target.Model)
		entry := firstNonEmpty(bodyInfo.EntryProtocol, "openai")
		status, emitted, errForward := r.forwardStream(callbackID, pluginStreamID, target, entry,
			firstNonEmpty(bodyInfo.ResponseProtocol, entry), body, exec, attemptTimeout(policy, index < len(attempts)-1))
		if errForward == nil && successStatus(responseStatus(status, nil)) {
			return nil
		}
		if errForward == nil {
			errForward = statusError{status: status, message: fmt.Sprintf("host model %s stream returned status %d", targetLabel(target), status)}
		}
		lastErr = errForward
		allowed := shouldFallback(responseStatus(status, errForward), errForward, policy)
		if allowed && equalTarget(target, primary) {
			r.cooldowns.mark(primaryKey, fallbackCooldownDuration(policy))
		}
		if emitted || index == len(attempts)-1 || !allowed {
			return errForward
		}
	}
	if lastErr != nil {
		return lastErr
	}
	return fmt.Errorf("combo %q stream execution failed", combo.Name)
}

// orderedTargets applies the combo strategy. Fallback keeps config order;
// round-robin rotates the start position with per-combo sticky limits.
func (r *comboRouter) orderedTargets(config configuration, c combo) []comboTarget {
	_ = config
	if c.Strategy != "round-robin" || len(c.Models) <= 1 {
		return append([]comboTarget(nil), c.Models...)
	}
	sticky := c.StickyLimit
	if sticky <= 0 {
		sticky = 1
	}
	r.rotMu.Lock()
	defer r.rotMu.Unlock()
	state := r.rotation[c.Name]
	if state == nil {
		state = &rotationState{}
		r.rotation[c.Name] = state
	}
	index := state.index % len(c.Models)
	out := make([]comboTarget, len(c.Models))
	for i := range c.Models {
		out[i] = c.Models[(index+i)%len(c.Models)]
	}
	state.useCount++
	if state.useCount >= sticky {
		state.index = (index + 1) % len(c.Models)
		state.useCount = 0
	}
	return out
}

// catalog returns the set of registered provider/model pairs, or nil when the
// host catalog is unavailable (fail-open: try configured candidates anyway).
func (r *comboRouter) catalog() map[string]bool {
	if r.call == nil {
		return nil
	}
	data, err := r.call(pluginabi.MethodHostAuthModels, []byte(`{}`))
	if err != nil {
		return nil
	}
	var response pluginapi.HostAuthModelsResponse
	if err := json.Unmarshal(data, &response); err != nil {
		return nil
	}
	models := map[string]bool{}
	for _, credential := range response.Credentials {
		for _, model := range credential.Models {
			models[strings.ToLower(credential.Provider+"/"+model)] = true
		}
	}
	return models
}

// filterAttempts drops candidates the host has not registered. Besides exact
// provider/model matches it keeps suffix matches: a target like
// acp/claude-sonnet-5-5-low registers under a host provider key such as
// openai-compatible-ecpa-antigravity-acp, i.e. catalog key
// "openai-compatible-ecpa-antigravity-acp/acp/claude-sonnet-5-5-low".
// Exact-only comparison silently shrank the chain to one candidate (no #2 to
// fall back to), so match on the "/provider/model" suffix instead.
func filterAttempts(catalog map[string]bool, attempts []comboTarget) []comboTarget {
	filtered := make([]comboTarget, 0, len(attempts))
	for _, target := range attempts {
		label := strings.ToLower(targetLabel(target))
		suffix := "/" + label
		for key := range catalog {
			if key == label || strings.HasSuffix(key, suffix) {
				filtered = append(filtered, target)
				break
			}
		}
	}
	return filtered
}

func (r *comboRouter) callHostExecute(callbackID string, exec pluginapi.ExecutorRequest, target comboTarget, entryProtocol, responseProtocol string, stream bool, body []byte) (pluginapi.HostModelExecutionResponse, error) {
	if r.call == nil {
		return pluginapi.HostModelExecutionResponse{}, errors.New("host caller is unavailable")
	}
	payload, _ := json.Marshal(hostExecCall{
		HostModelExecutionRequest: pluginapi.HostModelExecutionRequest{
			EntryProtocol:  entryProtocol,
			ExitProtocol:   responseProtocol,
			Model:          target.Model,
			Stream:         stream,
			Body:           body,
			Headers:        cloneHeader(exec.Headers),
			Query:          cloneValues(exec.Query),
			Alt:            exec.Alt,
			ForcedProvider: target.Provider,
		},
		HostCallbackID: callbackID,
	})
	method := pluginabi.MethodHostModelExecute
	if stream {
		method = pluginabi.MethodHostModelExecuteStream
	}
	data, err := r.call(method, payload)
	if err != nil {
		return pluginapi.HostModelExecutionResponse{}, err
	}
	if stream {
		var resp pluginapi.HostModelStreamResponse
		if err := json.Unmarshal(data, &resp); err != nil {
			return pluginapi.HostModelExecutionResponse{}, fmt.Errorf("decode host.model.execute_stream result: %w", err)
		}
		return pluginapi.HostModelExecutionResponse{StatusCode: resp.StatusCode, Headers: resp.Headers}, nil
	}
	var resp pluginapi.HostModelExecutionResponse
	if err := json.Unmarshal(data, &resp); err != nil {
		return pluginapi.HostModelExecutionResponse{}, fmt.Errorf("decode host.model.execute result: %w", err)
	}
	return resp, nil
}

func (r *comboRouter) forwardStream(callbackID, pluginStreamID string, target comboTarget, entryProtocol, responseProtocol string, body []byte, exec pluginapi.ExecutorRequest, firstByte time.Duration) (int, bool, error) {
	if r.call == nil {
		return 0, false, errors.New("host caller is unavailable")
	}
	payload, _ := json.Marshal(hostExecCall{
		HostModelExecutionRequest: pluginapi.HostModelExecutionRequest{
			EntryProtocol:  entryProtocol,
			ExitProtocol:   responseProtocol,
			Model:          target.Model,
			Stream:         true,
			Body:           body,
			Headers:        cloneHeader(exec.Headers),
			Query:          cloneValues(exec.Query),
			Alt:            exec.Alt,
			ForcedProvider: target.Provider,
		},
		HostCallbackID: callbackID,
	})
	data, err := streamStartWithTimeout(r.call, payload, firstByte)
	if err != nil {
		return responseStatus(0, err), false, err
	}
	var started pluginapi.HostModelStreamResponse
	if err := json.Unmarshal(data, &started); err != nil {
		return 0, false, fmt.Errorf("decode host.model.execute_stream result: %w", err)
	}
	if started.StatusCode >= 400 {
		_, _ = r.call(pluginabi.MethodHostModelStreamClose, mustMarshal(pluginapi.HostModelStreamCloseRequest{StreamID: started.StreamID}))
		return started.StatusCode, false, statusError{status: started.StatusCode, message: fmt.Sprintf("host model %s stream returned status %d", targetLabel(target), started.StatusCode)}
	}
	if strings.TrimSpace(started.StreamID) == "" {
		return 0, false, fmt.Errorf("host model stream: empty stream_id")
	}
	defer func() {
		_, _ = r.call(pluginabi.MethodHostModelStreamClose, mustMarshal(pluginapi.HostModelStreamCloseRequest{StreamID: started.StreamID}))
	}()
	emitted := false
	for {
		chunkData, err := streamReadWithFirstByteTimeout(r.call, started.StreamID, firstByte, emitted)
		if err != nil {
			return responseStatus(0, err), emitted, err
		}
		var chunk pluginapi.HostModelStreamReadResponse
		if err := json.Unmarshal(chunkData, &chunk); err != nil {
			return 0, emitted, fmt.Errorf("decode host.model.stream_read result: %w", err)
		}
		if chunk.Error != "" {
			return responseStatus(0, errors.New(chunk.Error)), emitted, statusError{status: statusFromError(errors.New(chunk.Error)), message: chunk.Error}
		}
		if len(chunk.Payload) > 0 {
			emitted = true
			emitPayload, _ := json.Marshal(map[string]any{"stream_id": pluginStreamID, "payload": chunk.Payload})
			if _, err := r.call(pluginabi.MethodHostStreamEmit, emitPayload); err != nil {
				return 0, true, err
			}
		}
		if chunk.Done {
			return http.StatusOK, emitted, nil
		}
	}
}

func closePluginStream(call hostCaller, streamID, errMsg string) {
	if call == nil || strings.TrimSpace(streamID) == "" {
		return
	}
	payload, _ := json.Marshal(map[string]any{"stream_id": streamID, "error": strings.TrimSpace(errMsg)})
	_, _ = call(pluginabi.MethodHostStreamClose, payload)
}

func mustMarshal(value any) []byte {
	data, _ := json.Marshal(value)
	return data
}

// attemptTimeout disables the fallback timeout on the final (or only)
// candidate, since there is no next target to fall back to.
func attemptTimeout(policy fallbackSettings, hasNext bool) time.Duration {
	if !hasNext {
		return 0
	}
	return firstByteTimeout(policy)
}

// firstByteTimeout returns how long one candidate may take to produce its first
// response: the whole attempt for execute, the first payload chunk for streams.
// Zero or negative disables the deadline.
func firstByteTimeout(policy fallbackSettings) time.Duration {
	if policy.TimeoutSeconds <= 0 {
		return 0
	}
	return time.Duration(policy.TimeoutSeconds) * time.Second
}

// timeoutError marks a stalled attempt so the fallback gate treats it as a
// retryable network failure (status 0 + DeadlineExceeded).
func timeoutError(what string, timeout time.Duration) error {
	return fmt.Errorf("combo attempt %s timed out after %s: %w", what, timeout, context.DeadlineExceeded)
}

// callHostExecuteWithTimeout bounds one non-streaming attempt.
func (r *comboRouter) callHostExecuteWithTimeout(timeout time.Duration, call func() (pluginapi.HostModelExecutionResponse, error)) (pluginapi.HostModelExecutionResponse, error) {
	if timeout <= 0 {
		return call()
	}
	type result struct {
		resp pluginapi.HostModelExecutionResponse
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		resp, err := call()
		ch <- result{resp, err}
	}()
	select {
	case out := <-ch:
		return out.resp, out.err
	case <-time.After(timeout):
		return pluginapi.HostModelExecutionResponse{}, timeoutError("execute", timeout)
	}
}

// streamReadWithFirstByteTimeout bounds stream reads until the first payload
// chunk. Once bytes reached the client (emitted) the deadline is gone: a
// slow-but-emitting stream must never be killed mid-generation.
func streamReadWithFirstByteTimeout(call hostCaller, streamID string, timeout time.Duration, emitted bool) ([]byte, error) {
	if timeout <= 0 || emitted {
		return call(pluginabi.MethodHostModelStreamRead, mustMarshal(pluginapi.HostModelStreamReadRequest{StreamID: streamID}))
	}
	type result struct {
		data []byte
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		data, err := call(pluginabi.MethodHostModelStreamRead, mustMarshal(pluginapi.HostModelStreamReadRequest{StreamID: streamID}))
		ch <- result{data, err}
	}()
	select {
	case out := <-ch:
		return out.data, out.err
	case <-time.After(timeout):
		return nil, timeoutError("stream", timeout)
	}
}

// streamStartWithTimeout bounds stream establishment: the host call that opens
// the upstream stream is also subject to the first-byte deadline, otherwise a
// stall before the first stream_read would wait forever. No stream exists yet
// on timeout, so there is nothing to close; emitted stays false and the caller
// falls back.
func streamStartWithTimeout(call hostCaller, payload []byte, timeout time.Duration) ([]byte, error) {
	if timeout <= 0 {
		return call(pluginabi.MethodHostModelExecuteStream, payload)
	}
	type result struct {
		data []byte
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		data, err := call(pluginabi.MethodHostModelExecuteStream, payload)
		ch <- result{data, err}
	}()
	select {
	case out := <-ch:
		return out.data, out.err
	case <-time.After(timeout):
		return nil, timeoutError("stream-start", timeout)
	}
}
func equalTarget(a, b comboTarget) bool {
	return strings.EqualFold(a.Provider, b.Provider) && strings.EqualFold(a.Model, b.Model)
}

func targetLabel(target comboTarget) string {
	return target.Provider + "/" + target.Model
}

func cooldownKey(combo string, target comboTarget) string {
	return combo + "\x00" + strings.ToLower(targetLabel(target))
}

func fallbackCooldownDuration(policy fallbackSettings) time.Duration {
	if policy.CooldownSeconds <= 0 {
		return 0
	}
	return time.Duration(policy.CooldownSeconds) * time.Second
}

func attemptMetadata(c combo, attempts []comboTarget, selected comboTarget, index int, skipped bool) map[string]any {
	names := make([]string, 0, len(attempts))
	for _, target := range attempts {
		names = append(names, targetLabel(target))
	}
	metadata := map[string]any{
		"combo":            c.Name,
		"attempts":         names,
		"selected_model":   targetLabel(selected),
		"combo_used":       skipped || index > 0,
		"selected_attempt": index,
	}
	if skipped && index == 0 {
		metadata["primary_cooldown_skipped"] = true
	}
	return metadata
}

// --- fallback eligibility (ports thebtf/cpa-model-fallback-router rules) ---

type statusError struct {
	status  int
	message string
}

func (e statusError) Error() string {
	if strings.TrimSpace(e.message) != "" {
		return e.message
	}
	if e.status > 0 {
		return fmt.Sprintf("model execution failed with status %d", e.status)
	}
	return "model execution failed"
}

func (e statusError) StatusCode() int { return e.status }

var statusPattern = regexp.MustCompile(`(?i)(?:status|http status)[^0-9]*(\d{3})`)

func shouldFallback(status int, err error, settings fallbackSettings) bool {
	if !settings.Enabled {
		return false
	}
	if (status == 0 || status == http.StatusBadRequest) && isContextWindowError(err) {
		return true
	}
	if statusInList(status, settings.NoFallbackOnStatus) {
		return false
	}
	// 499 = Client Closed Request: the upstream leg was canceled (the host maps
	// context.Canceled to 499). Retryable unless explicitly opted out above.
	// Saved configs carry explicit status lists predating 499, so this must not
	// depend on the configured fallback_on_status list.
	if status == 499 {
		return true
	}
	if statusInList(status, settings.FallbackOnStatus) {
		return true
	}
	return status == 0 && (isNetworkError(err) || isRateLimitError(err) || isAuthUnavailableError(err) || isModelUnavailableError(err))
}

func statusInList(status int, list []int) bool {
	if status <= 0 {
		return false
	}
	for _, item := range list {
		if item == status {
			return true
		}
	}
	return false
}

func statusFromError(err error) int {
	if err == nil {
		return 0
	}
	var carrier interface{ StatusCode() int }
	if errors.As(err, &carrier) && carrier.StatusCode() > 0 {
		return carrier.StatusCode()
	}
	match := statusPattern.FindStringSubmatch(err.Error())
	if len(match) == 2 {
		var code int
		if _, convErr := fmt.Sscanf(match[1], "%d", &code); convErr == nil && code >= 100 && code <= 599 {
			return code
		}
	}
	return 0
}

func responseStatus(status int, err error) int {
	if status > 0 {
		return status
	}
	if code := statusFromError(err); code > 0 {
		return code
	}
	if err == nil {
		return http.StatusOK
	}
	return 0
}

func statusOrDefault(status int) int {
	if status > 0 {
		return status
	}
	return http.StatusBadGateway
}

func successStatus(status int) bool {
	return status >= 200 && status < 300
}

func isNetworkError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	message := strings.ToLower(err.Error())
	for _, token := range []string{
		"timeout", "timed out", "connection reset", "connection refused",
		"connection aborted", "broken pipe", "no such host", "dns",
		"temporary failure", "network is unreachable", "eof",
		// The host flattens stream errors to strings ("Post <url>: context
		// canceled"), losing errors.Is(context.Canceled): match the text.
		"context canceled", "context cancelled", "client closed request",
	} {
		if strings.Contains(message, token) {
			return true
		}
	}
	return false
}

func isRateLimitError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	for _, token := range []string{"rate limit", "ratelimit", "too many requests", "quota", "exceed your account"} {
		if strings.Contains(message, token) {
			return true
		}
	}
	return false
}

func isAuthUnavailableError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	for _, token := range []string{
		"auth_not_found", "auth_unavailable", "model_cooldown", "no auth available",
		"no active auth", "no available auth", "no active account", "no available account",
		"account disabled", "auth disabled", "credential disabled", "credentials disabled",
	} {
		if strings.Contains(message, token) {
			return true
		}
	}
	return false
}

func isModelUnavailableError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	for _, token := range []string{"unknown provider", "no provider for model", "provider unavailable", "model unavailable"} {
		if strings.Contains(message, token) {
			return true
		}
	}
	return false
}

func isContextWindowError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	if strings.Contains(message, "prompt is too long") ||
		strings.Contains(message, "context_length_exceeded") ||
		strings.Contains(message, "maximum context") ||
		strings.Contains(message, "context window") {
		return true
	}
	if strings.Contains(message, "context length") &&
		(strings.Contains(message, "exceed") || strings.Contains(message, "too long")) {
		return true
	}
	return strings.Contains(message, "tokens >") && strings.Contains(message, "maximum")
}

func hostModelStatusError(target comboTarget, status int, body []byte) error {
	message := fmt.Sprintf("host model %s returned status %d", targetLabel(target), status)
	if summary := strings.TrimSpace(string(body)); summary != "" {
		if len(summary) > 512 {
			summary = summary[:512]
		}
		message += ": " + summary
	}
	return statusError{status: status, message: message}
}

// --- request body helpers ---

type executionRequestBody struct {
	Body             []byte
	EntryProtocol    string
	ResponseProtocol string
}

func requestBodyInfo(exec pluginapi.ExecutorRequest) executionRequestBody {
	sourceProtocol := normalizeProtocol(executionSourceFormat(exec))
	formatProtocol := normalizeProtocol(exec.Format)
	if len(exec.OriginalRequest) > 0 {
		entry := firstNonEmpty(sourceProtocol, inferRequestProtocol(exec.OriginalRequest), formatProtocol, "openai")
		return executionRequestBody{
			Body:             append([]byte(nil), exec.OriginalRequest...),
			EntryProtocol:    entry,
			ResponseProtocol: firstNonEmpty(sourceProtocol, entry),
		}
	}
	if len(exec.Payload) > 0 {
		entry := firstNonEmpty(formatProtocol, inferRequestProtocol(exec.Payload), sourceProtocol, "openai")
		return executionRequestBody{
			Body:             append([]byte(nil), exec.Payload...),
			EntryProtocol:    entry,
			ResponseProtocol: firstNonEmpty(sourceProtocol, entry),
		}
	}
	entry := firstNonEmpty(sourceProtocol, formatProtocol, "openai")
	return executionRequestBody{
		EntryProtocol:    entry,
		ResponseProtocol: firstNonEmpty(sourceProtocol, entry),
	}
}

func executionSourceFormat(exec pluginapi.ExecutorRequest) string {
	if strings.TrimSpace(exec.SourceFormat) != "" {
		return exec.SourceFormat
	}
	return exec.Format
}

func requestBodyForModel(body []byte, model string) []byte {
	model = strings.TrimSpace(model)
	if len(bytes.TrimSpace(body)) == 0 || model == "" {
		return append([]byte(nil), body...)
	}
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil {
		return append([]byte(nil), body...)
	}
	if _, ok := obj["model"]; !ok {
		return append([]byte(nil), body...)
	}
	obj["model"] = model
	next, err := json.Marshal(obj)
	if err != nil {
		return append([]byte(nil), body...)
	}
	return next
}

func requestedModelFromBody(body []byte) string {
	if len(bytes.TrimSpace(body)) == 0 {
		return ""
	}
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil {
		return ""
	}
	if model, ok := obj["model"].(string); ok {
		return strings.TrimSpace(model)
	}
	return ""
}

func inferRequestProtocol(body []byte) string {
	if len(bytes.TrimSpace(body)) == 0 {
		return ""
	}
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil {
		return ""
	}
	if _, ok := obj["input"]; ok {
		return "openai-response"
	}
	if _, ok := obj["instructions"]; ok {
		return "openai-response"
	}
	if _, ok := obj["system"]; ok {
		return "claude"
	}
	if tools, ok := obj["tools"].([]any); ok {
		for _, tool := range tools {
			toolObj, ok := tool.(map[string]any)
			if !ok {
				continue
			}
			if _, ok := toolObj["input_schema"]; ok {
				return "claude"
			}
			if toolObj["type"] == "function" {
				return "openai"
			}
		}
	}
	if _, ok := obj["messages"]; ok {
		return "openai"
	}
	return ""
}

func normalizeProtocol(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "anthropic":
		return "claude"
	case "responses", "openai-responses", "openai_responses":
		return "openai-response"
	case "chat-completions", "chat_completions", "openai-chat-completions", "openai_chat_completions":
		return "openai"
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

func cloneHeader(headers http.Header) http.Header {
	if headers == nil {
		return nil
	}
	cloned := make(http.Header, len(headers))
	for key, values := range headers {
		cloned[key] = append([]string(nil), values...)
	}
	return cloned
}

func cloneValues(values url.Values) url.Values {
	if values == nil {
		return nil
	}
	cloned := make(url.Values, len(values))
	for key, items := range values {
		cloned[key] = append([]string(nil), items...)
	}
	return cloned
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
