#!/bin/sh
# verify_all.sh — Canonical full-ecosystem verification across all 616 standalone
# primitives, mvc (root + core + packs + cmd/rawgo), and all example modules.
#
# Canonical mode uses ONLY the Go toolchain with CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local.
# Set RAWGO_RACE=1 to run supplemental CGo race-detector passes (requires host C toolchain).
# When `node` is installed and RAWGO_SKIP_NODE!=1, supplemental JS runtime checks are also executed.

set -eu

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
JOBS="${RAWGO_JOBS:-8}"
RACE_MODE="${RAWGO_RACE:-0}"

NODE_STATUS="not installed or skipped (canonical pure-Go verification only)"
if [ "${RAWGO_SKIP_NODE:-0}" != "1" ]; then
  if ! command -v node >/dev/null 2>&1; then
    for cand_dir in /usr/local/bin /opt/homebrew/bin "$HOME"/.nvm/versions/node/*/bin; do
      if [ -x "$cand_dir/node" ]; then
        PATH="$cand_dir:$PATH"
        export PATH
        break
      fi
    done
  fi
  if command -v node >/dev/null 2>&1; then
    NODE_STATUS="$(node --version) (supplemental JS runtime execution enabled)"
  fi
fi

echo "=== RawGo Full Ecosystem Verification ==="
echo "Go Toolchain:      $(go version)"
echo "Supplemental Node: $NODE_STATUS"
echo "Parallel Workers:  $JOBS"
if [ "$RACE_MODE" = "1" ]; then
  echo "Execution Mode:    Supplemental CGo Race Detector (-race, CGO_ENABLED=1)"
else
  echo "Execution Mode:    Canonical Pure-Go (CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local)"
fi

echo "--> Running rawgo verify-deps, audit, and release-prepare self-test"
(
  cd "$ROOT_DIR/mvc"
  CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo verify-deps --root "$ROOT_DIR" --workers "$JOBS"
  CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo audit --root "$ROOT_DIR" --workers "$JOBS"
  CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo release-prepare --root "$ROOT_DIR" --self-test
)

MOD_LIST="$(mktemp "${TMPDIR:-/tmp}/rawgo-mods.XXXXXX")"
trap 'rm -f "$MOD_LIST"' EXIT

for modfile in "$ROOT_DIR"/primitives/*/go.mod "$ROOT_DIR"/mvc/go.mod "$ROOT_DIR"/examples/*/go.mod; do
  dirname "$modfile" >> "$MOD_LIST"
done
MOD_COUNT="$(wc -l < "$MOD_LIST" | tr -d ' ')"

echo "--> Verifying $MOD_COUNT Go modules (go vet + go test)"
if [ "$RACE_MODE" = "1" ]; then
  xargs -P "$JOBS" -I {} sh -c '
    cd "$1" &&
    GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go vet ./... &&
    CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
  ' _ {} < "$MOD_LIST"
else
  xargs -P "$JOBS" -I {} sh -c '
    cd "$1" &&
    CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go vet ./... &&
    CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test ./...
  ' _ {} < "$MOD_LIST"
fi

if [ "${RAWGO_SKIP_NODE:-0}" != "1" ] && command -v node >/dev/null 2>&1; then
  echo "--> [Supplemental Node Runtime] Verifying @rawgo/reactive & @rawgo/frontend"
  (
    cd "$ROOT_DIR/frontend/reactive"
    node tools/check-zero-deps.js
    node tools/check-exports.js
  )
  (
    cd "$ROOT_DIR/frontend"
    node tools/check-zero-deps.js
    node tools/check-exports.js
    node tools/test-auth-passkeys.mjs
    node tools/test-ai-stream.mjs
    node tools/test-i18n.mjs
    node tools/test-feature.mjs
    node tools/test-nexos.mjs
    node tools/test-scim-ssf-and-crdt.mjs
    node tools/test-pqc-hybrid-and-resumable.mjs
    node tools/test-admin.mjs
    node tools/test-booking.mjs
    node tools/test-prf-stepup-and-opfs-wal.mjs
    node tools/test-privacy-pass-dbsc-httpsig.mjs
    node tests/cose_mls_wave10.test.mjs
  )
fi

echo "=== All $MOD_COUNT RawGo Go modules passed full verification ==="
