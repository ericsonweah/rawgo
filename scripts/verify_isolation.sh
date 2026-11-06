#!/bin/sh
# verify_isolation.sh — Proves every RawGo standalone primitive builds, vets,
# and passes tests from an isolated temporary directory copy with NO sibling
# modules, NO workspace (GOWORK=off), NO proxy/network downloads (GOPROXY=off),
# a brand-new empty GOMODCACHE, and CGO_ENABLED=0.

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

echo "=== RawGo Standalone Primitive Isolation Proof ==="
echo "Host: $(uname -srm)"
echo "Go Toolchain: $(go version)"
echo "Isolated Temp Root: $WORK_BASE"
echo "Fresh GOMODCACHE:   $FRESH_MODCACHE"
echo ""

PRIMITIVES="dotenv config console colors concurrency css assets bson hash jwt auth access faker observe logger monitor validation support helpers cicd highlight html mime http tcp udp ws security session router store sql journal rawmongo cache redis view js sdspa queue scheduler event realtime live mail notify push pwa storage microservice discovery phone payment pm rpc proxy reconcile test"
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
    go vet ./...
    go build ./...
    go test ./...
  )
  COUNT=$((COUNT + 1))
done

echo ""
echo "SUCCESS: All $COUNT standalone primitives built and passed tests in complete isolation (GOWORK=off GOPROXY=off CGO_ENABLED=0, fresh GOMODCACHE, no sibling modules)."
