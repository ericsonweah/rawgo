#!/bin/sh
# verify_all.sh — Runs go vet, go test -race, and rawgo verify-deps across
# all 39 standalone primitives, mvc, and all 35 reference applications.

set -eu

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"

echo "=== RawGo Full Ecosystem Verification (GOWORK=off GOPROXY=off) ==="

for mod in \
  primitives/dotenv \
  primitives/config \
  primitives/console \
  primitives/colors \
  primitives/css \
  primitives/assets \
  primitives/bson \
  primitives/hash \
  primitives/jwt \
  primitives/auth \
  primitives/access \
  primitives/faker \
  primitives/observe \
  primitives/logger \
  primitives/monitor \
  primitives/validation \
  primitives/support \
  primitives/helpers \
  primitives/cicd \
  primitives/highlight \
  primitives/html \
  primitives/mime \
  primitives/http \
  primitives/tcp \
  primitives/udp \
  primitives/ws \
  primitives/security \
  primitives/session \
  primitives/router \
  primitives/store \
  primitives/sql \
  primitives/journal \
  primitives/rawmongo \
  primitives/cache \
  primitives/redis \
  primitives/view \
  primitives/js \
  primitives/sdspa \
  primitives/queue \
  primitives/scheduler \
  primitives/event \
  primitives/realtime \
  primitives/live \
  primitives/mail \
  primitives/notify \
  primitives/push \
  primitives/pwa \
  primitives/storage \
  primitives/microservice \
  primitives/discovery \
  primitives/phone \
  primitives/payment \
  primitives/pm \
  primitives/rpc \
  primitives/proxy \
  primitives/reconcile \
  primitives/concurrency \
  primitives/test \
  mvc \
  examples/standalone-showcase \
  examples/live-showcase \
  examples/js-showcase \
  examples/sdspa-showcase \
  examples/routes-showcase \
  examples/redis-showcase \
  examples/cache-showcase \
  examples/dotenv-showcase \
  examples/config-showcase \
  examples/console-showcase \
  examples/colors-showcase \
  examples/css-showcase \
  examples/assets-showcase \
  examples/bson-showcase \
  examples/rawmongo-showcase \
  examples/sql-showcase \
  examples/hash-showcase \
  examples/jwt-showcase \
  examples/session-showcase \
  examples/auth-showcase \
  examples/access-showcase \
  examples/faker-showcase \
  examples/fs-showcase \
  examples/mail-showcase \
  examples/notify-showcase \
  examples/push-showcase \
  examples/pwa-showcase \
  examples/events-showcase \
  examples/microservice-showcase \
  examples/discovery-showcase \
  examples/phone-showcase \
  examples/monitor-showcase \
  examples/logger-showcase \
  examples/journal-showcase \
  examples/queue-showcase \
  examples/scheduler-showcase \
  examples/validator-showcase \
  examples/support-showcase \
  examples/helpers-showcase \
  examples/cicd-showcase \
  examples/highlight-showcase \
  examples/html-showcase \
  examples/mime-showcase \
  examples/http-showcase \
  examples/tcp-showcase \
  examples/udp-showcase \
  examples/ws-showcase \
  examples/security-showcase \
  examples/payment-showcase \
  examples/pm-showcase \
  examples/rpc-showcase \
  examples/proxy-showcase \
  examples/reconcile-showcase \
  examples/concurrency-showcase \
  examples/test-showcase \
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

echo "=== All 75 RawGo modules passed vet, race tests, and dependency audits ==="
