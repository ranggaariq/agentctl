#!/usr/bin/env bash
set -euo pipefail

INSTALL_DIR="${INSTALL_DIR:-$HOME/.local/bin}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

if ! command -v go >/dev/null 2>&1; then
  echo "Error: Go toolchain not found in PATH. Install Go 1.25+ or run: go install github.com/ranggaariq/agentctl@latest" >&2
  exit 1
fi

mkdir -p "$INSTALL_DIR"
echo "Building agentctl -> $INSTALL_DIR/agentctl"
(cd "$SCRIPT_DIR" && go build -trimpath -ldflags="-s -w" -o "$INSTALL_DIR/agentctl" .)
chmod +x "$INSTALL_DIR/agentctl"

echo "Installed: $INSTALL_DIR/agentctl"
if [[ ":$PATH:" != *":$INSTALL_DIR:"* ]]; then
  echo "Note: add $INSTALL_DIR to your PATH (e.g. export PATH=\"\$HOME/.local/bin:\$PATH\")"
fi
