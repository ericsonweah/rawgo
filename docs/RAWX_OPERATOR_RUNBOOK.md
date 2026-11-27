# RawX Infrastructure Operator Runbook (`rawx-ops`, `rawx-forge`, `rawx-cloud`)

This runbook covers operator setup, upgrades, credential lifecycle, failure diagnosis, release rollback vs. persistent-data backup/restore, multi-tenant quota tuning, and tenant teardown across the three RawX infrastructure workflows built on RawGo (`go1.27.3`, zero third-party dependencies).

---

## 1. Prerequisites & Offline Build Policy

- **Toolchain**: Go `1.27.x` (`GOTOOLCHAIN=local`), standard POSIX userland (`/bin/sh`), zero external Go packages or npm dependencies.
- **Supported Host Baseline (`rawgo-service/v1`)**: `darwin/amd64`, `darwin/arm64`, `linux/amd64`, `linux/arm64` POSIX hosts supporting process groups (`Setpgid`), advisory file locking (`flock`), atomic symlink replacement (`os.Symlink` + `os.Rename`), and loopback/host TCP + UDP sockets.
- **Environment Flags for Reproducible Local/Air-Gapped Execution**:
  ```sh
  export GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local
  ```
- **Operational Dependencies**:
  - `rawx-ops`, `rawx-forge`, and `rawx-cloud` persist state locally via `primitives/store` (ACID WAL + CRC32), `primitives/queue` (framed WAL + snapshots), `primitives/journal` (CRC32C segmented append-only log), `primitives/vault` (AES-256-GCM encrypted-at-rest secrets), and `primitives/deploy` (content-addressed OCI layers + `fsync` index).
  - Untrusted multi-tenant customer builds/workloads in `rawx-cloud` are **fail-closed** (`ErrUntrustedWorkloadBlocked`) unless a verified kernel namespace / microVM isolation backend is explicitly configured on the target Linux host. Check host isolation posture anytime via:
    ```sh
    cd examples/rawx-cloud && go run ./cmd/rawx-cloud threat-model --json
    ```

---

## 2. Initial Setup & Smoke Verification

### 2.1 Standalone Non-Web CLI & Worker (`examples/rawx-ops`)

```sh
cd examples/rawx-ops
STATE_DIR="/tmp/rawx-ops-prod"

# 1. Initialize encrypted vault, store schema, and operator RBAC
go run ./cmd/rawx-ops init --state "$STATE_DIR" --tenant acme --actor ops-admin --secret DEPLOY_TOKEN=tok_live_9911

# 2. Enqueue an idempotent host command operation
go run ./cmd/rawx-ops submit --state "$STATE_DIR" --tenant acme --actor ops-admin \
  --env prod --idempotency-key op-001 --cmd /bin/echo --arg "hello-infra"

# 3. Drain bounded concurrent workers and inspect secret-scrubbed status
go run ./cmd/rawx-ops worker --state "$STATE_DIR" --concurrency 2 --drain
go run ./cmd/rawx-ops status --state "$STATE_DIR" --tenant acme --actor ops-admin --json
```

### 2.2 RawXForge Control Plane + Disposable Host Agent (`examples/rawx-forge`)

```sh
cd examples/rawx-forge
# End-to-end host enrollment, Ed25519 release attestation, multi-protocol pre-cutover health checks, and cutover:
go run ./cmd/rawx-forge smoke --json
```

### 2.3 RawXCloud Independent Multi-Tenant Platform (`examples/rawx-cloud`)

```sh
cd examples/rawx-cloud
# End-to-end two-tenant provisioning, edge routing, quota admission, usage metering, and reconciliation:
go run ./cmd/rawx-cloud smoke --json
```

---

## 3. Control-Plane & Host-Agent Upgrades (Zero-Workload-Interruption)

1. **Management Control Plane Upgrade (`rawx-forge` / `rawx-cloud`)**:
   - Drain in-flight queue workers cleanly via `SIGTERM` or `svc.Shutdown(ctx)` (`ShutdownCancelInFlight: true` cancels cooperative steps; jobs with committed `BeginExternalEffect` markers transition to `StatusUncertain` rather than aborting running remote workloads).
   - Customer workloads supervised by `HostAgent` (`rawx-forge`) continue serving HTTP, HTTPS/TLS, WebSocket, TCP, and UDP traffic autonomously while the control plane is offline.
   - Start the upgraded control plane binary against the same `DataDir` and run `ReconcileUncertain(ctx)` before resuming normal worker polling.
2. **Host Supervisor / Agent Restart (`pm.Supervisor.Detach` -> `RecoverAndReconcileWithSecrets`)**:
   - Call `sup.Detach(ctx)` before exiting the old agent process so child processes remain running in their own PGIDs while log handles and the `StateDir` exclusive `flock` are released cleanly.
   - On startup of the upgraded agent binary, call `sup.RecoverAndReconcileWithSecrets(secretEnvProvider)` (`primitives/pm`). Live PIDs are identity-verified (`PID` + command + start fingerprint) and re-adopted without restarting healthy customer traffic.

---

## 4. Credential Rotation & Immediate Revocation

1. **Zero-Downtime Host Token Rotation (`rawx-forge`)**:
   - Issue a replacement scoped token via `svc.RotateHostCredential(ctx, tenantID, actorID, hostID, graceWindow)` (`primitives/vault` `RotateScopedToken`).
   - Push `[newHash, oldHash]` to `HostAgent.SetAuthorizedTokenHashes` during the grace window so in-flight RPCs succeed.
   - Once workers pick up the new token from Vault, revoke the old token via `svc.RevokeHostCredential(ctx, tenantID, actorID, hostID, oldTokenID)` and update the host allowlist to `[newHash]`.
2. **Tenant Runtime Secret Updates**:
   - Update secrets via `PutTenantSecret` (`primitives/vault`). Secrets are encrypted at rest (`AES-256-GCM`), zeroized in RAM on `Seal()`, injected into child process environments via `SecretEnvKeys` (never persisted in `pm/state.json`), and scrubbed from surfaced logs via `vault.ScrubSecretValues`.

---

## 5. Failure Diagnosis & Uncertain-Outcome Reconciliation

| Symptom / Error Code | Meaning & Root Cause | Operator Action |
| :--- | :--- | :--- |
| `queue.StatusUncertain` (`ErrUncertainOutcome`) | Worker crashed or lost lease **after** `queue.BeginExternalEffect` (e.g., `host.activate_cutover` or process start) but before recording completion. | Run `rawx-ops reconcile` / `svc.ReconcileUncertain(ctx)` / `cld.ReconcileProvisioning(ctx)`. Queries observed remote/supervisor state first so healthy cutovers mark `EffectReconciledCompleted` without duplicate execution, and half-started orphans are stopped cleanly. |
| `queue.ErrLeaseLost` | A stalled/partitioned worker tried to report progress or complete an external effect after its lease expired and another worker/reconciler advanced `LeaseEpoch`. | Safe to ignore on the stale worker; verify current job state via `GetForTenant` and audit trail via `AuditHistory`. |
| `rpc.ErrStaleEpoch` (`CONFLICT`, `reason=stale_epoch`) | Remote `HostAgent` (`FileEpochFenceStore`) rejected an RPC carrying an outdated `ResourceEpoch` (`incoming < active`). | Confirms fencing worked and prevented a zombie worker from overwriting a newer release or rollback. Inspect `InspectRemoteEnvironment` (`last_epoch`, `active_release_id`). |
| `deploy.ErrStaleReleaseEpoch` | Local `ReleaseLayout` rejected staging or rollback with a monotonic epoch lower than `state.json`. | Re-enqueue a fresh deployment/rollback job so `queue` assigns the next monotonic `ResourceEpoch`. |
| `pm.ErrStateDirLocked` / `store.ErrStoreLocked` | Another supervisor or control-plane process still holds the OS-level exclusive `flock` on `StateDir` / `DataDir`. | Verify old process exited (`ps aux`) before starting a second instance against the same directory. |
| `pre-cutover health check failed` | Candidate release failed HTTP `/healthz`, WebSocket `/ws`, TCP, or UDP readiness probes before symlink/proxy switch. | Active release was **not** disturbed. Inspect journal `deploy.failed` entry and candidate logs (`ha.Supervisor.Logs`) to fix the broken build. |

---

## 6. Release Rollback vs. Persistent-Data Backup & Restore

RawX enforces a strict boundary between **immutable code/config release rollback** and **stateful schema/data recovery**:

1. **Fast Release Rollback (Compatible Schema)**:
   - When `currentSchemaVersion >= targetRelease.MinSchemaVersion` and no incompatible destructive down-migration is required (`targetRelease.AppSchemaVersion >= currentSchemaVersion` or backward-compatible):
   - Trigger `svc.TriggerRollback` (`rawx-forge`). `ReleaseLayout.RollbackToRelease` atomically flips the `current` symlink (`os.Rename`), starts the previous release candidate, verifies health, switches `proxy.Proxy` + TCP/UDP forwarders, and drains the old process (observed recovery: `~340–530 ms`).
2. **Schema-Incompatible Rollback Protection (`deploy.ErrSchemaRollbackIncompatible`)**:
   - If release `v4` migrated persistent data to `schema_version=2` and release `v1` only understands `schema_version=1`, `RollbackToRelease` **blocks** automatic code rollback (`ErrSchemaRollbackIncompatible`) unless explicitly overridden, preventing silent data corruption.
3. **Persistent Database Backup & Restore Procedure**:
   - **Pre-migration Online Backup**:
     - `rawx-forge`: `svc.BackupEnvironmentDB(ctx, tenantID, actorID, envID, backupPath)`
     - `rawx-cloud`: `cld.BackupTenantDB(ctx, tenantID, actorID, tenantID, backupPath)`
     - Uses `store.DB.Backup` + `store.VerifyBackup` (atomic snapshot + SHA-256 manifest; rejects tampered/truncated archives with `store.ErrCorruptBackup`).
   - **Verified Restore**:
     1. Stop or drain writes to the environment/tenant workload.
     2. Run `svc.RestoreEnvironmentDB` (which restores `store.Restore` and records `RecordRestoredSchemaVersion(1)` on `ReleaseLayout`) or `cld.RestoreTenantDB` (observed recovery: `~145 ms`).
     3. Trigger `TriggerRollback` to `rel-v1` (if on `rawx-forge`) and verify application state (`GET /state` or `GET /kv`).
   - **Data-Loss Window (RPO)**: Writes committed **after** `Backup` timestamp `CreatedAt` and **before** `Restore` are lost; record the RPO window (`restoreStartedAt - backupManifest.CreatedAt`) in incident audit notes.

---

## 7. Multi-Tenant Quota Tuning (`rawx-cloud`)

Adjust per-tenant quotas via `TenantQuotas` (`platform.RegisterTenant` / `queue.SetTenantQuota` / `pm.ResourceLimits` / `resilience.KeyedRateLimiter`):

- **Queue Admission**: `MaxPendingJobs` (`queue.ErrTenantQuotaExceeded`), `MaxConcurrentJobs` (prevents one tenant from monopolizing shared workers).
- **Compute / Memory / Process / Disk Guardrails (`pm.ResourceLimits`)**:
  - `MaxMemoryRSSBytes`, `MaxCPUTime`, `MaxChildProcesses`, `MaxWorkDirBytes`.
  - Sampled every `SampleInterval`; violations emit `EventQuotaExceeded`, increment `QuotaViolations`, and terminate the offending process group without impacting sibling tenants.
- **Artifact & Object Storage**:
  - `storage.NewQuotaDisk(prefixDisk, MaxStorageBytes)` enforces object storage caps.
  - `deploy.LayerStore.SetMaxStoreBytes(MaxLayerStoreBytes)` enforces OCI image layer caps (`deploy.ErrStorageQuotaExceeded`).
- **Edge Network Fairness**:
  - `MaxRequestBodyBytes` rejects oversized bodies with `413 Request Entity Too Large`.
  - `resilience.KeyedRateLimiter` enforces per-tenant token-bucket RPS/burst (`429 Too Many Requests`) while keeping other tenants unthrottled.

---

## 8. Tenant Teardown & Metering Reconciliation

1. **Usage Reconciliation (No Live Billing Side Effects)**:
   - Call `cld.Metering.Reconcile(ctx, tenantID, windowStart, windowEnd, authoritativeSnapshot)` to compare `store` usage rollups (`requests`, `egress_bytes`, `cpu_ms`, `memory_mb_sec`, `storage_bytes`, `build_ms`) against ground-truth supervisor/disk counters. Duplicate event IDs are idempotently ignored; delayed events carry both `EventTime` (billing window attribution) and `IngestedAt` (late-arrival flag).
2. **Complete Tenant Teardown**:
   - Execute `cld.TeardownTenant(ctx, tenantID, actorID, tenantID)`:
     1. Stops all tenant processes in `pm.Supervisor`.
     2. Removes edge proxy routes/pools and internal port mappings (`404` on subsequent traffic).
     3. Purges `storage` directory, `LayerStore` blobs, `Vault` secrets (`DeleteTenantSecrets`), and `Access` RBAC policies (`DeleteTenant`).
     4. Calls `Metering.CeaseTenant` (`ErrTenantMeteringCeased`), rejecting any post-teardown usage ingestion and appending a durable `tenant.torn_down` journal record.

---

## 9. Multi-Ecosystem Profiles, Kernel/WASI Untrusted Workloads & Live Operator Console

1. **Selecting a Versioned `rawx.profile/v1` Ecosystem**:
   - Inspect built-in profiles via `deploy.BuiltinProfileCatalog()` (`rawgo-service/v1`, `static-edge/v1`, `wasi-worker/v1`, `node-ssr/v1`, `php-web/v1`, `oci-container/v1`).
   - On **`rawx-forge`**, build and attest multi-ecosystem releases with `svc.BuildAndAttestEcosystemRelease(ctx, req)` (`static-edge/v1` serves immutable files directly with zero child processes; `node-ssr/v1` and `php-web/v1` invoke the host runtime binary with profile-scoped env allowlists).
2. **Admitting Untrusted Tenant Builds & Workloads (`rawx-cloud`)**:
   - **Cross-Platform WASI Edge (`wasi-worker/v1`)**: Call `cld.BuildAndProvisionUntrustedWASI(ctx, req)` to validate imports (`wasi_snapshot_preview1` only), enforce per-request instruction fuel (`MaxFuel`) and memory pages (`MaxMemoryPages`), and mount read-only capability-scoped VFS assets.
   - **Linux Kernel / MicroVM Bundles (`oci-container/v1` / native untrusted)**: Probe host substrates with `deploy.ProbeHostCapabilities(opts)` and materialize verified OCI `1.1.0` (`config.json` + `seccomp-BPF` + `cgroupv2`) and Firecracker (`vm_config.json` + `jailer.json`) bundles via `cld.PrepareUntrustedLinuxKernelBundle(ctx, req)` (fails closed with `ErrUntrustedWorkloadBlocked` on hosts lacking Linux OCI/KVM isolation).
3. **Operating the Live Interactive RawX Console (`examples/rawx-console`)**:
   - Start the live operator console:
     ```sh
     cd examples/rawx-console
     GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawx-console --addr 127.0.0.1:8095 --data-dir ./var/rawx-console
     ```
   - Run the non-interactive WCAG 2.2 AA & topology self-test:
     ```sh
     cd examples/rawx-console
     GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawx-console --self-test --json
     ```
