# Changelog — `rawgo-pm` (`github.com/ericsonweah/rawgo/primitives/pm`)

## `v0.1.0` — 2026-11-04

### Added
- **Core Supervision & State Machine** (`models_config_and_state.go`, `supervisor_and_orchestrator.go`):
  - Explicit 11-state process lifecycle (`defined`, `starting`, `running`, `ready`, `degraded`, `stopping`, `stopped`, `exited`, `failed`, `backoff`, `crash_loop`) with `CanTransitionState`.
  - Single-waiter `cmd.Wait()` ownership per child process with `PipeDrainDeadline` defense against grandchild pipe-keepers.
  - Bounded exponential backoff with cryptographic jitter (`BackoffPolicy`), `MinUptimeReset`, and `MaxRestartsInWindow` crash-loop detection.
  - Readiness and liveness probes (`ProbeTCP`, `ProbeHTTP`, `ProbeExec`, `ProbeFile`) with automatic self-healing restarts.
  - Kahn's algorithm dependency DAG validation (`ValidateSpecsAndTopologicalOrder`), wave-ordered `StartAll`, reverse-ordered `StopAll` / `Shutdown`, dynamic `Scale`, and zero-downtime `RollingRestart`.
- **Platform Process Tree & Signal Handling** (`platform_unix.go`, `platform_other.go`):
  - `PlatformCapabilities` inspection, Unix `Setpgid: true` process-group isolation, `-pgid` descendant termination, and `syscall.Rusage` extraction.
- **Output Capture, Log Rotation & Durable State** (`output_logs_and_state_store.go`):
  - Separate `stdout`/`stderr` `RingLineBuffer` (`0 allocs/op` at steady state), `RotatingFileWriter` (`0600`), non-blocking `SubscribeLogs`, and SHA-256-verified atomic `StateStore` with PID-reuse-safe `ProcessIdentity` leases.
- **Authenticated Local Control Plane & CLI** (`control_and_cli.go`, `cmd/rawgo-pm`):
  - `ControlServer` and `ControlClient` over Unix domain sockets (`0600`) or loopback TCP with constant-time Bearer token auth, secret redaction, and `RunCLI`.
