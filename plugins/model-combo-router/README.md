# Model Combo Router

Native CPA plugin that exposes 9router-style combos: one virtual model name
backed by an ordered list of provider/model candidates with a per-combo
strategy (`fallback` or `round-robin`).

## Install

1. Build the current platform library: `bash build.sh` (Go 1.26.10, CGO).
2. EasyCLIProxyAPI → Plugins → Local install, pick
   `dist/model-combo-router-0.1.0-<os>-<arch>/model-combo-router.{so,dylib,dll}`.
3. Enable the plugin, configure `combos`, restart the core when asked.

## Configure

Configuration persists at `plugins.configs.model-combo-router`.
`provider` follows the core provider key: native (`codex`, `claude`,
`gemini`, ...) or `openai-compatible-<group>`; `model` is the registered
model id/alias. Candidates are verified against `host.auth.models`.

```yaml
enabled: true
combos:
  - name: premium-coding
    strategy: fallback
    models:
      - {provider: codex, model: gpt-5.2-codex}
      - {provider: openai-compatible-glm, model: glm-4.7}
  - name: budget
    strategy: round-robin
    sticky_limit: 2
    models:
      - {provider: openai-compatible-glm, model: glm-4.6}
      - {provider: openai-compatible-minimax, model: MiniMax-M2.1}
fallback:
  enabled: true
  cooldown_seconds: 60
```

```sh
curl http://127.0.0.1:8317/v1/chat/completions \
  -H "Authorization: Bearer $CPA_CLIENT_KEY" -H 'Content-Type: application/json' \
  -d '{"model":"premium-coding","messages":[{"role":"user","content":"hi"}],"stream":false}'
```

## Limits

- The combo name is typed manually by the client; the plugin does not
  register virtual entries in `/v1/models`.
- Retries happen only before the first streamed chunk; afterwards the
  error is forwarded.
- Enabled `false` bypasses every request; invalid config is rejected and
  never replaces the running config.

## Verify

```sh
go test -race ./...
bash build.sh
```
