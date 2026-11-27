# `rawgo-reconcile` Publication & Release Readiness Checklist

## 1. Verified Local Candidates

| Item | Status | Evidence |
| :--- | :--- | :--- |
| **Local Module Path** | Verified | `github.com/ericsonweah/rawgo/primitives/reconcile` (`primitives/reconcile/go.mod`) |
| **Target Version Candidate** | Verified | `v0.1.0` ([CHANGELOG.md](./CHANGELOG.md)) |
| **Go Toolchain Compatibility** | Verified | `go 1.27` (`go1.27.3 darwin/amd64`), cross-compiled for `darwin/amd64`, `darwin/arm64`, `linux/amd64`, `windows/amd64` |
| **Zero Third-Party Dependencies** | Verified | Zero `require` and zero `replace` directives in `go.mod`; verified via `go list -deps -test -json ./...` |
| **Zero Inter-Primitive Dependencies** | Verified | Verified in an isolated temporary directory outside the repository tree (`scripts/verify_isolation.sh`) |
| **Unit, Race, Fuzz, and Benchmark Suite** | Verified | `go test -race ./...` (14 test suites + 2 runnable `Example` functions), 2 fuzz targets, 6 benchmarks ([PERFORMANCE.md](./PERFORMANCE.md)) |
| **Standalone Showcase Application** | Verified | `examples/reconcile-showcase` (`github.com/ericsonweah/rawgo/examples/reconcile-showcase`) |
| **First-Party MVC Integration** | Verified | `mvc/reconcile_mvc.go` & `mvc/reconcile_mvc_test.go` (`github.com/ericsonweah/rawgo/mvc`) |

## 2. Unresolved External Publication Metadata (Requires User / Organization Decision)

Per `AGENTS.md` ("No remote owner, repository, public module path, license grant, credentials, or publishing authority has been supplied. Do not create remote repositories, push source, publish modules or releases, upload artifacts externally, or deploy services under this local assignment"):

1. **Public Module Path / Vanity Domain**: Currently `github.com/ericsonweah/rawgo/primitives/reconcile`. Before external publication, replace `github.com/ericsonweah/rawgo/primitives/reconcile` with the organization's owned public module path.
2. **Remote Git Repository & Tagging Authority**: No remote Git origin or signing key is configured.
3. **Public License Text Confirmation**: `LICENSE` currently records the local RawGo proprietary/pending-grant notice matching all sibling primitives (`primitives/*/LICENSE`).
