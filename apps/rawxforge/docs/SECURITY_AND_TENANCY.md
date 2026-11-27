# Security, Multi-Tenancy & Secret Handling

## 1. Strict Tenant Isolation (`OrgID` Boundary)

Every non-bootstrap resource in RawXForge (`rf_projects`, `rf_services`, `rf_environments`, `rf_provider_connections`, `rf_servers`, `rf_repositories`, `rf_artifacts`, `rf_releases`, `rf_operations`, `rf_operation_logs`, `rf_secrets`, `rf_domains_tls`, `rf_supervised_workers`, `rf_scheduled_tasks`, `rf_backups`, `rf_audit_events`, `rf_subscriptions`) carries an indexed `org_id` column and is loaded exclusively via `getScopedByID` or `queryByOrg`.

### Organization RBAC Hierarchy

| Role | Rank | Permitted Operations |
| :--- | :--- | :--- |
| `owner` | 50 | Full organization control, member management, billing, servers, Vault secrets, deployments, exports |
| `admin` | 40 | Member management, servers, cloud providers, Vault secrets, deployments, TLS, backups, exports |
| `operator` | 30 | Trigger/cancel deployments, rollbacks, workers/schedules, TLS renewals, verified backups, exports |
| `billing` | 20 | View workspace state, manage sandbox subscription plans, view billing events, download exports |
| `viewer` | 10 | Read-only workspace inspection and standalone offboarding export |

Cross-tenant requests across UI routes, REST API endpoints (`/api/v1/*`), SSE streams (`/api/v1/events`), and offboarding exports (`/api/v1/export`) are denied (`403 Forbidden` / `ErrCrossTenantDenied`) and recorded in `rf_audit_events`.

---

## 2. Zero Default Passwords & Credential Hygiene

- **One-Time Bootstrap Setup Token**: On initial startup with zero users, `rawxforge` generates a random 160-bit token in `<data-dir>/bootstrap.token` (`0600`). Completing `/bootstrap` hashes the administrator password with **Argon2id** (`primitives/hash`), stores `password_hash` in a dedicated non-JSON-serialized column (`User.PasswordHash` carries `json:"-"`), deletes `bootstrap.token`, and permanently disables `/bootstrap`.
- **Session Fixation & CSRF**: Browser sessions regenerate their ID on login/bootstrap (`sess.Regenerate`) and enforce masked per-request CSRF tokens (`mvc/core`). Signed webhook paths (`/webhooks/*`) replace browser CSRF with constant-time HMAC-SHA256 verification.
- **Customer-Host Agent Credentials**:
  - Control-to-Agent RPC runs exclusively over **TLS 1.3** (`primitives/rpc`) with SHA-256 certificate pinning (`VerifyPeerCertificate` against the enrolled server's leaf certificate).
  - Agent tokens are high-entropy bearer credentials (`rfa_<slug>_<hex>`) scoped to a specific `x-rawx-host-scope` (`AgentHostID`); the host stores only SHA-256 digests (`0600`), while `TableServers` assigns globally unique control-plane `ServerID`s so cross-tenant enrollments can never collide.
  - `RotateServerToken` supports a configurable dual-token grace window followed by immediate revocation on the host.

---

## 3. Encrypted Vault Secrets & Non-Reversible Fingerprints

- Plaintext environment secrets, cloud provider API tokens, Git PATs, GitHub webhook secrets, and ACME private keys are stored **exclusively** inside `primitives/vault` (AES-256-GCM encrypted at rest, unsealed via Shamir shares encrypted under a HKDF-derived KEK).
- `SecretMetadata` stores only the key name, version, and a non-reversible truncated HMAC-SHA256 `KeyFingerprint` (`fp_<12hex>`) so operators can confirm secret rotation without ever exposing plaintext in API responses, HTML DOM, operation logs, audit trails, or offboarding exports.
- Known secret values are hydrated from Vault on control-plane startup (`restoreKnownSecretsForRedaction`) and sorted longest-first in `scrubKnownSecrets` so operation logs, build logs, and supervisor output scrub secrets to `[REDACTED]` across restarts before persistence or SSE broadcast.

---

## 4. Input, Archive, SSRF & Untrusted Workload Defenses

- **Command Token & Identifier Validation**: `ValidateCommandTokens` rejects shell metacharacters (`;`, `|`, `&`, `` ` ``, `$(`, `>`, `<`, newlines) across build overrides, migration hooks, supervised workers, and scheduled tasks, and `HostAgent` validates `EnvID`/`ReleaseID` against path traversal (`..`, `/`, `\`). All processes execute via `exec.CommandContext` argument vectors without `/bin/sh -c` interpolation.
- **SSRF, Redirect & Git Option Defenses**: `vcs.ValidateRepositoryURL` and `GitHubBranchHead`'s redirect policy block cloud metadata endpoints (`169.254.169.254`, `100.100.100.200`, `fd00:ec2::254`, `metadata.google.internal`), link-local/loopback addresses (unless `AllowLocalFixtures` is explicitly enabled for local Git dirs), `file://` system paths (`/etc`, `~/.ssh`, `/proc`), HTTP `302` redirects to internal IPs, and leading-dash Git branch/commit option injection.
- **Archive Safety (`ExtractVerifiedTarGz`)**: Enforces SHA-256 verification, rejects `..` traversal, absolute paths, symlinks, hardlinks, FIFOs/devices, excessive file counts, and gzip decompression bombs (`io.LimitReader`).
- **Fail-Closed Untrusted Tier**: Workloads marked `TrustTierUntrustedHostile` require verified Linux container (`IsolationLinuxOCI`) or microVM (`IsolationKVM`) isolation (`deploy.EvaluateUntrustedAdmission`); when unavailable (such as on macOS or without an OCI/KVM substrate), RawXForge fails closed (`ErrUntrustedIsolationRequired`).
- **Foundation Repair A14 (`mvc/inspector_mvc.go`)**: Enforced multi-transport admin authentication across HTTP, WebSocket, TCP, and UDP inspector diagnostics (`mvc/audit_security_test.go`).
