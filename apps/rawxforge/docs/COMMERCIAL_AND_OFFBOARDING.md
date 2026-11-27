# Commercial Plans, Supported Detach & Zero-Lock-In Customer Offboarding

## 1. Commercial Catalog & Clear Cost Separation

RawXForge's commercial configuration lives in [`commercial.v1.json`](../config/commercial.v1.json) and is executed through `internal/billing/commercial.go` atop `primitives/payment` in **strict deterministic sandbox mode** (`EnvSandbox` — zero live payment gateway charges).

> **Executive Pricing Notice:** Dollar amounts in `config/commercial.v1.json` (`starter`, `growth`, `scale`) are pre-launch sandbox templates for engineering verification only and require explicit FIRST PRINCIPLE LAB, LLC sign-off before live billing gateway activation.

### Cost Boundary Disclosure
- **RawXForge Subscription**: Covers **only** the optional server provisioning, multi-framework build/deployment orchestration, automated operations, and team control plane.
- **Customer Infrastructure**: Customers contract with and pay their chosen cloud, VPS, DNS, or hardware providers directly (e.g., Hostinger VPS, DigitalOcean, Hetzner, AWS, or on-premise hosts).
- **RawXCloud**: Company-hosted managed compute metering belongs to the separate RawXCloud product, not RawXForge.
- **All 8 Frameworks Included**: Every plan permits deploying any combination of `NexosJs`, `RawNode`, `RawGo`, `RawPy`, `RawPHP`, `RawPress`, `RawRust`, and `RawCPP` inside a single organization and project.

---

## 2. Payment Security & Webhook Reconciliation

- Raw payment card numbers (Luhn PANs) and CVVs are strictly rejected (`payment.ValidateNoRawCardData` -> `ErrPanOrCvvForbidden`); only tokenized payment method references are accepted.
- Subscription charges carry idempotency keys so retried submissions never double-charge.
- Billing webhooks (`POST /webhooks/billing`) verify constant-time HMAC-SHA256 signatures (`Stripe-Signature` timestamp + payload digest) and deduplicate `event_id`s in `rf_billing_events`.

---

## 3. Non-Destructive Expired-Entitlement Policy

When an organization's subscription enters `expired_read_export_only` (after its grace window):
1. **Never Stops Workloads**: Running customer applications, databases, TLS listeners, and background workers on customer hosts are **never** stopped, throttled, or altered.
2. **Never Deletes Data**: Customer repositories, releases, backups, and audit logs remain intact.
3. **Read, Export & Host Detach Always Enabled**: Operators retain full UI/API read visibility, 100% access to `GET /api/v1/export` offboarding bundles, and supported host detach (`POST /api/v1/servers/:id/detach`); only new control-plane mutations (`CreateProject`, `TriggerDeployment`, etc.) return `ErrEntitlementExpired` until renewed.

---

## 4. Supported Customer-Host Detach (`detached · customer-managed`)

Customers own their servers and may disconnect any enrolled host from RawXForge management at any time:
1. **Preview Detach Impact**: `GET /api/v1/servers/<server_id>/detach-preview?org_id=<org_id>`, CLI `rawxforge server-detach-preview`, or the **Detach Host** modal on `/servers` enumerates every preserved workload, `shared/*` directory, and credential to be revoked.
2. **Idempotent Disconnect**: `POST /api/v1/servers/<server_id>/detach`, CLI `rawxforge server-detach`, or **Confirm Detach & Preserve Workloads** invokes `DetachHost` on `rawxforge-agent` to clear `tokens.json` (`[]`) and record `detached_at.json`, revokes the Vault-sealed host token, and marks the server `detached`.
3. **Zero Workload Disruption**: Active customer processes, HTTP/HTTPS/WS/TCP/UDP ports, SNI TLS certificates, `current/` symlinks, `shared/*` persistent data, and customer SSH/firewall settings remain 100% running and untouched. New control-plane deployments to the detached host fail fast with `409 Conflict` (`ErrServerDetached`).

---

## 5. Self-Contained Portable Offboarding Bundle

At any time — both before **and** after detaching a server — customers can download a SHA-256-verified `.tar.gz` archive (`GET /api/v1/export?org_id=<id>` or `rawxforge export`) containing:
- `organization_manifest.json` — Complete inventory of projects, services, environments, releases, secret key names/fingerprints (zero plaintext secret leakage), and servers.
- `README_STANDALONE_OFFBOARDING.md` — Step-by-step instructions to operate independently without RawXForge or `rawxforge-agent`.
- `environments/<slug>-<env_id>/release_current.tar.gz` — Complete immutable active release artifact (ready to unpack and run on any compatible Linux/Unix host).
- `environments/<slug>-<env_id>/persistent_shared.tar.gz` — Verified snapshot of the environment's persistent `shared/*` data directory.
- `environments/<slug>-<env_id>/release_manifest.json` — Entrypoint, runtime binary, health path, and SHA-256 digests.
- `environments/<slug>-<env_id>/config.env.template` — Non-secret environment variables plus placeholder entries for Vault secrets.
- `environments/<slug>-<env_id>/systemd/app.service` & `proxy/Caddyfile` — Standard Linux supervision and reverse-proxy configs.
- `environments/<slug>-<env_id>/bin/run-standalone.sh` — Self-contained POSIX launcher that unpacks `release_current.tar.gz` + `persistent_shared.tar.gz`, loads `config.env`, and boots the application with zero RawXForge code.
