#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

echo "Building ServeEz binaries..."
go build -o /tmp/servez-control ./cmd/servez-control
go build -o /tmp/servez-gui ./cmd/servez-gui
go build -o /tmp/servez ./cmd/servez

cleanup() {
  echo ""
  echo "Stopping ServeEz demo..."
  [[ -n "${GUI_PID:-}" ]] && kill "$GUI_PID" 2>/dev/null || true
  [[ -n "${CTRL_PID:-}" ]] && kill "$CTRL_PID" 2>/dev/null || true
}
trap cleanup EXIT INT TERM

/tmp/servez-control --demo &
CTRL_PID=$!

# Wait for control plane to become ready.
for _ in $(seq 1 30); do
  if curl -sf http://127.0.0.1:8443/v1/state >/dev/null 2>&1; then
    break
  fi
  sleep 0.2
done

/tmp/servez-gui --control=http://127.0.0.1:8443 --listen=:8080 &
GUI_PID=$!

echo ""
echo "=========================================="
echo "  ServeEz Live Hackathon Demo Ready"
echo "=========================================="
echo "  Web GUI:       http://localhost:8080"
echo "  Control API:   http://localhost:8443"
echo ""
echo "  Try in another terminal:"
echo "    /tmp/servez status"
echo "    /tmp/servez cost --vcpu=4 --mem-gb=16"
echo "    go run ./cmd/servez-tui --url=http://localhost:8443"
echo ""
echo "  Or in Web GUI -> AI Control:"
echo "    \"predict ml-inference\""
echo "    \"scale ml-inference to 4\""
echo "    \"replace api-gateway\""
echo "=========================================="
echo "Press Ctrl+C to stop."

wait "$CTRL_PID" "$GUI_PID"
