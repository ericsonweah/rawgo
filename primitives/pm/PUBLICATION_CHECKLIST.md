# `rawgo-pm` Publication & Release Readiness Checklist (`v0.1.0`)

## 1. Architectural & Dependency Compliance
- [x] **Zero Third-Party Dependencies**: `primitives/pm/go.mod` contains zero `require` and zero `replace` directives (`go list -deps ./...` resolves solely to the Go standard library and `github.com/ericsonweah/rawgo/primitives/pm`).
- [x] **Complete Standalone Isolation**: Builds, vets, tests (`-race`), fuzzes, and benchmarks in isolation with `GOWORK=off GOPROXY=off`.
- [x] **Cross-Platform Build Verification**: Verified clean compilation across `GOOS=darwin GOARCH=amd64`, `GOOS=linux GOARCH=amd64`, and `GOOS=windows GOARCH=amd64`.
- [x] **Three-Way Proof**:
  1. Standalone isolated module (`primitives/pm`).
  2. Standalone consumer application without MVC (`examples/pm-showcase`).
  3. MVC composition through public APIs (`mvc/pm_mvc.go` & `mvc/pm_mvc_test.go`).

## 2. Security, Reliability & Failure-Mode Verification
- [x] **No Implicit Shell Execution**: Commands execute directly via `exec.Command` unless `ShellMode: true` is explicitly configured.
- [x] **Secret Environment Redaction**: Sensitive environment variables (`SECRET`, `PASSWORD`, `TOKEN`, `API_KEY`, etc.) are automatically masked as `[REDACTED]` in `ProcessSpec.RedactedCopy()`, `Status()`, `List()`, and control-plane responses.
- [x] **Pipe-Keeper Defense**: Verified by `TestPipeKeeperDefenseAndProcessGroupCleanup` (`PipeDrainDeadline` prevents grandchildren inheriting `stdout`/`stderr` from hanging exit reaping).
- [x] **Process-Group Descendant Cleanup**: Verified by `TestPipeKeeperDefenseAndProcessGroupCleanup` (`Setpgid: true` and `-pgid` termination kill spawned grandchildren).
- [x] **Graceful Stop & SIGKILL Escalation**: Verified by `TestGracePeriodTimeoutAndEscalatedSigkill`.
- [x] **PID-Reuse Protection & State Integrity**: Verified by `TestStateStoreIntegrityAndOrphanReconciliation` (SHA-256 snapshot digest + `ProcessIdentity` lease token & command hash verification).
- [x] **Authenticated Control Plane**: Loopback/Unix-socket enforcement (`0600`) and constant-time Bearer token check verified by `TestControlServerClientAuthAndCLI`.

## 3. Unresolved Public Release Metadata
- Local module path `github.com/ericsonweah/rawgo/primitives/pm` (`v0.1.0`) is ready for tag/publication once public module namespace and license metadata are supplied by the repository owner.
