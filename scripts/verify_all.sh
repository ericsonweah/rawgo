#!/bin/sh
# verify_all.sh — Runs go vet, go test -race, @rawgo/frontend + @rawgo/reactive
# zero-dependency and export checks, and rawgo verify-deps + audit + release-prepare
# across all 300 standalone primitives, mvc (root + core + packs), and all 465 reference applications (766 Go modules).

set -eu

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"

echo "=== RawGo Full Ecosystem Verification (GOWORK=off GOPROXY=off) ==="

MOD_COUNT=0
for modfile in "$ROOT_DIR"/primitives/*/go.mod "$ROOT_DIR"/mvc/go.mod "$ROOT_DIR"/examples/*/go.mod; do
  mod_dir="$(dirname "$modfile")"
  mod="${mod_dir#"$ROOT_DIR"/}"
  echo "--> Verifying $mod"
  (
    cd "$ROOT_DIR/$mod"
    GOWORK=off GOPROXY=off GOTOOLCHAIN=local go vet ./...
    GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -race ./...
  )
  MOD_COUNT=$((MOD_COUNT + 1))
done

echo "--> Verifying @rawgo/reactive zero-dependency and export contracts"
(
  cd "$ROOT_DIR/frontend/reactive"
  node tools/check-zero-deps.js
  node tools/check-exports.js
)

echo "--> Verifying @rawgo/frontend zero-dependency, export, Passkey, AI stream, i18n, and feature contracts"
(
  cd "$ROOT_DIR/frontend"
  node tools/check-zero-deps.js
  node tools/check-exports.js
  node tools/test-auth-passkeys.mjs
  node tools/test-ai-stream.mjs
  node tools/test-i18n.mjs
  node tools/test-feature.mjs
  node tools/test-nexos.mjs
)

echo "--> Running rawgo verify-deps, audit, and release-prepare self-test"
(
  cd "$ROOT_DIR/mvc"
  GOWORK=off GOPROXY=off GOTOOLCHAIN=local go run ./cmd/rawgo verify-deps --root "$ROOT_DIR"
  GOWORK=off GOPROXY=off GOTOOLCHAIN=local go run ./cmd/rawgo audit --root "$ROOT_DIR"
  GOWORK=off GOPROXY=off GOTOOLCHAIN=local go run ./cmd/rawgo release-prepare --root "$ROOT_DIR" --self-test
)

echo "=== All $MOD_COUNT RawGo Go modules and @rawgo/frontend@1.2.0 + @rawgo/reactive@2.1.0 passed vet, race tests, export checks, dependency audits, and release rehearsal ==="
