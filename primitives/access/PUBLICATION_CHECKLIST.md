# `rawgo-access` Publication & Release Readiness Checklist

## 1. Local Release Candidate Metadata

- **Local Module Path**: `github.com/ericsonweah/rawgo/primitives/access`
- **Target Release Version**: `v0.2.0`
- **Go Toolchain Baseline**: `go 1.27` (`go1.27.3 darwin/amd64` verified)
- **License**: MIT ([`LICENSE`](LICENSE))

---

## 2. Verification Gates

- [x] **Zero Third-Party Dependencies**: `primitives/access/go.mod` has 0 `require` and 0 `replace` directives; `go list -deps -test ./...` contains only Go standard library packages and `github.com/ericsonweah/rawgo/primitives/access`.
- [x] **Complete Standalone Isolation**: Verified via `sh scripts/verify_isolation.sh` in a temporary directory outside the repository with `GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0` and an empty `GOMODCACHE`.
- [x] **Unit & Negative Security Tests**: All tests in `rbac_scopes_ownership_test.go`, `rebac_delegation_concurrency_test.go`, and `http_workflows_negative_test.go` pass.
- [x] **Race Detector**: `GOWORK=off GOPROXY=off GOSUMDB=off go test -race ./...` passes with 0 data races.
- [x] **Fuzz Targets**: `FuzzParsePolicyDocument`, `FuzzMatchPermissionAndScope`, and `FuzzEngineEvaluate` pass.
- [x] **Benchmarks Recorded**: Recorded in [`PERFORMANCE.md`](PERFORMANCE.md).
- [x] **Standalone Consumer Verification**: Verified in [`examples/access-showcase`](../../examples/access-showcase).
- [x] **MVC Integration Verification**: Verified in [`mvc/access_mvc.go`](../../mvc/access_mvc.go) and [`mvc/access_mvc_test.go`](../../mvc/access_mvc_test.go).

---

## 3. Unresolved Public Publishing Metadata (Requires User Confirmation Before Remote Tagging)

Per `AGENTS.md`, no remote module publication or release tagging is performed automatically:
1. Final public Go module path (e.g., `github.com/<owner>/rawgo/primitives/access` vs standalone repository).
2. Copyright holder name in `LICENSE` for public distribution.
