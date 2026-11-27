# First Principle Lab — Hostinger VPS Private-Pilot Operator Runbook

> **Scope Note**: This runbook prepares First Principle Lab's controlled private pilot on a customer-owned Ubuntu 24.04 LTS / Debian 12 `linux/amd64` Hostinger VPS. Per the unpublished workspace rule, **zero commands in this workspace touch any live Hostinger VPS, public DNS zone, Let's Encrypt production CA, or live payment gateway** until the operator explicitly executes them during the scheduled pilot window.

---

## 1. Pre-Pilot Host & Control-Plane Checklist

1. **Target VPS Baseline (Customer-Owned Hostinger KVM VPS)**:
   - OS / Arch: Ubuntu 24.04 LTS or Debian 12 (`linux/amd64`, `>= 2 vCPU`, `>= 4 GiB RAM`, `>= 40 GiB NVMe`, `>= 20%` free disk).
   - Required Runtimes on Target VPS for Launch Profiles (`nexosjs/v1`, `rawnode/v1`, `rawgo/v1`):
     - `node >= 22.x` (`NexosJs`, `RawNode`), `git >= 2.39`, `tar`, `gzip`, `systemd`, `ufw` (optional).
     - Additional runtimes only when enabling secondary family profiles on that VPS: `python3 >= 3.12` + `sqlite3` (`RawPy`), `php >= 8.2` CLI (`RawPHP` / `RawPress`), `mariadbd` + `wp` (`RawPress` `wordpress-mariadb-bridge`).
   - Snapshot the VPS in the Hostinger panel before initial agent enrollment so baseline OS state can be restored in one click if needed.

2. **Control-Plane Packaging & Verification (Builder Host)**:
   ```sh
   cd apps/rawxforge
   ./bin/rawxforge verify-boundaries --rawgo-root ../.. --app-root .
   ./bin/rawxforge doctor --rawgo-root ../..
   ./bin/rawxforge pilot-kit \
     --app-root . \
     --out ../../dist/hostinger-pilot-kit \
     --server-id srv_hostinger_pilot_01 \
     --name hostinger-pilot-01 \
     --arch amd64 \
     --pilot-domain pilot.firstprinciplelab.internal
   ```
   - `pilot-kit` cross-compiles `rawxforge-agent-linux-amd64`, emits UFW-hardened `bootstrap.sh` (`TOKEN_SHA256` + `BUILDER_PUB_HEX`, zero raw bearer token), writes `0600` `operator-enrollment-secret.json`, and generates `staging-preflight-checklist.md` + `pilot-kit-manifest.json` under gitignored `dist/hostinger-pilot-kit/`.

3. **Start Control Plane Scoped to Qualified Pilot Profiles**:
   ```sh
   ./bin/rawxforge serve \
     --data-dir ./var/pilot-control \
     --addr 127.0.0.1:18090 \
     --rawgo-root ../.. \
     --enabled-profiles nexosjs/v1,rawnode/v1,rawgo/v1
   ```
   Complete one-time admin bootstrap using `./var/pilot-control/bootstrap.token`, enable TOTP MFA on the admin account, and create the `First Principle Lab Pilot` organization.

---

## 2. Hostinger VPS Enrollment & Authority Verification

1. **Generate Turnkey BYOS Kit**:
   - In `/servers`, generate a **Turnkey BYOS Bootstrap Kit** for `hostinger-pilot-01` (`amd64`, RPC `9443`, HTTP `80`, HTTPS `443`, `EnableUFW = true`).
   - Confirm `bootstrap.sh` contains only `TOKEN_SHA256` and `BUILDER_PUB_HEX` (never the raw bearer token).
2. **Install on Hostinger VPS**:
   ```sh
   scp ./dist/rawxforge-agent-linux-amd64 bootstrap.sh root@<HOSTINGER_VPS_IP>:/root/
   ssh root@<HOSTINGER_VPS_IP> 'bash /root/bootstrap.sh && cat /var/lib/rawxforge/agent_cert.pem'
   ```
   - Restrict TCP `9443` in UFW / Hostinger firewall to the RawXForge control-plane egress IP; expose only `80`/`443` (and explicit L4 ports if required) publicly.
3. **Verify Readiness & Pin TLS Identity**:
   - Paste `agent_cert.pem` into **Verify Readiness** on `/servers` with `<HOSTINGER_VPS_IP>:9443`.
   - Confirm the row transitions to `online · ready` (`linux/amd64`, contract `v2`) and verify `/root/.ssh/authorized_keys` and `/etc/ssh/sshd_config` on the VPS were not modified.

---

## 3. Staging-First Deployment, Rollback & Backup Drill

1. **Connect Scoped Repository & Deploy to Staging First**:
   - Connect the `NexosJs` or `RawNode` repository using a fine-grained read-only deploy token + webhook HMAC secret.
   - Provision a dedicated unprivileged Linux workload user (`useradd -m -s /bin/sh rawxapp`), create `Staging` environment first (`staging.<pilot-domain>`) with `AllowRootFixture = false` and `RuntimeUser = "rawxapp"` (`releases/<id>` stays `0:0` read-only while `shared/*` is owned by `rawxapp`), set `APP_SECRET` in Vault (`/profiles`), and trigger a pinned-commit deploy.
   - When deploying `RawPress` (`rawpress/v1`, `wordpress-mariadb-bridge`), run MariaDB with `--skip-networking` on `/run/mysqld/mysqld.sock` and set `DB_SOCKET=/run/mysqld/mysqld.sock`, `DB_NAME=rawpress`, `DB_USER=rawpress`, and Vault secret `DB_PASS` so `Capture & Verify Backup` snapshots InnoDB via Unix-socket `mariadb-dump` (`engine = "mariadb_unix_socket"`).
   - Confirm `/operations/<op_id>` advances `checkout_source -> build_artifact -> stage_and_verify -> activate_cutover -> succeeded` and verify `/`, built assets, and `/healthz` (`euid > 0`, `release_dir_writable = false`).
2. **Mandatory Pre-Production Drills on Staging**:
   - **Unhealthy Candidate Drill**: Deploy a branch/commit returning `503` on `/healthz` (or `FAIL_HEALTH=true` on a staging test service) and verify `health_rejected` leaves the prior staging release serving `200 OK`.
   - **Rollback Drill**: Trigger **Rollback Here** on `/deployments` and verify sub-second symlink + proxy switch back to the prior release.
   - **Backup & Isolated Restore Drill**: Run **Capture & Verify Backup** on `/networking`, restore into a separate `staging-dr` environment, and verify application state before promoting to `Production` (`PromoteRelease`).

---

## 4. Incident Response, Token Revocation & Supported Offboarding

- **Suspected Token Compromise**:
  - Rotate immediately with a short grace window (`POST /api/v1/servers/<id>/rotate-token`) or click **Revoke Token** on `/servers` to wipe `tokens.json` on the Hostinger VPS agent immediately without stopping live traffic.
- **Control-Plane Maintenance / Outage**:
  - Customer workloads on the Hostinger VPS run under `rawxforge-agent` / `systemd` supervision with local `envs_state.json` + SNI certs and continue serving traffic independently while the control plane is offline. After control-plane restart, run `./bin/rawxforge reconcile --data-dir ./var/pilot-control`.
- **Supported Host Detach & Standalone Handoff**:
  1. Download the verified offboarding bundle (`GET /api/v1/export?org_id=<org_id>`).
  2. Preview and execute **Detach Host** on `/servers` (or `./bin/rawxforge server-detach`).
  3. Confirm live HTTP/HTTPS serving remains `200 OK` on the Hostinger VPS while `rawxforge-agent` rejects further RawXForge RPC calls. When transitioning off `rawxforge-agent` supervision, install `systemd/app.service` + `proxy/Caddyfile` from the exported bundle and run `systemctl disable --now rawxforge-agent`.
