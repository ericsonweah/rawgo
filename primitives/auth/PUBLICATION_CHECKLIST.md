# Publication & Release Readiness Checklist (`rawgo-auth`)

## 1. Release Candidate Summary

- **Candidate Module Path**: `github.com/ericsonweah/rawgo/primitives/auth` (local placeholder pending public domain/owner assignment)
- **Package Name**: `auth`
- **Target Version**: `v0.2.0`
- **Minimum Supported Go Version**: `go 1.27`
- **License**: MIT (`primitives/auth/LICENSE`)

---

## 2. Verification Evidence Matrix

| Requirement | Command / Artifact | Observed Result |
| :--- | :--- | :--- |
| **Zero Third-Party Dependencies** | `primitives/auth/go.mod` & `go list -deps` | **PASS** — 0 `require`, 0 `replace`, 0 `golang.org/x/...`, 0 CGo |
| **Standalone Temp-Dir Isolation Proof** | `sh scripts/verify_isolation.sh` | **PASS** — Copied to `/tmp` with empty `GOMODCACHE`, `GOWORK=off GOPROXY=off CGO_ENABLED=0` |
| **Unit, Conformance & Failure-Path Tests** | `GOWORK=off GOPROXY=off go test -v ./...` | **PASS** — 100% of test cases and fuzz seed corpora pass |
| **Race Detector Concurrency Verification** | `GOWORK=off GOPROXY=off go test -race ./...` | **PASS** — 0 data races across concurrent registration, challenge consumption, and token verification |
| **Native Fuzzing (`go test -fuzz`)** | `FuzzParsePasswordHash`, `FuzzVerifyAPIKey`, `FuzzValidateReturnURL` | **PASS** — 88,554+ combined fuzz executions with 0 panics or unsafe redirects |
| **Performance Benchmarks** | `go test -run=^$ -bench=. -benchmem ./...` | **PASS** — Recorded in [`PERFORMANCE.md`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/auth/PERFORMANCE.md) |
| **Standalone Showcase Application** | `cd examples/auth-showcase && go test -v -race ./...` | **PASS** — End-to-end browser + MFA + API key + RBAC/tenant showcase without MVC |
| **MVC Composition Integration** | `cd mvc && go test -v -race -run TestMVCAuthIntegration .` | **PASS** — Integrated via `MVCSessionBridge`, `app.Auth`, and `app.AuthGate` |
| **First-Party Code Provenance** | [`ORIGIN_AND_PROVENANCE.md`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/auth/ORIGIN_AND_PROVENANCE.md) | **PASS** — `argon2_blake2b.go` provenance from `primitives/hash` documented |

---

## 3. Unresolved Public Metadata (External Publication Blockers Only)

Per `AGENTS.md` ("No remote owner, repository, public module path, license grant, credentials, or publishing authority has been supplied... Prepare concrete local candidates and identify unresolved public metadata"):

1. **Canonical Public Module Path**: Currently uses `github.com/ericsonweah/rawgo/primitives/auth` for offline local resolution. Before public `pkg.go.dev` indexing, replace `github.com/ericsonweah/rawgo/primitives/auth` with the user-designated public repository path (e.g., `github.com/<org>/rawgo-auth`).
2. **Copyright Holder Name**: Currently attributed to `The RawGo Authors` in `LICENSE`.
