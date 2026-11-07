#!/bin/sh
# verify_isolation.sh — Proves every RawGo standalone primitive (all 68 Go
# modules) builds, vets, and passes tests from an isolated temporary directory
# copy with NO sibling modules, NO workspace (GOWORK=off), NO proxy/network
# downloads (GOPROXY=off), a brand-new empty GOMODCACHE, and CGO_ENABLED=0, and
# verifies @rawgo/frontend + @rawgo/reactive zero-dependency and export
# contracts in an isolated temporary directory copy.

set -eu

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
WORK_BASE="$(mktemp -d "${TMPDIR:-/tmp}/rawgo-isolation-proof.XXXXXX")"
FRESH_MODCACHE="$WORK_BASE/empty-gomodcache"
mkdir -p "$FRESH_MODCACHE"

cleanup() {
  chmod -R u+w "$WORK_BASE" 2>/dev/null || true
  rm -rf "$WORK_BASE"
}
trap cleanup EXIT

echo "=== RawGo Standalone Primitive & Frontend Suite Isolation Proof ==="
echo "Host: $(uname -srm)"
echo "Go Toolchain: $(go version)"
echo "Node Runtime: $(node --version)"
echo "Isolated Temp Root: $WORK_BASE"
echo "Fresh GOMODCACHE:   $FRESH_MODCACHE"
echo ""

PRIMITIVES="dotenv config console colors concurrency resilience css assets bson hash jwt auth access faker observe logger monitor validation support helpers cicd highlight html editor mime http tcp udp ws unified security session router store sql journal rawmongo cache redis view js sdspa queue scheduler event realtime live mail notify push pwa storage microservice discovery phone payment pm rpc proxy reconcile test ai search i18n feature vector pdf image"
COUNT=0

for prim in $PRIMITIVES; do
  SRC_DIR="$ROOT_DIR/primitives/$prim"
  ISO_DIR="$WORK_BASE/isolated-$prim/$prim"
  mkdir -p "$ISO_DIR"
  cp -R "$SRC_DIR/." "$ISO_DIR/"

  echo "--> [Isolation Proof] rawgo.local/primitives/$prim"
  (
    cd "$ISO_DIR"
    export GOWORK=off
    export GOPROXY=off
    export GOSUMDB=off
    export GOTOOLCHAIN=local
    export GOMODCACHE="$FRESH_MODCACHE"
    export CGO_ENABLED=0

    # Ensure go.mod has zero require or replace lines
    if grep -Eq '^(require|replace)\b' go.mod; then
      echo "FAIL: $prim/go.mod contains require or replace directives" >&2
      exit 1
    fi

    go list -deps -test -json ./... > "$WORK_BASE/$prim-deps.json"
    if grep -Eq '"ImportPath": *"golang\.org/x/' "$WORK_BASE/$prim-deps.json"; then
      echo "FAIL: $prim dependency graph contains forbidden golang.org/x package" >&2
      exit 1
    fi
    go vet ./...
    go build ./...
    go test ./...
  )
  COUNT=$((COUNT + 1))
done

ISO_FRONTEND="$WORK_BASE/isolated-frontend"
mkdir -p "$ISO_FRONTEND"
cp -R "$ROOT_DIR/frontend/." "$ISO_FRONTEND/"
rm -rf "$ISO_FRONTEND/node_modules" "$ISO_FRONTEND/reactive/node_modules"

echo "--> [Isolation Proof] @rawgo/reactive zero-dependency and export contracts"
(
  cd "$ISO_FRONTEND/reactive"
  node tools/check-zero-deps.js
  node tools/check-exports.js
)

echo "--> [Isolation Proof] @rawgo/frontend zero-dependency, export, Passkey, AI stream, i18n, and feature contracts"
(
  cd "$ISO_FRONTEND"
  node tools/check-zero-deps.js
  node tools/check-exports.js
  node tools/test-auth-passkeys.mjs
  node tools/test-ai-stream.mjs
  node tools/test-i18n.mjs
  node tools/test-feature.mjs
)

echo ""
echo "SUCCESS: All $COUNT standalone Go primitives and @rawgo/frontend + @rawgo/reactive passed isolated verification (GOWORK=off GOPROXY=off CGO_ENABLED=0, fresh GOMODCACHE, zero node_modules, no sibling modules)."
