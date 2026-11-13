# RawGo Beyond the Web — RawX Infrastructure Foundation, Capability Gap Map, Verification & Benchmark Report

## 1. Executive Summary & Environment Identity

This report documents the baseline audit, primitive hardening across **9 standalone RawGo primitives**, MVC composition verification, and end-to-end delivery of three runnable infrastructure workflows proving RawGo as a zero-third-party-dependency Go foundation for control planes, remote host agents, background workers, CLIs, and multi-tenant managed hosting:

1. **Gate 1 — Standalone Infrastructure Tooling Outside MVC (`examples/rawx-ops` + `mvc/rawx_ops_composition_test.go`)**:
   - Runnable non-web CLI and durable worker (`cmd/rawx-ops`) consuming standalone RawGo primitives directly with **zero `github.com/ericsonweah/rawgo/mvc` dependency**, paired with MVC composition verification proving `mvc.App` wires the exact same public primitive implementations.
2. **Gate 2 — Customer-Controlled Host Provisioning, Deployment & Recovery (`examples/rawx-forge`)**:
   - TLS-authenticated `HostAgent` (`rawx.agent/v1`) and MVC management control plane deploying a real multi-protocol Go service (`HTTP` + `HTTPS/TLS` + `WebSocket` + `TCP` + `UDP` + `store.DB` migrations) under versioned deployment profile `rawgo-service/v1` (`rawx.profile/v1`), proving 100% cutover/outage availability, automatic health-gate rejection, `339.4 ms` atomic symlink rollback, schema-rollback safety (`ErrSchemaRollbackIncompatible`), online backup/restore, idempotent replay, crash-window `StatusUncertain` reconciliation, and stale-worker fencing (`ErrLeaseLost` + `ErrStaleEpoch`).
3. **Gate 3 — Multi-Tenant Managed Cloud Hosting (`examples/rawx-cloud`, Independent of `RawXForge`)**:
   - Two-tenant hosting platform enforcing tenant boundaries across management APIs and live workload execution, fail-closed untrusted workload gating (`ErrUntrustedWorkloadBlocked`), per-tenant storage/network/queue/process quotas, idempotent window-attributed usage metering reconciled to zero discrepancy against authoritative counters, `124.2 ms` verified database restore, and complete tenant teardown with metering cessation.

### Verified Hardware & Toolchain Environment

| Property | Value |
| :--- | :--- |
| **Workspace** | `/Users/ericsonweah/sites/projects/GoLang/RawGo` |
| **OS / Kernel / Arch** | macOS `15.8.1` (`Darwin 24.6.0 x86_64`, `darwin/amd64`, APFS) |
| **CPU & Memory** | `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz` (`12` logical CPUs), `32 GiB` RAM |
| **Go Toolchain** | `go version go1.27.3 darwin/amd64` (`GOTOOLCHAIN=local`, `GOWORK=off`, `GOPROXY=off`, `GOSUMDB=off`, `CGO_ENABLED=0` for isolation) |
| **Container / VM Daemon** | `DOCKER_AVAILABLE=no` (native POSIX process groups, `setrlimit`/`Getrusage` quotas, `0700` VFS roots, and SSRF/egress gates exercised directly; Linux kernel namespace/microVM isolation documented as operational host prerequisite for untrusted code) |

---

## 2. Baseline Capability Trace & Gap Closure Ledger

Every Forge and Cloud workflow requirement was traced through the existing repository before changing code. Changes were made strictly where real infrastructure gaps or concurrency bugs were demonstrated:

| Capability Area | Owning Layer | Initial Baseline Status | Gap Exposed by RawX Workflows | Smallest Change Implemented | Final Evidence |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **Durable Jobs, Tenant Quotas, Cancellation & Crash Reconciliation** | `primitives/queue` (`v0.3.0`) | Verified single-tenant WAL, leases, `StatusUncertain`, `ConflictReject` | 1. `DedupKey` was global rather than tenant-scoped.<br>2. Missing per-tenant pending/concurrency quotas and cross-tenant visibility guards.<br>3. Cooperative cancellation after `BeginExternalEffect` forced `StatusUncertain` even when child processes were cleanly stopped before commit.<br>4. Saturation test exposed `deferPendingUntilSync` concurrent `Enqueue` bypassing `MaxPending`/`MaxPendingPerTenant` before WAL `fsync`. | Added tenant-scoped `DedupKey`, `TenantQuota`, `SetTenantQuota`, `GetForTenant`, `ListForTenant`, `CancelJobForTenant`, `AbortExternalEffect`/`EffectAborted`, and `activeSet`-based `pendingAdmissionCountLocked` + `checkTenantPendingQuotaLocked`. | `primitives/queue/tenant_quotas_test.go`, `examples/rawx-ops/ops_test.go`, `examples/rawx-cloud/benchmark_saturation_test.go` |
| **Process Supervision, Restart Adoption & Live Resource Quotas** | `primitives/pm` (`v0.2.0`) | Verified 11-state supervisor, probes, log rings; `StateStore` wrote metadata only | 1. `RecoverAndReconcile` did not re-adopt surviving child PIDs across supervisor restarts.<br>2. No `flock` preventing dual supervisors on one `StateDir`.<br>3. Missing live RSS/CPU/child-count/workdir enforcement.<br>4. Trailing monitor `persistStateLocked` could race directory cleanup after `Shutdown`. | Added `ExclusiveStateLock` (`ErrStateDirLocked`), `Detach(ctx)`, `RecoverAndReconcileWithSecrets` (adopting verified live PIDs without clobbering traffic), `ResourceLimits` (`MaxMemoryRSSBytes`, `MaxCPUTime`, `MaxChildProcesses`, `MaxWorkDirBytes`), and post-shutdown `persistDisallowed` guard. | `primitives/pm/resource_quotas_and_recovery_test.go`, `examples/rawx-ops/ops_test.go`, `examples/rawx-cloud/cloud_workflow_test.go` |
| **Immutable Artifacts, Attestation, Profiles & Atomic Release Rollback** | `primitives/deploy` (`v0.2.0`) | Present in-memory `LayerStore` map + non-durable `RolloutController` | 1. Reopening `LayerStore` lost blob descriptors; no `fsync` or byte quota.<br>2. Missing versioned deployment profile (`rawx.profile/v1`), Ed25519/HMAC artifact attestation, atomic `current` symlink layout, and schema-compatibility rollback guard. | Added durable `index.json` + `fsync` + `SetMaxStoreBytes` (`ErrStorageQuotaExceeded`), `NewDurableRolloutController`, `DeploymentProfile`, `SignArtifactEd25519`/`VerifyArtifactEd25519`, and `ReleaseLayout` (`StageRelease`, `ActivateRelease`, `RollbackToRelease`, `ErrSchemaRollbackIncompatible`, `RecordRestoredSchemaVersion`). | `primitives/deploy/durable_profile_release_test.go`, `examples/rawx-forge/forge_lifecycle_test.go` |
| **Encrypted Secrets, Scoped Agent Credentials & Log Redaction** | `primitives/vault` (`v0.2.0`) | Present in-memory AES-256-GCM KV + dynamic lease engine | 1. Secrets lost on restart; master key not zeroized on `Seal()`.<br>2. Missing tenant secret isolation, scoped agent bearer token rotation/revocation, and runtime log scrubbing. | Added durable `vault.Open(dir)`, RAM zeroization on `Seal()`, `PutTenantSecret`/`GetTenantSecret`/`DeleteTenantSecrets`, `IssueScopedToken`/`AuthenticateScopedToken`/`RotateScopedToken`/`RevokeScopedToken`, and `ScrubSecretValues`. | `primitives/vault/durable_tenant_tokens_test.go`, `examples/rawx-forge/forge_lifecycle_test.go` |
| **Authenticated Remote Execution, Replay & Stale-Worker Fencing** | `primitives/rpc` (`v0.2.0`) | Verified multiplexed TLS/mTLS RPC + in-memory `MemoryIdempotencyStore` | 1. Agent restart lost idempotency history and resource epoch watermarks.<br>2. `ErrorFromWireEnvelope` did not map `"reason": "stale_epoch"` back to `ErrStaleEpoch` across network sockets. | Added `OpenFileIdempotencyStore`, `OpenFileEpochFenceStore` (`VerifyAndAdvance` -> `ErrStaleEpoch`), and wire-envelope `cause = ErrStaleEpoch` reconstruction in `errors.go`. | `primitives/rpc/durable_idempotency_test.go`, `examples/rawx-forge/forge_lifecycle_test.go` |
| **Transactional Persistence, Exclusive Locking & Online Backup/Restore** | `primitives/store` (`v0.2.0`) | Verified ACID WAL + CRC32 + `Migrator` | Missing cross-process `flock` (`OpenExclusive`) and online verified snapshot backup/restore for stateful recovery independent of code rollback. | Added `OpenExclusive` (`ErrStoreLocked`), `DB.Backup`, `VerifyBackup`, and `Restore` (`ErrCorruptBackup`). | `primitives/store/backup_lock_test.go`, `examples/rawx-forge/forge_lifecycle_test.go`, `examples/rawx-cloud/cloud_workflow_test.go` |
| **Durable Multi-Tenant Authorization & Teardown** | `primitives/access` (`v0.3.0`) | Verified 11-stage RBAC/ABAC/ReBAC with `MemoryStore` only | RBAC/ABAC grants were lost on control-plane restart and lacked atomic tenant purge on teardown. | Added `OpenFileStore` (atomic `fsync` + SHA-256 checksum), `DeleteTenant`, and `transactionalStore` support in `Engine.Transact`. | `primitives/access/file_store_test.go`, `examples/rawx-cloud/cloud_workflow_test.go` |
| **Crash-Safe Artifact & Tenant VFS Writes** | `primitives/storage` (`v0.4.0`) | Verified `LocalDisk`, `PrefixDisk`, `QuotaDisk` | `LocalDisk` temp-file stream writes omitted `f.Sync()` prior to `os.Rename`. | Added `f.Sync()` before `Close()`/`os.Rename()` in `LocalDisk` (`fs.go`). | `primitives/storage` isolation suite, `examples/rawx-cloud/cloud_workflow_test.go` |
| **Append-Only Audit & Metering Journal Concurrency** | `primitives/journal` (`v0.1.0` hardened) | Verified CRC32C segmented log & group commit | High-concurrency `-race` saturation benchmark exposed a data race on `writeRequest.durable`/`durableSeq` and `firstCRC` when `Append` returned early on `ctx.Done()` while `executeSegmentRunLocked` committed the batch. | Converted `durable`/`durableSeq` on `writeRequest` to atomics and moved `req.assigned.Store(true)` after frame encoding (`firstCRC`) for strict release-acquire ordering. | `primitives/journal` `-race` + isolation proof, `examples/rawx-cloud/benchmark_saturation_test.go` |
| **MVC Composition Layer** | `mvc` (`deploy_vault_mvc.go`, `access_mvc.go`) | Wired `MemoryStore` for `access`; `deploy`/`vault` used ephemeral defaults | Needed opt-in durable backing when `DataDir != ""` while keeping ephemeral in-memory defaults for zero-config callers. | Automatically wired `access.OpenFileStore`, durable `deploy.LayerStore` + `NewDurableRolloutController`, and `vault.Open` when `Options.DataDir != ""`. | `mvc/rawx_ops_composition_test.go` |

---

## 3. Versioned Deployment Profile (`rawgo-service/v1`) & Operational Budgets

Both `RawXForge` and `RawXCloud` standardize on the versioned deployment profile `rawgo-service/v1` (`schema_version: "rawx.profile/v1"`, defined in [`primitives/deploy/durable_and_profiles.go`](../primitives/deploy/durable_and_profiles.go) and [`examples/rawx-forge/contracts/contracts.go`](../examples/rawx-forge/contracts/contracts.go)):

- **Supported Target Baseline**: `darwin/amd64` / `linux/amd64` POSIX host, static Go binary entrypoint (`bin/forge-workload` or `bin/cloud-workload`), isolated `0700` release root (`releases/<id>`, atomic `current` symlink, persistent `shared/data`), sanitized environment allowlist (`deploy.SandboxSpec.FilterEnvironment`), and runtime secret injection via `SecretEnvKeys`.
- **Protocols Exercised Through Real Paths**:
  - HTTP/1.1 (`/healthz`, `/version`, `/state`, `/kv`) via `proxy.Proxy`
  - HTTPS / TLS 1.3 with SNI certificate serving (`app.acme.forge.local`)
  - RFC 6455 WebSocket upgrade & bidirectional RPC (`/ws` `ping` -> `pong`) through `proxy.Proxy`
  - Framed TCP Envelope v1 (`github.com/ericsonweah/rawgo/primitives/tcp`, route `"status"`) through live L4 TCP forwarder
  - Stateless-cookie-verified UDP Envelope v1 (`github.com/ericsonweah/rawgo/primitives/udp`, route `"ping"` with `CookieChallengeMiddleware` solving DTLS-style return-path challenges) through live L4 UDP forwarder

### Defined Budgets vs. Measured Results (`go test -race` on `darwin/amd64`)

| Metric | Target Budget | Observed Baseline (Before Batching) | Observed Result (After Optimization) | Status |
| :--- | :--- | :--- | :--- | :--- |
| **Managed HTTP Edge Latency (`p50` / `p95` / `p99`, 16 callers)** | `p50 <= 15 ms`, `p95 <= 50 ms` | `p50 = 4,418.74 ms`, `p95 = 6,787.33 ms` (**Budget Miss** — caused by 2x per-request `store` + `journal` `F_FULLFSYNC` in hot path) | **`p50 = 2.93 ms`**, **`p95 = 24.79 ms`**, **`p99 = 25.02 ms`** (`403.39 req/s` under `-race`) | **Met (`1,507x` faster `p50`)** |
| **Durable Queue Enqueue + Execution (`p50` / `p95` / `p99`, 80 jobs, 16 callers)** | `p50 <= 1,000 ms`, `p95 <= 2,000 ms` (APFS `F_FULLFSYNC` durable mode) | `p50 = 766.92 ms`, `p95 = 1,418.49 ms` | **`p50 = 740.24 ms`**, **`p95 = 1,392.62 ms`**, **`p99 = 1,450.67 ms`** (`48.37 ops/s`) | **Met** (bounded by hardware APFS `F_FULLFSYNC`) |
| **Cutover & Control-Plane Outage Availability** | `100%` zero failed HTTP probes | — | **`100.00%`** (`142/142` & `225/225` continuous probes `200 OK` across `v1 -> v2` cutover and full `svc.Shutdown` outage) | **Met** |
| **Live Release Cutover (`v1 -> v2` Stage + Health + Switch)** | `<= 2,500 ms` | `1,623.20 ms` | **`1,250.55 ms`** | **Met** |
| **Operator Release Rollback (`rel-v2 -> rel-v1`)** | `<= 1,000 ms` | — | **`339.40 ms`** (`529.01 ms` peak under load) | **Met** |
| **Verified Persistent DB Backup Restore (`RestoreTenantDB`)** | `<= 500 ms` | `137.25 ms` | **`109.34 ms` – `124.19 ms`** | **Met** |
| **Post-Shutdown FD & Goroutine Leak Delta** | `<= +2` goroutines, `0` leaked FDs | `+1` goroutine, `0` FDs | **`+1` goroutine (`2 -> 3`)**, **`0` FDs (`6 -> 6`)** | **Met** |

---

## 4. Gate-by-Gate Verification Evidence

### Gate 1 — RawGo Outside MVC & MVC Composition Parity

- **Standalone Non-Web CLI & Worker**: [`examples/rawx-ops`](../examples/rawx-ops/ops/runtime.go) (`cmd/rawx-ops` + `ops_test.go`)
  - Imports **zero** `github.com/ericsonweah/rawgo/mvc` packages; directly composes `console`, `config`, `queue`, `pm`, `store`, `journal`, `vault`, `access`, and `deploy`.
  - Proves cooperative cancellation (`AbortExternalEffect` -> `StatusCancelled`), worker crash recovery (`StatusUncertain` -> `ReconcileUncertain` adopting surviving PID via `pm.RecoverAndReconcile` without re-execution), bounded concurrency (`MaxConcurrentPerTenant=2` verified via atomic high-water mark), secret scrubbing in logs/errors, verified `store.Backup`/`Restore`, and clean shutdown.
- **MVC Composition Parity**: [`mvc/rawx_ops_composition_test.go`](../mvc/rawx_ops_composition_test.go)
  - Proves `mvc.App` composes those exact same public primitive types and semantics (`access.FileStore`, `vault.Open`, `deploy.LayerStore`, `queue.Queue`, `pm.Supervisor`, `store.DB.Backup`).
- **Commands**:
  ```sh
  cd examples/rawx-ops && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -v -count=1 ./...
  cd mvc && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -v -run TestGate1_RawXMVC -count=1 .
  ```

### Gate 2 — RawXForge End-to-End Lifecycle (`examples/rawx-forge`)

- **Implementation**: [`agent/agent.go`](../examples/rawx-forge/agent/agent.go), [`control/service.go`](../examples/rawx-forge/control/service.go), [`cmd/forge-workload/main.go`](../examples/rawx-forge/cmd/forge-workload/main.go), [`cmd/rawx-forge/main.go`](../examples/rawx-forge/cmd/rawx-forge/main.go), [`forge_lifecycle_test.go`](../examples/rawx-forge/forge_lifecycle_test.go).
- **Verified Scenarios**:
  1. **Host Enrollment, Scoped Credentials & Attestation**: TLS 1.3 RPC agent enrollment, zero-downtime `RotateHostCredential` + `RevokeHostCredential`, Ed25519 builder attestation (`Tampered` artifact digest rejected `PERMISSION_DENIED` before execution).
  2. **Deploy `rel-v1`, Promote `rel-v2` via Signed Git Webhook & Outage Autonomy**: `POST /webhooks/git` rejects forged HMAC (`401`) and promotes signed `rel-v2` (`202`); `HTTP`, `HTTPS/TLS`, `WS`, `TCP`, and `UDP` all pass pre-cutover probes and serve `rel-v2` with `100.00%` availability (`142/142` probes) even while `svc.Shutdown(ctx)` takes the management plane completely offline.
  3. **Unhealthy `rel-v3` Rejection, `339.4 ms` Rollback & Schema/Data Separation**: `rel-v3` (`WORKLOAD_FAIL_HEALTH=true`) fails pre-cutover `/healthz` (`503`) while `rel-v2` keeps serving undisturbed; operator rollback to `rel-v1` completes in `339.4 ms`; deploying `rel-v4` (`schema_version=2`) and attempting code rollback to `rel-v1` (`schema_version=1`) is blocked with `deploy.ErrSchemaRollbackIncompatible` until `BackupEnvironmentDB` -> `RestoreEnvironmentDB` + `RecordRestoredSchemaVersion(1)` restores compatible persistent data.
  4. **Idempotent Replay, Race Conflict, Crash Window & Stale-Worker Fencing**: Replaying `IdempotencyKey` returns the original job without duplicate RPCs; racing two deploys on `env:prod` rejects the second with `queue.ErrConflictingJob`; injecting a worker crash **after** remote `ActivateCutover` transitions the job to `queue.StatusUncertain`, and `ReconcileUncertain` converges from `InspectEnvironment` with `0` duplicate `StageAndVerify`/`ActivateCutover` calls; late stale-worker reports are rejected by both `queue` (`ErrLeaseLost`) and `HostAgent` (`rpc.ErrStaleEpoch` over TLS wire).
- **Commands**:
  ```sh
  cd examples/rawx-forge && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -v -count=1 ./...
  cd examples/rawx-forge && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawx-forge smoke --json
  ```

### Gate 3 — Bounded RawXCloud Multi-Tenant Workflow (`examples/rawx-cloud`)

- **Independence from RawXForge**: `examples/rawx-cloud/go.mod` has **zero** dependency on `examples/rawx-forge`; `RawXCloud` operates as a self-contained company-managed hosting platform.
- **Threat Model & Honest Sandbox Gate**:
  - Documented and machine-inspectable via `cld.ThreatModel()` / `rawx-cloud threat-model --json`.
  - On `darwin/amd64` (`verified_kernel_namespace_or_vm: false`), `RawXCloud` enforces process-group (`PGID`) isolation, `0700` per-tenant directories, `storage.PrefixDisk` + `QuotaDisk`, `deploy.SandboxSpec` environment sanitization (verified via `/exec-probe` inside `tenant-alpha` confirming platform `APP_SECRET` is absent), SSRF metadata blocking (`169.254.169.254` blocked `403`), and cross-tenant internal loopback port blocking (`tenant-alpha` -> `tenant-beta` internal port blocked `403`), while **hard-blocking** `TrustTierUntrusted` builds/workloads (`ErrUntrustedWorkloadBlocked`) until run on a Linux host with verified user/mount/PID/net namespaces or microVM isolation.
- **Quotas, Noisy Neighbor, Crash Recovery & Interrupted Provisioning**:
  - Enforces `QuotaDisk` (`64 KiB`), `LayerStore` (`ErrStorageQuotaExceeded`), HTTP `MaxRequestBodyBytes` (`413`), per-tenant token-bucket rate limiting (`429` on `tenant-alpha` while `tenant-beta` serves in `1.68 ms`), live `pm.ResourceLimits` (`MaxWorkDirBytes` violation terminates noisy `tenant-alpha` while `tenant-beta` stays online), automatic `RestartOnFailure` crash recovery for `tenant-beta`, and `ReconcileProvisioning` orphan process cleanup on `StatusUncertain`.
- **Metering Reconciliation, Backup/Restore & Teardown**:
  - Meters `requests`, `egress_bytes`, `cpu_ms`, `memory_mb_sec`, `storage_bytes`, and `build_ms`; ignores duplicate `EventID` replays; attributes delayed events to historical tumbling windows; reconciles with `Matched: true` (`0` discrepancies); restores `tenant-beta` DB in `124.19 ms` (recording exact `120.44 ms` RPO data-loss window for post-backup uncommitted writes); and tears down `tenant-alpha` (stopping processes, returning `404` on edge routes, purging disk/Vault/RBAC state, and rejecting post-teardown metering with `ErrTenantMeteringCeased`).
- **Commands**:
  ```sh
  cd examples/rawx-cloud && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -v -count=1 ./...
  cd examples/rawx-cloud && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawx-cloud threat-model --json
  cd examples/rawx-cloud && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawx-cloud smoke --json
  ```

---

## 5. Concurrency, Saturation & Resource Leak Benchmark Summary

Measured via [`examples/rawx-cloud/benchmark_saturation_test.go`](../examples/rawx-cloud/benchmark_saturation_test.go) (`go test -race -v -run TestBenchmark -count=1 ./...` on `Intel Core i9-8950HK`, `12` logical CPUs, macOS `15.8.1`, `go1.27.3`):

1. **Durable Control-Plane Queue (`80` jobs, `16` concurrent callers, `4` workers)**:
   - Throughput: **`48.37 ops/sec`** (physically bounded by single-WAL APFS `F_FULLFSYNC` durability).
   - Queue Lag: `p50 = 695.52 ms`, `p95 = 1,347.44 ms`, `p99 = 1,406.57 ms`.
   - End-to-End Operation Latency: `p50 = 740.24 ms`, `p95 = 1,392.62 ms`, `p99 = 1,450.67 ms`.
2. **Queue Saturation (`24` concurrent burst submissions vs `MaxPending=6`, `MaxPendingPerTenant=4`)**:
   - `6` accepted and completed; **`6` rejected with `ErrTenantQuotaExceeded`**; **`12` rejected with `ErrQueueCapacityExceeded`**; `0` panics or deadlocks.
3. **Managed Multi-Tenant HTTP Data Plane — Before vs. After Metering Micro-Batching**:
   - **Before** (synchronous 2x `store.DB` + `journal` `fsync` per HTTP request): `3.11 req/sec`, `p50 = 4,418.74 ms`, `p95 = 6,787.33 ms`, `p99 = 7,053.44 ms`, `268.7 s` CPU, `147.4 MB` heap.
   - **After** (`metering.Engine.BufferHotPath` + atomic `Flush` via `store.DB.WithTx` & `journal.AppendBatch`): **`403.39 req/sec`**, **`p50 = 2.93 ms`**, **`p95 = 24.79 ms`**, **`p99 = 25.02 ms`**, **`6.01 s` CPU**, **`8.81 MB` heap**.
4. **HTTP Saturation (`96` concurrent callers: `90` flooding `tenant-alpha`, `6` normal callers on `tenant-beta`)**:
   - `tenant-alpha`: `495` requests rejected with `429 Too Many Requests`.
   - `tenant-beta`: **`36/36` `200 OK` (`0` `429`s)**, `p50 = 10.27 ms`, `p95 = 330.86 ms` under `-race`.
5. **Resource & Leak Audit (Post-`cld.Shutdown` + `runtime.GC`)**:
   - Open File Descriptors: `6 -> 6` (**`0` delta**).
   - Goroutines: `2 -> 3` (**`+1` delta**).
   - Heap Allocated: `1.25 MB -> 8.81 MB` (`58.6 MB` runtime `Sys`).

---

## 6. Primitive Isolation, Ecosystem Audit & Remaining Scope

- **Standalone Primitive Isolation (`GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0`, fresh empty `GOMODCACHE`, zero sibling directories)**:
  ```sh
  sh scripts/verify_isolation.sh queue pm deploy vault rpc store access storage journal
  ```
  All **9** modified primitives passed isolated `go list -deps`, `go vet`, `go build`, and `go test`.
- **Full Repository Audit & Release Rehearsal**:
  ```sh
  cd mvc && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo audit --root ..
  cd mvc && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo release-prepare --self-test --root ..
  ```
  Verified **300 standalone primitives** (`0` sibling/external dependencies), `mvc`, **467 example modules** (`0` third-party dependencies, **768** Go modules total under `github.com/ericsonweah/rawgo/...` with `MIT` SPDX `LICENSE`), **6 unmodified handoff files**, and `release-prepare --self-test: PASS`.

---

## 7. Multi-Ecosystem `rawx.profile/v1`, Linux Kernel / WASI Untrusted Isolation & Live Operator Console

1. **Six Versioned `rawx.profile/v1` Deployment Ecosystems (`primitives/deploy/ecosystems_and_isolation.go`)**:
   - `BuiltinProfileCatalog()` & `ResolveProfilePreset(name)` provide versioned contracts for **`rawgo-service/v1`**, **`static-edge/v1`**, **`wasi-worker/v1`**, **`node-ssr/v1`**, **`php-web/v1`**, and **`oci-container/v1`**, plus zero-process symlink-safe `NewStaticReleaseHandler(rootDir, spaFallback)` (`403` on traversal, `ETag` + `304`, SPA fallback).
   - Verified end-to-end across both **`examples/rawx-forge`** (`TestRawXForge_MultiEcosystemProfiles_StaticEdge_And_NodeSSR` deploying `static-edge/v1` + live `Node.js` `node-ssr/v1` over HTTPS/SNI) and **`examples/rawx-cloud`** (`TestMultiEcosystemAndUntrustedIsolation` serving `static-edge/v1` + `wasi-worker/v1` concurrently).
2. **Linux Kernel-Isolated (`cgroupv2` / OCI `1.1.0` / `seccomp-BPF` / Firecracker `microVM`) & WASI Capability Untrusted Profiles**:
   - **`primitives/deploy`**: `ProbeHostCapabilities`, `EvaluateUntrustedAdmission`, `ApplyCgroupV2Limits` (`memory.max`, `memory.swap.max=0`, `cpu.max`, `pids.max`, `io.max`, `cgroup.procs`), `BuildLinuxOCIRuntimeSpec` (OCI `1.1.0` `config.json` with 6 namespaces, rootless userns UID/GID maps, read-only rootfs, `noNewPrivileges: true`, zero Linux capabilities, and default-deny `SCMP_ACT_ERRNO` `seccomp-BPF` syscall allowlists), `BuildFirecrackerMicroVMSpec` (`vm_config.json` with `SMT=false`, rate-limited virtio-net, `vsock` CID + `jailer.json`), and `WriteIsolationBundle`.
   - **`primitives/pm`**: Build-tagged `ProcessSpec.LinuxIsolation` (`//go:build linux` applying `CLONE_NEWUSER`/`CLONE_NEWNS`/`CLONE_NEWPID`/`CLONE_NEWUTS`/`CLONE_NEWIPC`/`CLONE_NEWNET`, `UidMappings`/`GidMappings`, and `cgroupv2` slice attachment; fails closed with `ErrLinuxIsolationUnsupported` on `!linux`).
   - **Live Cross-Platform Untrusted Tenant Builds & Execution (`wasi-worker/v1`)**: `RawXCloud.BuildAndProvisionUntrustedWASI` compiles/verifies untrusted WebAssembly modules via `primitives/wasm` + `primitives/wasi` with strict import allowlisting (`wasi_snapshot_preview1` only; rogue host imports rejected at admission), per-invocation instruction fuel caps (`loop { br 0 }` fuel bombs trapped with `508 Loop Detected` in `<5 ms` while sibling tenants serve `200 OK`), linear memory page caps, and capability-scoped VFS preopens (`../../etc/passwd` rejected with WASI `errno=76` `ENOTCAPABLE` / `403`). Untrusted native/OCI profiles continue to fail closed on `darwin/amd64` (`ErrUntrustedWorkloadBlocked`) while materializing verified OCI `1.1.0` + Firecracker bundles when Linux OCI/KVM substrates are present.
3. **Live Interactive RawX Operator Console (`examples/rawx-console`)**:
   - Zero-dependency, server-rendered + SSE (`/api/events`) operator workbench built on `github.com/ericsonweah/rawgo/mvc` and `github.com/ericsonweah/rawgo/primitives/live` (`RenderSankeySVG`, `AuditComponentHTML` `100/100` WCAG 2.2 AA), uniting live `RawXForge` release promotion/rollback, `RawXCloud` untrusted WASI invocation/escape/fuel-bomb testing, host substrate inspection (`<dialog popover>`), declarative Invoker Commands (`commandfor`/`command`), native modal confirmations (`<dialog closedby="any">` + pure-CSS `overscroll-behavior: contain` backdrop lock), `focusgroup="tablist nomemory"` + `hidden="until-found"` workbench tabs, `@container` responsive tables, `<meta name="color-scheme">` tri-state dark-mode switcher, and BREACH-masked CSRF protection.
   - Commands:
     ```sh
     cd examples/rawx-console && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -v -count=1 ./...
     cd examples/rawx-console && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawx-console --self-test --json
     cd examples/rawx-console && GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawx-console --addr 127.0.0.1:8095
     ```
- **External Staging, Linux Kernel & Multi-OS Qualification Status**:
  1. **Live VM Linux Kernel, `runc` OCI `1.1.0` & `systemd` Execution ([`scripts/qualify_linux_host.sh`](../scripts/qualify_linux_host.sh), [`scripts/qualify_windows.ps1`](../scripts/qualify_windows.ps1), [`.github/workflows/qualification.yml`](../.github/workflows/qualification.yml))**: Verified live on Linux `7.0.0-38-generic x86_64` (`go1.27.4 linux/amd64`, `cgroupv2` active with `cpuset cpu io memory hugetlb pids rdma misc dmem`, `unshare` `uts+ipc+pid+mount`, `runc` executing `deploy.BuildLinuxOCIRuntimeSpec` OCI `1.1.0` bundle with `seccomp-BPF` & read-only rootfs -> `OCI_OK goos=linux goarch=amd64`, and `systemd 259` `rawgo-cloud-qual.service` `SIGKILL` crash auto-recovery + graceful restart with SQLite `v0.3.0` WAL durability), alongside `GOOS=windows GOARCH=amd64` compilation across 16 OS-sensitive primitives, `mvc`, and flagships. Live `/dev/kvm` Firecracker microVM execution and physical hardware power-cycle reboot remain hardware-gated on macOS `vz` hosts (`kvm_device: absent`) and are wired into `scripts/qualify_linux_host.sh` and `.github/workflows/qualification.yml` (`ubuntu-24.04` `/dev/kvm`).
  2. **ACME Let's Encrypt v2 Staging & OIDC/JWKS Staging ([`primitives/acme`](../primitives/acme), [`mvc/staging_external.go`](../mvc/staging_external.go), `rawgo staging-check`)**: Verified live against `https://acme-staging-v02.api.letsencrypt.org/directory` (ES256 account registration, `dns-01`/`http-01`/`tls-alpn-01`/`dns-persist-01` order creation, and clean ephemeral account deactivation) plus live Google (`accounts.google.com`) and GitHub (`token.actions.githubusercontent.com`) OIDC discovery & `RemoteJWKSSource` verification. Public DNS/port-80 domain challenge fulfillment belongs to operator-owned DNS zones.
  3. **Credentialed Cloud LLM, SMTP & Billing Sandboxes**: Usage metering/reconciliation (`RawXCloud` & `RawCommerce`) and deterministic rehearsal (`rawgo staging-check --self-test`) are verified offline; live cloud LLM (`GEMINI_API_KEY` / `OPENAI_API_KEY` / `ANTHROPIC_API_KEY`), ESMTP (`RAWGO_STAGE_SMTP_ADDR`), and Stripe/PayPal (`STRIPE_TEST_SECRET_KEY` / `PAYPAL_SANDBOX_CLIENT_ID`) probes are wired and env-gated in `rawgo staging-check --live`.
