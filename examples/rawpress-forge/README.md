# RawPress Forge (`examples/rawpress-forge`)

First-party multi-tenant server provisioning and zero-downtime site release orchestration reference application built on `rawgo.local/mvc` and RawGo's standalone primitives (`rawgo-queue` `v0.2.0`, `rawgo-pm` `v0.1.0`, `rawgo-access` `v0.2.0`, `rawgo-realtime` `v0.1.0`, `rawgo-observe` `v0.1.0`, `rawgo-security` `v0.2.0`).

## Execution Classification & Boundary

- **Execution Classification**: Controlled local filesystem and OS subprocess reference orchestrator (`os.Symlink` + `os.Rename` + `dir.Sync` atomic release cutover, `/bin/sh` supervised child process groups, and live HTTP site serving at `GET /sites/:siteID/*filepath`). It does not provision paid external cloud VMs or mutate external customer DNS/SSH infrastructure.
- **Zero Forge Domain Coupling in Primitives or MVC**: All Forge domain concepts (`ForgeServer`, `ForgeSite`, release directories, atomic `current` symlink activation) live strictly inside `examples/rawpress-forge`.
- **General-Purpose Primitive & MVC Contracts**:
  - `rawgo.local/primitives/queue` (`v0.2.0`) provides dual-level fenced leases (`LeaseEpoch`, `ResourceEpoch`, `LeaseToken`, `VerifyLease`, `VerifyResourceLease`), distinguishable active cancellation (`StatusCancelling` vs. `StatusCancelled` vs. `StatusCompleted` with `CancelAcknowledged=false` vs. `StatusUncertain` when an external effect is in flight), durable step checkpoints (`RecordStep`), external effect gap tracking (`BeginExternalEffect` / `CompleteExternalEffect` / `StatusUncertain` / `ReconcileUncertainJobs`), resource-scoped conflict policies (`ConflictReject`, `ConflictSerialize`, `ConflictCancelPrevious`), and bounded per-job event replay (`QueryJobEventsSince`, `JobEventWindow`, `SubscribeJobSince`).
  - `rawgo.local/mvc` (`operations_lifecycle.go`) connects `Queue`, `Access`, `ProcessManager`, `Realtime`, `Security`, and `Observe` to provide request-lifetime separation (`context.WithoutCancel`), cryptographic Bearer token authentication (`TokenSigner`), consistent multi-tenant authorization across all 5 operational surfaces (submit, inspect, cancel, logs, SSE stream with `stream.gap` and `operation.state`), and bounded process-group supervised step execution (`RunSupervisedStepCommand` with `MaxLineBytes`, `MaxOutputBytes`, and `PipeDrainDeadline`).

## Verification

```sh
cd examples/rawpress-forge
CGO_ENABLED=1 go test -race -count=1 -v ./...
go run .
```
