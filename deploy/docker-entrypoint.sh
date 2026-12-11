#!/usr/bin/env sh
# Seed bundled native plugins into the kernel plugin directory on first boot.
# Kernel layout (from install_local_plugin): <plugins>/<os>/<arch>/*.so,
# with relative dirs resolved against the core install dir (/data/cpa-core).
set -eu

PLUGINS_REL="${ECPA_PLUGIN_REL_DIR:-plugins}"
BUNDLED_DIR="/opt/ecpa/bundled-plugins"

OS="linux"
ARCH="$(uname -m)"
case "$ARCH" in
  x86_64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
esac

# The core install dir lives under the data dir (/data/cpa-core).
DATA_DIR="${ECPA_DATA_DIR:-/data}"
case "$PLUGINS_REL" in
  /*) DEST="$PLUGINS_REL/$OS/$ARCH" ;;
  *) DEST="$DATA_DIR/cpa-core/$PLUGINS_REL/$OS/$ARCH" ;;
esac

if [ -f "$BUNDLED_DIR/model-combo-router.so" ]; then
  mkdir -p "$DEST"
  # Refresh on every boot when the bundled binary differs: a stale copy in the
  # persistent data dir otherwise survives redeploys and the fix never loads.
  if [ ! -f "$DEST/model-combo-router.so" ] || ! cmp -s "$BUNDLED_DIR/model-combo-router.so" "$DEST/model-combo-router.so"; then
    cp "$BUNDLED_DIR/model-combo-router.so" "$DEST/model-combo-router.so"
    chmod 644 "$DEST/model-combo-router.so"
  fi
fi

exec /opt/ecpa/EasyCLIProxyAPI-web "$@"
