# RawXForge Operator Runbook

## 1. Initial Control-Plane Bootstrap

1. Build `rawxforge` and `rawxforge-agent` using only the local Go toolchain (`CGO_ENABLED=0`, zero external modules):
   ```sh
   cd apps/rawxforge
   CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off go build -trimpath -ldflags="-s -w" -o ./bin/rawxforge ./cmd/rawxforge
   CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off go build -trimpath -ldflags="-s -w" -o ./bin/rawxforge-agent ./cmd/rawxforge-agent
   ```
2. Start `rawxforge` on an explicit local or private operator bind address:
   ```sh
   ./bin/rawxforge serve --data-dir ./var/rawxforge --addr 127.0.0.1:18090 --rawgo-root ../..
   ```
3. Read the one-time setup token from `./var/rawxforge/bootstrap.token` (`0600`) and open `http://127.0.0.1:18090/bootstrap` (or run `./bin/rawxforge bootstrap-admin`).
4. Submit the setup token, organization name, administrator email, and password (`>= 12` characters). Verify that `./var/rawxforge/bootstrap.token` has been automatically unlinked.

---

## 2. Onboarding Customer Servers (BYOS, 1-Click SSH & Provider Fixture)

### Option A: Turnkey BYOS Linux Kit (Ubuntu 24.04 / 22.04, Debian 12, Hostinger VPS)
1. Open **Servers & Git Sources** (`/servers`), expand **Option A: Turnkey BYOS Bootstrap Kit**, enter the server label, target architecture (`amd64` or `arm64`), RPC port (`9443`), HTTP port (`80`), and HTTPS port (`443`), and click **Generate Turnkey VPS Kit**.
   - RawXForge seals the raw bearer token inside AES-256-GCM Vault and emits only `token_sha256` + `builder_ed25519_pub` in `bootstrap.sh`.
2. Download `rawxforge-agent-linux-<arch>` and `bootstrap.sh`, copy them to the customer host, and run `sudo bash bootstrap.sh`.
3. Copy `/var/lib/rawxforge/agent_cert.pem` from the host into **Verify Readiness** on `/servers` (leaving the token blank to reuse the Vault-sealed credential). RawXForge verifies `NegotiateCapabilities` (`rawx.agent/v2`) and `InspectHost` over pinned TLS 1.3 before marking the host `online`.

### Option B: 1-Click Direct SSH Auto-Provision
- Use **Option B: 1-Click SSH Auto-Provision** on `/servers` or CLI:
  ```sh
  ./bin/rawxforge ssh-provision \
    --data-dir ./var/rawxforge \
    --org-id <org_id> \
    --email <admin_email> \
    --password <admin_password> \
    --name hostinger-pilot-01 \
    --ssh root@<vps_ip> \
    --identity-file ~/.ssh/id_ed25519 \
    --arch auto
  ```
- RawXForge preserves existing SSH `authorized_keys`, OS packages, and unrelated host files outside `/var/lib/rawxforge` and `/etc/systemd/system/rawxforge-agent.service`.

### Option C: Cloud Provider API v2
- Connect a provider token under **Provider Connections** (stored encrypted in Vault).
- Note: In local/unpublished mode, `providers.NewDigitalOceanClient` blocks live `https://api.digitalocean.com` mutations by default (`ErrLiveCloudBlocked`).

---

## 3. Credential Rotation, Emergency Revocation & Supported Host Detach

- **Zero-Downtime Token Rotation**:
  ```sh
  curl -sS -X POST "http://127.0.0.1:18090/api/v1/servers/<server_id>/rotate-token" \
    -H "Authorization: Bearer <admin_token>" \
    -H "Content-Type: application/json" \
    -d '{"org_id":"<org_id>","grace_ttl_sec":900}'
  ```
  RawXForge pushes `[new_sha256, prev_sha256]` over pinned TLS RPC (`UpdateAuthorizedTokens`) before sealing the rotated token in Vault, then automatically prunes `prev_sha256` when the grace window expires.
- **Immediate Token Revocation**:
  Click **Revoke Token** on `/servers` (or `POST /api/v1/servers/<server_id>/revoke-token`). RawXForge clears `tokens.json` (`[]`) on a reachable `HostAgent` and marks the Vault token revoked immediately while leaving running customer workloads untouched.
- **Supported Customer-Host Detach (Idempotent)**:
  1. Preview detach impact (permitted for `viewer`, `operator`, and `admin`):
     ```sh
     ./bin/rawxforge server-detach-preview --server http://127.0.0.1:18090 --token <token> --org-id <org_id> --server-id <server_id>
     ```
  2. Execute supported detach (`admin` / `owner` via **Detach Host** modal on `/servers`, `POST /api/v1/servers/<server_id>/detach`, or CLI):
     ```sh
     ./bin/rawxforge server-detach --server http://127.0.0.1:18090 --token <admin_token> --org-id <org_id> --server-id <server_id> --reason "Customer independent operation"
     ```
  3. Detach wipes `tokens.json` and writes `detached_at.json` on the host agent, seals the Vault credential as detached, transitions the server to `detached · customer-managed`, and blocks future Forge deployments (`409 Conflict` / `ErrServerDetached`) while **preserving all running customer processes, edge ports, TLS certificates, `current/` symlinks, `shared/*` data, and SSH/OS configuration**. Repeating `server-detach` is idempotent (`already_detached: true`).

---

## 4. Handling Failed Candidates, Rollbacks & Uncertain Cutovers

- **Rejected Unhealthy Candidate (`health_rejected`)**: If a new release fails pre-cutover `/healthz`, WS, TCP, or UDP checks, `rawxforge-agent` stops the candidate process group and preserves the existing live release. Inspect the scrubbed log tail on `/operations/<id>`.
- **Verified Rollback**: Open **Deployments & Releases**, click **Rollback Here** on a previous release, and confirm. If persistent database schema version has advanced past what the target release supports (`CurrentSchemaVer > AppSchemaVersion`), RawXForge blocks the unsafe code-only rollback (`ErrSchemaRollbackIncompatible`) until a matching verified backup is restored.
- **Uncertain Cutover Reconciliation (`state = uncertain`)**: If control-to-host connectivity drops during `ActivateCutover`, the operation enters `uncertain` rather than guessing. Restarting `rawxforge` or running `./bin/rawxforge reconcile --data-dir ./var/rawxforge` queries `InspectEnvironment` on the host and reconciles the true live state.

---

## 5. Automated TLS, Verified Backups & Standalone Offboarding

- **TLS Issuance & Renewal**: Navigate to **TLS, Workers & Backups** (`/networking`) to issue or renew X.509 certificates via `primitives/acme` and push updated SNI certificates atomically (`UpdateTLSConfig`) without dropping active HTTPS connections.
- **Verified Backups & Restore Drills**: Click **Capture & Verify Backup** (or `./bin/rawxforge backup`) to snapshot `shared/*` with SHA-256 verification and disposable restore testing (`RestoreTested = true`). Verify end-to-end recovery into an isolated staging environment via `./bin/rawxforge restore --backup-id <bkp_id> --env-id <staging_env_id>`.
- **Self-Contained Portable Offboarding Bundle**: Download at any time (before or after host detach, and even when subscription entitlement is expired) via **Billing & Offboarding -> Download Offboarding Bundle (`.tar.gz`)**, `GET /api/v1/export?org_id=<org_id>`, or `./bin/rawxforge export`. Each environment folder includes `release_current.tar.gz`, `persistent_shared.tar.gz`, `release_manifest.json`, `config.env.template`, `systemd/app.service`, `proxy/Caddyfile`, and a self-extracting `bin/run-standalone.sh` requiring zero RawXForge binaries.
