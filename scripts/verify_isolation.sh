#!/bin/sh
# verify_isolation.sh — Canonical standalone isolation proof for RawGo primitives.
# Copies each primitive into an isolated temporary directory with NO sibling
# modules, NO workspace (GOWORK=off), NO proxy/network downloads (GOPROXY=off),
# a brand-new empty GOMODCACHE, and CGO_ENABLED=0.
#
# Canonical checks require ONLY the Go toolchain and standard library.
# When `node` is installed and RAWGO_SKIP_NODE!=1, supplemental JavaScript ESM
# runtime contract checks are also executed and explicitly disclosed as supplemental.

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

NODE_STATUS="not installed (canonical pure-Go verification only)"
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

echo "=== RawGo Standalone Primitive & Frontend Suite Isolation Proof ==="
echo "Host:                $(uname -srm)"
echo "Go Toolchain:        $(go version)"
echo "Supplemental Node:   $NODE_STATUS"
echo "Isolated Temp Root:  $WORK_BASE"
echo "Fresh GOMODCACHE:    $FRESH_MODCACHE"
echo ""

if [ "$#" -gt 0 ]; then
  PRIMITIVES="$*"
else
  PRIMITIVES=""
  for modfile in "$ROOT_DIR"/primitives/*/go.mod; do
    prim_name="$(basename "$(dirname "$modfile")")"
    PRIMITIVES="$PRIMITIVES $prim_name"
  done
fi
COUNT=0

for prim in $PRIMITIVES; do
  SRC_DIR="$ROOT_DIR/primitives/$prim"
  ISO_DIR="$WORK_BASE/isolated-$prim/$prim"
  mkdir -p "$ISO_DIR"
  cp -R "$SRC_DIR/." "$ISO_DIR/"

  echo "--> [Canonical Isolation Proof] github.com/ericsonweah/rawgo/primitives/$prim"
  (
    cd "$ISO_DIR"
    export GOWORK=off
    export GOPROXY=off
    export GOSUMDB=off
    export GOTOOLCHAIN=local
    export GOMODCACHE="$FRESH_MODCACHE"
    export CGO_ENABLED=0

    # 1. Manifest must have zero require or replace directives
    if grep -Eq '^[[:space:]]*(require|replace)\b' go.mod; then
      echo "FAIL: $prim/go.mod contains require or replace directives" >&2
      exit 1
    fi

    # 2. Every non-self package in go list -deps -test must be Go stdlib ("Standard": true)
    DECL_MOD="$(awk '/^module / {print $2; exit}' go.mod)"
    go list -deps -test -f '{{.ImportPath}} {{.Standard}}' ./... | while read -r imp is_std; do
      [ -z "$imp" ] && continue
      base_imp="${imp%% *}"
      base_imp="${base_imp%.test}"
      base_imp="${base_imp%_test}"
      case "$base_imp" in
        "$DECL_MOD"|"$DECL_MOD"/*)
          ;;
        *)
          if [ "$is_std" != "true" ]; then
            echo "FAIL: $prim depends on non-stdlib package $imp (Standard=$is_std)" >&2
            exit 1
          fi
          ;;
      esac
    done

    go vet ./...
    go build ./...
    go test ./...
  )
  COUNT=$((COUNT + 1))
done

ISO_FRONTEND="$WORK_BASE/isolated-frontend"
mkdir -p "$ISO_FRONTEND/frontend"
cp -R "$ROOT_DIR/frontend/." "$ISO_FRONTEND/frontend/"
echo "--> [Canonical Pure-Go Frontend Audit] parsed dependency manifests and node_modules check"
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0 \
  go run "$ROOT_DIR/scripts/audit/manifest/main.go" "$ISO_FRONTEND/frontend"

if [ "${RAWGO_SKIP_NODE:-0}" != "1" ] && command -v node >/dev/null 2>&1; then
  echo "--> [Supplemental Node Runtime Check] @rawgo/reactive export contracts"
  (
    cd "$ISO_FRONTEND/frontend/reactive"
    node tools/check-zero-deps.js
    node tools/check-exports.js
  )

  echo "--> [Supplemental Node Runtime Check] @rawgo/frontend export, Passkey, AI stream, i18n, feature, Nexos, WebAuthn PRF/RAR, OPFS WAL, PrivacyPass/DBSC/PQ-HTTPSig, and COSE/CWT-PoP/JARM/MLS-TreeKEM contracts"
  (
    cd "$ISO_FRONTEND/frontend"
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

echo ""
echo "SUCCESS: $COUNT standalone Go primitive(s) passed canonical isolated verification (CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local, fresh GOMODCACHE, no sibling modules)."
