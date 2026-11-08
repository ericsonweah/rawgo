#!/bin/sh
# verify_all.sh — Runs go vet, go test -race, @rawgo/frontend + @rawgo/reactive
# zero-dependency and export checks, and rawgo verify-deps + audit + release-prepare
# across all 68 standalone primitives, mvc, and all 68 reference applications (137 Go modules).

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
  primitives/editor \
  primitives/mime \
  primitives/http \
  primitives/tcp \
  primitives/udp \
  primitives/ws \
  primitives/unified \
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
  primitives/resilience \
  primitives/test \
  primitives/ai \
  primitives/search \
  primitives/i18n \
  primitives/feature \
  primitives/vector \
  primitives/pdf \
  primitives/image \
  primitives/graphql \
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
  examples/editor-showcase \
  examples/mime-showcase \
  examples/http-showcase \
  examples/tcp-showcase \
  examples/udp-showcase \
  examples/ws-showcase \
  examples/unified-showcase \
  examples/security-showcase \
  examples/payment-showcase \
  examples/pm-showcase \
  examples/rpc-showcase \
  examples/proxy-showcase \
  examples/reconcile-showcase \
  examples/concurrency-showcase \
  examples/resilience-showcase \
  examples/test-showcase \
  examples/ai-showcase \
  examples/search-showcase \
  examples/i18n-showcase \
  examples/feature-showcase \
  examples/vector-showcase \
  examples/pdf-showcase \
  examples/image-showcase \
  examples/graphql-showcase \
  examples/isomorphic-studio \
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
)

echo "--> Running rawgo verify-deps, audit, and release-prepare self-test"
(
  cd "$ROOT_DIR/mvc"
  GOWORK=off GOPROXY=off GOTOOLCHAIN=local go run ./cmd/rawgo verify-deps --root "$ROOT_DIR"
  GOWORK=off GOPROXY=off GOTOOLCHAIN=local go run ./cmd/rawgo audit --root "$ROOT_DIR"
  GOWORK=off GOPROXY=off GOTOOLCHAIN=local go run ./cmd/rawgo release-prepare --root "$ROOT_DIR" --self-test
)

echo "=== All 137 RawGo Go modules (68 primitives, mvc, 68 examples) and @rawgo/frontend@1.2.0 + @rawgo/reactive@2.1.0 passed vet, race tests, export checks, dependency audits, and release rehearsal ==="
