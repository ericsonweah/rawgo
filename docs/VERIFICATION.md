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
actual manifests and allowed first-party replacements.

Keep sources stable during a sweep. A dirty-path list does not identify exact
source contents. Archive a patch or source checksums with results. The checked-in
audit evidence records earlier attempts separately from repaired follow-ups.

Timeouts are failed checks, not proof of the underlying cause. The runner's timeout
kills the direct Go process; external fixtures can outlive it. Review and clean up
only identified disposable child processes after a timeout. Reduce concurrency on
busy hosts. Do not run adversarial tests against real services or real data.

From the MVC directory:

```sh
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo verify-deps --root .. --workers 4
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

## Multi-OS, Multi-Toolchain & Multi-Browser Qualification

Automated continuous qualification is defined in [`.github/workflows/qualification.yml`](../.github/workflows/qualification.yml) (verified `8/8` green in GitHub Actions Run [`46121928800`](https://github.com/ericsonweah/rawgo/actions/runs/46121928800)):

```sh
# Linux host kernel, cgroup v2, OCI runc & systemd qualification:
bash scripts/qualify_linux_host.sh

# Windows PowerShell native CGO_ENABLED=0 + MinGW -race qualification:
pwsh ./scripts/qualify_windows.ps1

# 3-Engine W3C WebDriver conformance (Blink/Chromium, Gecko/Firefox, WebKit/WebKitGTK):
bash scripts/run_multibrowser_matrix.sh
```

`mvc/multibrowser_webdriver_test.go` speaks W3C WebDriver over Go's standard `net/http` client with zero third-party browser automation packages, verifying both zero-JS SSR + strict CSP headers and live DOM/fetch/CSRF/ESM interactivity across installed WebDriver endpoints (`chromedriver`, `geckodriver`, `WebKitWebDriver` / `safaridriver`).

## Public Go Module Proxy Resolution (`https://proxy.golang.org`)

All `616` standalone primitives (`primitives/<name>/vX.Y.Z`) and replace-stripped `mvc/v1.17.1` are published to `https://github.com/ericsonweah/rawgo` and sealed in `sum.golang.org`. To verify clean external resolution with zero `replace` directives from outside the repository:

```sh
mkdir -p /tmp/rawgo-consumer && cd /tmp/rawgo-consumer
CGO_ENABLED=0 GOWORK=off GOMODCACHE=/tmp/rawgo-consumer-cache \
  GOPROXY=https://proxy.golang.org GOSUMDB=sum.golang.org \
  go mod init example.com/consumer
CGO_ENABLED=0 GOWORK=off GOMODCACHE=/tmp/rawgo-consumer-cache \
  GOPROXY=https://proxy.golang.org GOSUMDB=sum.golang.org \
  go get github.com/ericsonweah/rawgo/primitives/http@v0.2.1 \
         github.com/ericsonweah/rawgo/primitives/sqlite@v0.17.1 \
         github.com/ericsonweah/rawgo/mvc@v1.17.1
```

Because `sum.golang.org` permanently seals published module checksums, never overwrite or force-push an existing tag; increment the module version (`vX.Y.(Z+1)`) for subsequent releases.

## Sustained Multi-Protocol Load & Memory Soak

`mvc/soak_load_test.go` drives concurrent HTTP, WebSocket RPC, live session revocation (`1008` close), TCP RPC, UDP RPC, SQLite WAL reads/writes, background queue jobs, and Live/EventFabric broadcasts while asserting zero unexpected errors and bounded post-GC heap, goroutine, and file-descriptor drift. Multi-hour CI campaigns are configured in [`.github/workflows/soak.yml`](../.github/workflows/soak.yml):

```sh
cd mvc
RAWGO_SOAK_DURATION=15m RAWGO_SOAK_REPORT_JSON=/tmp/rawgo-soak-report.json \
  CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local \
  go test -v -count=1 -timeout=25m -run '^TestSustainedMultiProtocolLoadAndMemorySoak$' .
```

## Supplemental checks and operational prerequisites

Loopback listeners must be permitted for network tests. Go `-race` additionally
requires `CGO_ENABLED=1` and a host C toolchain. Node and browser drivers are
independent supplemental runners, not RawGo dependencies. No npm install is required.

```sh
# In mvc:
CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off go test -race -count=1 -timeout=10m ./core ./packs/...
CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off go test -race -count=1 -timeout=8m -run 'TestAudit|TestFrontendIsomorphicParitySuite|TestMVCLiveSkylineV3|TestIncrement7WorkflowB|TestMVCReconcileIntegration|TestMVCLiveHotReloadDevOverlay|TestSustainedMultiProtocolLoadAndMemorySoak' .

# In frontend and frontend/reactive:
(cd frontend && node tools/check-zero-deps.js && node tools/check-exports.js)
(cd frontend/reactive && TEST_CONCURRENCY=2 node tools/run-tests.js)

# In primitives/http:
CGO_ENABLED=0 GOWORK=off GOPROXY=off go test -run '^$' -fuzz '^FuzzSanitizeFilenameAndRedirect$' -fuzztime=5s -parallel=2
```

Optional host-discovered integration checks:
- SQL live integration starts disposable PostgreSQL/MySQL services when binaries are installed (`primitives/sql` passes `scripts/verify_isolation.sh` across all 4 packages).
- SQLite CLI interoperability prefers Homebrew SQLite >= 3.45 (`/usr/local/opt/sqlite/bin/sqlite3`) on macOS for two-argument `json_valid` comparison.
- `examples/rawgo-runtime` and `examples/rawpress-forge` optionally discover local PHP, PHP-FPM, Python, MariaDB, WordPress, WP-CLI, and sibling consumer trees when testing polyglot runtime supervision; RawGo's own Go/JS dependency graph remains 100% zero-third-party.
