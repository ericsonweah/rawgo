# `rawgo-pm` (`github.com/ericsonweah/rawgo/primitives/pm`) — Zero-Dependency Process Management & Supervision Primitive

`rawgo-pm` (`v0.1.0`) is RawGo's standalone, 100% zero-third-party-dependency OS process management, supervision, health-probing, log-rotation, and orchestration primitive.

It works directly in any standard Go application without MVC, and integrates into `github.com/ericsonweah/rawgo/mvc` (`app.ProcessManager`) through its supported public API.

---

## Key Capabilities

1. **Deterministic Process State Machine & Single-Waiter Reaping**:
   - Explicit lifecycle states (`defined`, `starting`, `running`, `ready`, `degraded`, `stopping`, `stopped`, `exited`, `failed`, `backoff`, `crash_loop`) validated by `CanTransitionState`.
   - Exactly one goroutine calls `cmd.Wait()` per launched child process, broadcasting exit status and OS `rusage` (`UserCPUTime`, `SystemCPUTime`, `MaxRSSBytes`) to all observers without wait races or zombie accumulation.
2. **Pipe-Keeper Defense & Process-Group Descendant Cleanup**:
   - Creates explicit `os.Pipe()` pairs and enforces `PipeDrainDeadline` (default `250ms`) after child exit so a grandchild that inherits `stdout`/`stderr` can never hang the supervisor's exit waiter.
   - Configures `Setpgid: true` on Unix platforms and delivers stop/kill escalation signals to `-pgid` when `KillProcessGroup: true`, terminating spawned child trees cleanly.
3. **Restart Policies, Bounded Exponential Backoff with Jitter & Crash-Loop Protection**:
   - Supports `RestartAlways`, `RestartOnFailure`, and `RestartNever` across `ModeService` and `ModeOneshot` processes.
   - Computes bounded exponential backoff with cryptographic jitter (`BackoffPolicy`), resets consecutive failure counters after `MinUptimeReset`, and transitions to `StateCrashLoop` when `MaxRestartsInWindow` is exceeded within `RestartWindow`.
   - Intentional `Stop` or `Shutdown` during `StateBackoff` immediately cancels pending timers so stopped processes never resurrect.
4. **Readiness & Liveness Probes (`tcp`, `http`, `exec`, `file`)**:
   - Gates `StateReady` transitions on `ReadinessProbe` and triggers automatic self-healing restarts when `LivenessProbe` exceeds `FailureThreshold`.
5. **Topological Dependency DAG, Scaling & Rolling Restarts**:
   - Validates process manifests with Kahn's algorithm (`ValidateSpecsAndTopologicalOrder`), detecting dependency cycles (`ErrDependencyCycle`) and starting services wave-by-wave (`StartAll`) while shutting down in reverse topological order (`StopAll` / `Shutdown`).
   - Supports dynamic horizontal scaling (`Scale(ctx, name, N)`) and zero-downtime `RollingRestart`.
6. **Bounded Output Ring Buffers, Log File Rotation & Live Pub/Sub Streaming**:
   - Separate `stdout` and `stderr` `RingLineBuffer` instances bounded by both line count and byte budget.
   - `RotatingFileWriter` with `0600` file permissions and size-based backup rotation (`.1`, `.2`, ...).
   - Non-blocking `SubscribeLogs` with configurable slow-consumer drop policies (`SlowConsumerDropOldest`, `SlowConsumerDropNewest`).
7. **PID-Reuse-Safe Durable State Store & Authenticated Local Control Plane**:
   - Atomic `StateStore` (`supervisor_state.json` with SHA-256 integrity verification) and per-instance lease tokens (`ProcessIdentity`) that verify command fingerprints before signaling recovered PIDs.
   - `ControlServer` and `ControlClient` supporting Unix domain sockets (`0600`) and loopback HTTP with constant-time Bearer token authentication, automatic secret environment redaction (`[REDACTED]`), and a full CLI (`RunCLI` / `cmd/rawgo-pm`).

---

## Standalone Quick Start

```go
package main

import (
	"context"
	"fmt"
	"time"

	"github.com/ericsonweah/rawgo/primitives/pm"
)

func main() {
	sup, err := pm.NewSupervisor(pm.SupervisorConfig{
		StateDir: "./var/pm-state",
	})
	if err != nil {
		panic(err)
	}
	defer sup.Shutdown(context.Background())

	_ = sup.Register(pm.ProcessSpec{
		Name:          "worker",
		Command:       "/bin/sh",
		Args:          []string{"-c", "echo 'worker booted'; sleep 5"},
		Mode:          pm.ModeService,
		RestartPolicy: pm.RestartOnFailure,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := sup.Start(ctx, "worker"); err != nil {
		panic(err)
	}

	st, _ := sup.Status("worker")
	fmt.Printf("instance=%s state=%s pid=%d\n", st.InstanceID, st.State, st.PID)
	_ = sup.Stop(ctx, "worker")
}
```

---

## Platform Support Matrix

| Capability | Unix (`darwin`, `linux`, `*bsd`) | Non-Unix (`windows`, etc.) |
|---|---|---|
| Process launch, `stdin`/`stdout`/`stderr` capture & reaping | Supported | Supported |
| Process group creation (`Setpgid`) & `-pgid` tree cleanup | Supported | Degrades gracefully to direct process kill (`PlatformCapabilities.ProcessGroups == false`) |
| POSIX signals (`SIGTERM`, `SIGHUP`, `SIGUSR1`, `SIGKILL`) | Supported | `SIGKILL` / `Process.Kill()` supported; `SIGHUP` returns `ErrUnsupportedPlatformOp` |
| Wait4 `syscall.Rusage` (`UserCPUTime`, `SystemCPUTime`, `MaxRSSBytes`) | Supported | `ResourceUsage.Supported == false` |
| Linux Kernel Namespaces (`CLONE_NEWUSER`/`NS`/`PID`/`UTS`/`IPC`/`NET` + UID/GID maps) & Unified `cgroupv2` Slice Attachment (`ProcessSpec.LinuxIsolation`) | Supported natively on `linux`; fails closed with `ErrLinuxIsolationUnsupported` on `darwin`/`*bsd` | Fails closed with `ErrLinuxIsolationUnsupported` |
| Local Control Plane | Unix domain socket (`0600`) & Loopback TCP | Loopback TCP |

---

## Verification Commands

```bash
cd primitives/pm
GOWORK=off GOPROXY=off go test -race -v ./...
GOWORK=off GOPROXY=off go test -bench=. -benchmem -run=^$ ./...
```
