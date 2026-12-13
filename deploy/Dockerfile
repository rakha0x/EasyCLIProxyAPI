# syntax=docker/dockerfile:1.7
# BuildKit cache mounts keep bun / go / cargo dependency artifacts across
# layer-cache misses, so a plugin-only change only recompiles the plugin —
# it must NOT re-download deps or recompile the Rust web binary.
# Requires BuildKit (default on Docker 23+).

FROM node:22-bookworm-slim AS frontend-builder
COPY --from=oven/bun:1.3.14-slim /usr/local/bin/bun /usr/local/bin/bun
WORKDIR /app
# Lockfile-only layer: `bun install` re-runs only when bun.lock changes.
COPY package.json bun.lock ./
RUN --mount=type=cache,target=/root/.bun/install/cache \
    bun install --frozen-lockfile
COPY index.html vite.config.js tsconfig.json ./
COPY src ./src
COPY docs/themes/custom-theme.example.json ./docs/themes/custom-theme.example.json
RUN --mount=type=cache,target=/root/.bun/install/cache bun run build

FROM golang:1.26-bookworm AS plugin-builder
WORKDIR /build
# go.mod/go.sum-only layer: `go mod download` re-runs only when they change.
COPY plugins/model-combo-router/go.mod plugins/model-combo-router/go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go mod download github.com/router-for-me/CLIProxyAPI/v8 gopkg.in/yaml.v3
# Only the files the Go build actually needs (*.go incl. //go:embed web/console.html,
# manifest). Excludes dist/ tarballs, *_test.go is harmless but compiled packages
# ignore it under `go build`. A change here rebuilds ONLY this stage.
COPY plugins/model-combo-router/*.go ./
COPY plugins/model-combo-router/web ./web
COPY plugins/model-combo-router/manifest.json ./
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=1 go build -trimpath -buildmode=c-shared -o /build/model-combo-router.so .

FROM rust:1.97-bookworm AS rust-builder
WORKDIR /app
COPY core-version.txt ./
# Only the one plugin file Rust actually embeds (ecpa-acp `include_str!`),
# at its exact workspace-relative path. Every other plugin (incl.
# model-combo-router/*.go, a standalone Go build) is NOT embedded in the
# binary, so copying all of `plugins/` here forced a full Rust rebuild on
# every plugin edit. Keep this list to files referenced by `include_str!`
# outside `src-tauri/` — currently just this one.
COPY plugins/acp-responses/codex-acp-instructions.md ./plugins/acp-responses/codex-acp-instructions.md
COPY src/services/deepSeekHarnessSchema.json ./src/services/deepSeekHarnessSchema.json
COPY src/services/claudeDesktopModelRules.json ./src/services/claudeDesktopModelRules.json
COPY src-tauri ./src-tauri
COPY --from=frontend-builder /app/dist ./dist
# Cache mounts persist the cargo registry + compiled deps across layer
# misses (e.g. frontend-only change): only workspace crates recompile.
# The target dir is a cache mount, so it is NOT part of the layer — copy
# the binary out to /tmp for the runtime stage to COPY from.
RUN --mount=type=cache,target=/usr/local/cargo/registry \
    --mount=type=cache,target=/app/src-tauri/target \
    cargo build --manifest-path src-tauri/Cargo.toml -p ecpa-web --release \
 && ! ldd src-tauri/target/release/ecpa-web | grep -iE 'libwebkit|libgtk|libgdk|libdbus|libappindicator|libayatana' \
 && cp src-tauri/target/release/ecpa-web /tmp/ecpa-web

FROM debian:bookworm-slim AS runtime
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates tzdata curl \
 && curl -fsSL https://antigravity.google/cli/install.sh | bash -s -- --dir /usr/local/bin \
 && rm -rf /var/lib/apt/lists/* /root/.cache \
 && useradd --system --home-dir /data --shell /usr/sbin/nologin ecpa \
 && mkdir -p /opt/ecpa /data \
 && chown -R ecpa:ecpa /opt/ecpa /data

WORKDIR /opt/ecpa
COPY --from=rust-builder /tmp/ecpa-web /opt/ecpa/EasyCLIProxyAPI-web
COPY --from=rust-builder /app/core-version.txt /opt/ecpa/core-version.txt
COPY --from=plugin-builder /build/model-combo-router.so /opt/ecpa/bundled-plugins/model-combo-router.so
COPY deploy/docker-entrypoint.sh /opt/ecpa/docker-entrypoint.sh
RUN chmod +x /opt/ecpa/EasyCLIProxyAPI-web /opt/ecpa/docker-entrypoint.sh
USER ecpa
VOLUME ["/data"]
ENV ECPA_DATA_DIR=/data
ENV ECPA_WEB_HOST=0.0.0.0
ENV ECPA_WEB_PORT=9317

# 9317: EasyCLIProxyAPI Headless WebUI
# 8317: Managed CLIProxyAPI proxy endpoint
EXPOSE 9317 8317

ENTRYPOINT ["/opt/ecpa/docker-entrypoint.sh"]
