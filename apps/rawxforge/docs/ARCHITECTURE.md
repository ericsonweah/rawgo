# RawXForge Architecture & Failure Boundaries

## 1. System Topology

RawXForge separates the **Management Control Plane** (`cmd/rawxforge`) from the **Autonomous Customer-Host Agent** (`cmd/rawxforge-agent`) so customer applications never depend on the availability of RawXForge's control plane to serve live traffic.

```mermaid
flowchart LR
  subgraph ControlPlane["RawXForge Control Plane (cmd/rawxforge)"]
    UI["Vuexy SSR UI + Vanilla JS SSE"]
    API["REST API + Signed Webhooks"]
    Core["RawGo mvc/core + RBAC + Audit"]
    Store["Transactional WAL Store (22 Tables)"]
    Vault["Unsealed Vault (AES-256-GCM)"]
    Queue["Durable Leased Queue + Scheduler"]
    Builder["Isolated 8-Framework Builder + Ed25519 Signer"]
    ACME["RFC 8555 ACME Client + Renewal Loop"]
    Bill["Sandbox Billing + Offboarding Exporter"]
  end

  subgraph CustomerHost["Customer-Controlled Host (cmd/rawxforge-agent)"]
    RPC["TLS 1.3 RPC (rawx.agent/v2) + Epoch Fence"]
    Edge["Local Edge Proxy (HTTP / HTTPS SNI / WS / TCP / UDP)"]
    PM["pm.Supervisor (PGID Process Groups + Restart Backoff)"]
    Layout["Immutable Releases (releases/<id>) + Shared State (shared/*)"]
    Layers["Content-Addressed OCI LayerStore"]
  end

  Operators["Operators (Browser / CLI)"] --> UI
  Operators --> API
  GitHub["GitHub Push Webhooks"] --> API
  UI --> Core
  API --> Core
  Core --> Store
  Core --> Vault
  Core --> Queue
  Core --> Bill
  Queue --> Builder
  Queue --> ACME
  Queue -- "Pinned TLS 1.3 + Scoped Bearer + Epoch + Idempotency Key" --> RPC
  RPC --> Layers
  RPC --> Layout
  RPC --> PM
  RPC --> Edge
  Users["End-User Traffic (HTTP/HTTPS/WS/TCP/UDP)"] --> Edge
  Edge --> PM
```

---

## 2. Package Layout (`apps/rawxforge`)

- `cmd/rawxforge/main.go` — Control-plane server, `doctor`, `verify-boundaries`, and `mint-agent-token` CLI.
- `cmd/rawxforge-agent/main.go` — Customer-host supervisor, TLS 1.3 RPC server, and local multi-protocol edge daemon.
- `internal/domain/` — Tenant-scoped models (`OrgID` on all tenant entities) and 4 versioned `store.Migration` steps across 22 tables.
- `internal/profiles/` — Versioned `rawxforge.profile.ext/v2` contracts for all 8 frameworks, host runtime/source discovery, sanitized isolated build execution, SRI manifest generation, Ed25519 artifact signing, and deterministic `tar.gz` extraction with zip-slip/symlink/bomb defenses.
- `internal/agent/` — `rawx.agent/v2` (plus `v1` compatibility) RPC protocol, Ed25519 attestation verification, candidate staging, pre-cutover readiness probes, atomic symlink & proxy cutover, rollback, worker/cron supervision, and consistent backup/restore.
- `internal/control/` — Control-plane service composing `mvc/core`, RBAC multi-tenancy, Vault secret management, durable queue operations, uncertain-cutover crash reconciliation, SSR HTML + JSON + SSE HTTP routes.
- `internal/providers/` — DigitalOcean REST API v2 provisioning client (with live-cloud safety block unless explicitly authorized), cloud-init hardening renderer (`ufw`, non-root user, SSH key-only, systemd), and BYOS onboarding scripts.
- `internal/vcs/` — SSRF-safe Git checkout (pinned `GIT_TERMINAL_PROMPT=0`, symlink verification, blocked `169.254.169.254` / `fd00:ec2::254` / `file://` system paths) and GitHub HMAC-SHA256 webhook verification with replay/out-of-order protection.
- `internal/billing/` — Sandbox commercial catalog (`config/commercial.v1.json`), Luhn PAN rejection, signed billing webhooks, and non-destructive expired-entitlement enforcement.
- `internal/boundary/` — Automated verifier enforcing Boundary A (RawGo zero-dep + primitive isolation), Boundary B (Vuexy SHA-256 asset inventory), and `HANDOFF_MANIFEST.json` integrity.

---

## 3. Durable Operation & Release Lifecycle

### Operation State Machine

```mermaid
stateDiagram-v2
  [*] --> accepted
  accepted --> queued
  queued --> running
  queued --> cancelled
  running --> succeeded
  running --> failed
  running --> cancelled
  running --> uncertain : Cutover RPC timeout / crash
  uncertain --> succeeded : ReconcileUncertainOperations confirms host active_release_id == candidate
  uncertain --> failed : ReconcileUncertainOperations confirms previous release remained active
```

### Atomic Health-Gated Cutover & Uncertain Outcome Reconciliation

1. **Environment Lock & Monotonic Epoch**: Only one mutating deployment/rollback operation may run per `EnvID` (`ErrEnvironmentBusy`). Each operation acquires a monotonically increasing `ResourceEpoch` persisted in `rf_operations` and enforced on the host via `rpc.FileEpochFenceStore` (stale workers cannot overwrite newer state).
2. **Isolated Build & Ed25519 Attestation**: Source is checked out at an exact commit SHA into a `0700` workspace, built with sanitized environment variables, hashed into content-addressed OCI layers (`primitives/deploy`), and signed with the control plane's Ed25519 key.
3. **Host Staging & Pre-Cutover Readiness**: `StageAndVerify` verifies the Ed25519 signature and archive SHA-256 on the customer host, unpacks into `envs/<env_id>/releases/<release_id>`, links persistent directories (`shared/data`, `shared/uploads`, etc.), starts the candidate on an ephemeral loopback port under `pm.Supervisor`, and probes HTTP `/healthz` (plus framework TCP/UDP readiness) **before** touching live edge routing.
4. **Failure Before Cutover**: If `/healthz` returns non-2xx (e.g., `503`), the candidate process group is terminated immediately, the release is marked `rejected_unhealthy`, and the currently active release continues serving 100% of live traffic uninterrupted.
5. **Uncertain Cutover Recovery**: Before calling `ActivateCutover`, the control plane persists `State = OpUncertain` in `rf_operations`. If the network drops or `rawxforge` crashes mid-RPC, `ReconcileUncertainOperations` queries `InspectEnvironment` on startup (and on operator demand) to inspect the host's actual `active_release_id` and resolves the operation truthfully to `succeeded` or `failed` without blind duplicate restarts.

---

## 4. Autonomous Customer Workload Survival

- Customer traffic (`HTTP`, `HTTPS` with SNI TLS certificates, `WebSocket`, `TCP`, and `UDP`) terminates directly on the customer host's `rawxforge-agent` listeners (`primitives/proxy` + TLS + per-environment TCP/UDP forwarders) backed by `pm.Supervisor` and durable on-disk state (`envs_runtime.json`, `sni_certs.json`).
- If the RawXForge control plane is stopped, upgraded, or unreachable, all deployed customer applications, SNI TLS certificates, WebSocket upgrades, dedicated TCP/UDP streams, and background workers continue serving traffic with zero degradation (including across `rawxforge-agent` daemon restarts).
