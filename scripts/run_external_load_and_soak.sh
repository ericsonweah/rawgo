#!/bin/sh
# run_external_load_and_soak.sh — Reproducible multi-connection external load (c=64, 128, 256)
# and runtime/metrics GC STW + OS RSS + FD/goroutine steady-state soak harness.
#
# Canonical execution requires ONLY the Go toolchain (CGO_ENABLED=0 GOWORK=off GOPROXY=off).
# When ApacheBench (`ab`) is installed on PATH, external OS-process HTTP/1.1 keep-alive load
# runs are automatically included and reported alongside concurrent HTTP/1.1 & TLS 1.3 HTTP/2 sockets.
#
# Usage:
#   sh scripts/run_external_load_and_soak.sh               # default 10s steady-state soak
#   RAWGO_SOAK_DURATION=24h sh scripts/run_external_load_and_soak.sh   # 24h Linux soak

set -eu
ulimit -n 8192 2>/dev/null || true

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
SOAK_DUR="${RAWGO_SOAK_DURATION:-10s}"

echo "=== RawGo Multi-Connection Load & Steady-State Soak Harness ==="
echo "Host:          $(uname -srm)"
echo "Go Toolchain:  $(go version)"
echo "Soak Duration: $SOAK_DUR"
if command -v ab >/dev/null 2>&1; then
  echo "External Load: $(command -v ab) (supplemental OS-process HTTP/1.1 keep-alive driver)"
else
  echo "External Load: ab not installed (running Go multi-socket HTTP/1.1 & TLS 1.3 HTTP/2 driver)"
fi
echo ""

echo "--> [1/2] Multi-Connection Comparison (c=64, 128, 256): net/http.ServeMux vs router vs unified vs mvc/core vs mvc"
(
  cd "$ROOT_DIR/mvc"
  RAWGO_EXT_LOAD_FULL="${RAWGO_EXT_LOAD_FULL:-1}" \
  CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local \
    go test -v -count=1 -run '^TestExternalMultiConnectionComparison_Stdlib_Router_Unified_Core_MVC$' .
)

echo ""
echo "--> [2/2] Sustained Soak + Periodic RSS / GC STW Time-Series + Mid-Flight Cancellation Leak Proof ($SOAK_DUR)"
(
  cd "$ROOT_DIR/mvc/core"
  RAWGO_SOAK_DURATION="$SOAK_DUR" \
  CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local \
    go test -v -count=1 -timeout 25h -run '^TestCoreMultiClientLoadAndGCSoakTelemetry$' .
)
