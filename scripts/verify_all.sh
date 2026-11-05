#!/bin/sh
# verify_all.sh — Runs go vet, go test -race, and rawgo verify-deps across
# all 38 standalone primitives, mvc, and all 34 reference applications.

set -eu

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"

echo "=== RawGo Full Ecosystem Verification (GOWORK=off GOPROXY=off) ==="

for mod in \
  primitives/dotenv \
  primitives/config \
  primitives/bson \
  primitives/hash \
  primitives/jwt \
  primitives/auth \
  primitives/access \
  primitives/faker \
  primitives/observe \
  primitives/monitor \
  primitives/validation \
  primitives/support \
  primitives/helpers \
  primitives/cicd \
  primitives/http \
  primitives/tcp \
  primitives/udp \
  primitives/ws \
  primitives/security \
  primitives/session \
  primitives/router \
  primitives/store \
  primitives/rawmongo \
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
  primitives/microservice \
  primitives/phone \
  primitives/payment \
  primitives/pm \
  mvc \
  examples/standalone-showcase \
  examples/live-showcase \
  examples/sdspa-showcase \
  examples/routes-showcase \
  examples/redis-showcase \
  examples/cache-showcase \
  examples/dotenv-showcase \
  examples/config-showcase \
  examples/bson-showcase \
  examples/rawmongo-showcase \
  examples/hash-showcase \
  examples/jwt-showcase \
  examples/session-showcase \
  examples/auth-showcase \
  examples/access-showcase \
  examples/faker-showcase \
  examples/fs-showcase \
  examples/mail-showcase \
  examples/microservice-showcase \
  examples/phone-showcase \
  examples/monitor-showcase \
  examples/validator-showcase \
  examples/support-showcase \
  examples/helpers-showcase \
  examples/cicd-showcase \
  examples/http-showcase \
  examples/tcp-showcase \
  examples/udp-showcase \
  examples/ws-showcase \
  examples/security-showcase \
  examples/payment-showcase \
  examples/pm-showcase \
  examples/rawpress-forge \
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

echo "=== All 73 RawGo modules passed vet, race tests, and dependency audits ==="
