# Verification and evidence

[AUDIT.md](AUDIT.md) is the current readiness assessment. The repository contains
616 primitive modules, MVC, and 788 examples (1,405 Go modules total). Historical
milestone reports are not evidence for the current tree.

## Canonical tooling

All audit implementations below use only Go's standard library. Run from the
repository root. Use new output directories; they must not already exist.

```sh
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./scripts/audit/main.go -mode inventory -out /tmp/rawgo-inventory
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./scripts/audit/main.go -mode isolation -workers 2 -timeout 10m -out /tmp/rawgo-isolation
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./scripts/audit/main.go -mode test -match '^(examples/|mvc$)' -workers 2 -timeout 15m -out /tmp/rawgo-applications
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test scripts/audit/main.go scripts/audit/main_test.go
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test scripts/audit/manifest/main.go scripts/audit/manifest/main_test.go
RAWGO_SKIP_NODE=1 sh scripts/verify_isolation.sh http realtime
```

Each result records revision, dirty paths, toolchain, platform, actual commands,
duration and a log. Logs include Go JSON test events. Isolation copies only the
primitive's own distributed directory outside the checkout, rejects nonregular
files and require/replace directives, inspects the complete active-platform test
dependency graph, and runs build, vet and uncached tests with a fresh module cache,
`CGO_ENABLED=0`, no workspace and no package downloads. Application mode uses its
actual manifests and allowed first-party replacements. It does not prove those
applications can resolve unpublished versions through a public module proxy.

Keep sources stable during a sweep. A dirty-path list does not identify exact
source contents. Archive a patch or source checksums with results. The checked-in
audit evidence records earlier attempts separately from repaired follow-ups.

Timeouts are failed checks, not proof of the underlying cause. The runner's timeout
kills the direct Go process; external fixtures can outlive it. Review and clean up
only identified disposable child processes after a timeout. Reduce concurrency on
busy hosts. Do not run adversarial tests against real services or real data.

From the MVC directory:

```sh
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo verify-deps --root .. --workers 2
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo audit --root ..
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo release-prepare --root .. --self-test
```

`verify-deps` uses readonly manifests; it no longer synthesizes replacements or
repairs stale Go directives to obtain a pass. Its Go AST scan includes testdata,
hidden source files and foreign build tags; imports must be standard library or
permitted first-party packages. Nested modules cannot be silently omitted. Only
source-local `go run ./...` generator commands are automatically accepted.
Frontend manifests are parsed, including nested/hidden manifests, all dependency
fields and both bundled-dependency spellings; `node_modules` is rejected.

These checks do not establish implementation provenance. The JavaScript import
scan is static and limited: computed imports, import maps, generated assets,
copied implementations and required external workflows need separate review.
AST parsing across build tags is not type checking or execution on every platform.
The release self-test uses a disposable local proxy; it is not publication proof.

## Supplemental checks and operational prerequisites

Loopback listeners must be permitted for network tests. Go `-race` additionally
requires `CGO_ENABLED=1` and a host C toolchain. Node and Chrome are independent
supplemental runners, not RawGo dependencies. No npm install is required.

```sh
# In mvc:
CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off go test -race -count=1 -timeout=10m ./core ./packs/...
CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off go test -race -count=1 -timeout=8m -run 'TestAudit|TestFrontendIsomorphicParitySuite|TestMVCLiveSkylineV3|TestIncrement7WorkflowB|TestMVCReconcileIntegration|TestMVCLiveHotReloadDevOverlay' .

# In frontend and frontend/reactive:
(cd frontend && node tools/check-zero-deps.js && node tools/check-exports.js)
(cd frontend/reactive && TEST_CONCURRENCY=2 node tools/run-tests.js)

# In primitives/http:
CGO_ENABLED=0 GOWORK=off GOPROXY=off go test -run '^$' -fuzz '^FuzzSanitizeFilenameAndRedirect$' -fuzztime=5s -parallel=2
```

Some existing Go suites automatically discover installed external tools. This
means a `CGO_ENABLED=0 go test` run can contain supplemental subprocess checks.
Retain skip events and test output; a module pass is not evidence that every
optional check executed. Some optional branches log and return rather than use
`t.Skip`, so skip counts alone are incomplete.

- SQL live integration starts disposable PostgreSQL/MySQL services when binaries
  are installed. PostgreSQL `initdb` and readiness timeouts (`90s` / `30s`) were
  repaired in `primitives/sql/postgres`, and the full isolated 4-package `primitives/sql`
  suite passes under `scripts/verify_isolation.sh`.
- SQLite CLI interoperability needs an implementation supporting its JSONB tests.
  macOS SQLite 3.43.2 lacks the two-argument `json_valid` interface; `mvc` prefers
  an installed Homebrew SQLite >= 3.45 (`/usr/local/opt/sqlite/bin/sqlite3`, 3.54.1 on
  this host) for that supplemental comparison.
- Browser tests use a locally installed Chrome. Node ESM interoperability uses
  native fetch/WebCrypto and real local Go servers. Cross-product Go↔`@rawgo/frontend`
  parity lives in `mvc/frontend_isomorphic_parity_test.go`, while isolated `primitives/*`
  suites execute with zero `../../frontend` sibling references or skips.
- `examples/rawgo-runtime` optionally discovers PHP, PHP-FPM, Python and sibling
  RawPHP/RawPress/RawPy trees for polyglot integration verification (`35s` cold-startup
  readiness window for `rawpy-mvc`, zero-drop `SCM_RIGHTS` rolling upgrade verified).
  Those external local toolchains and sibling consumer checkouts are optional host
  test fixtures for polyglot interop, not RawGo primitive dependencies.
- `examples/rawpress-forge` optionally discovers local WordPress, a RawPress plugin
  checkout, PHP, Node, MariaDB and WP-CLI to exercise managed site release/rollback
  supervision (`/__forge-health` authenticated probe and pre-`Start()` `defer` reaping
  verified with zero surviving child fixtures). Consuming applications may orchestrate
  external runtimes; those external trees are host prerequisites for the live RawPress
  fixture, while RawGo's own Go/JS dependency graph remains 100% zero-third-party.

The audit used macOS amd64 and Go 1.27.3. Other declared Go versions and platforms,
public version resolution, load distributions, long-running leak tests and
production recovery drills remain separate requirements. No production services,
accounts, credentials, deployments or datasets are needed for these local checks.
