#!/bin/sh
# verify_all.sh — Runs go vet, go test -race, and rawgo verify-deps across
# all 18 standalone primitives, mvc, and all 7 reference applications.

set -eu

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"

echo "=== RawGo Full Ecosystem Verification (GOWORK=off GOPROXY=off) ==="

for mod in \
  primitives/config \
  primitives/observe \
  primitives/validation \
  primitives/security \
  primitives/session \
  primitives/router \
  primitives/store \
  primitives/cache \
  primitives/redis \
  primitives/view \
  primitives/sdspa \
  primitives/queue \
  primitives/event \
  primitives/realtime \
  primitives/live \
  primitives/mail \
  primitives/notify \
  primitives/storage \
  mvc \
  examples/standalone-showcase \
  examples/live-showcase \
  examples/sdspa-showcase \
  examples/routes-showcase \
  examples/redis-showcase \
  examples/cache-showcase \
  examples/opsboard
do
  echo "--> Verifying $mod"
  (
    cd "$ROOT_DIR/$mod"
    GOWORK=off GOPROXY=off GOTOOLCHAIN=local go vet ./...
    GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -race ./...
  )
done

echo "--> Running rawgo verify-deps auditor"
(
  cd "$ROOT_DIR/mvc"
  GOWORK=off GOPROXY=off GOTOOLCHAIN=local go run ./cmd/rawgo verify-deps --root "$ROOT_DIR"
)

echo "=== All 26 RawGo modules passed vet, race tests, and dependency audits ==="
