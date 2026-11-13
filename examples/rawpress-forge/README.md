# RawPress Forge (`examples/rawpress-forge`)

First-party multi-tenant server provisioning, real WordPress + RawPress Unified Bridge release orchestration, zero-downtime site cutover, and schema-aware rollback reference application built on `github.com/ericsonweah/rawgo/mvc` and RawGo's standalone primitives (`rawgo-queue` `v0.2.0`, `rawgo-pm` `v0.1.0`, `rawgo-access` `v0.2.0`, `rawgo-realtime` `v0.1.0`, `rawgo-observe` `v0.1.0`, `rawgo-security` `v0.2.0`).

## Execution Classification & Dual-Mode Boundary

1. **Real RawPress Runtime Mode (`RuntimeMode: "rawpress"`)**:
   - Stages immutable release directories at `<siteRoot>/releases/<releaseID>/` from the authoritative host WordPress (`7.1.4`) + RawPress (`1.0.0`, commit `9162f3611b9fd5b17bc4f26902c78dd4d20c3a4c`) source tree while keeping persistent state in `<siteRoot>/shared/`:
     - `<siteRoot>/shared/db` (`0700`) & `/tmp/rpfg-<hash>/db.sock` (`0700` parent directory, symlinked at `<siteRoot>/shared/db.sock`): Private per-site MariaDB Unix-socket database server (`mariadbd --skip-networking --skip-ssl`). Startup verifies `SELECT @@skip_networking, @@port;` (`MariaDBSkipNetworking == true && MariaDBTCPPort == 0`) so no TCP listener is ever opened for the local socket fixture.
     - `<siteRoot>/shared/wp-config.php` (`0600`), `<siteRoot>/shared/bridge.env` (`0600`), & `<siteRoot>/shared/socket.secret` (`0600`): Secrets and WordPress immutability guards (`DISALLOW_FILE_MODS=true`, `DISALLOW_FILE_EDIT=true`, `AUTOMATIC_UPDATER_DISABLED=true`, `WP_AUTO_UPDATE_CORE=false`). `SiteRuntimeState.SocketSecret` is tagged `json:"-"` so secrets are never serialized in HTTP API responses.
     - `<siteRoot>/shared/php-opcache-wrapper.sh` (`0755`): Launches PHP `8.2` workers with `opcache.enable=1`, `opcache.enable_cli=1`, and `opcache.validate_timestamps=0`.
     - `<siteRoot>/shared/uploads/`: Persistent media uploads symlinked into `<releaseDir>/wp-content/uploads`.
     - `<siteRoot>/shared/backups/`: Pre-migration SQL dumps (`mariadb-dump`) captured automatically before schema version upgrades, with non-destructive verification (`VerifyBackupRestoreInDisposableDatabase`) that restores into a separate disposable database (`rawpress_restore_verify`) and validates restored schema/data without touching the active `rawpress_site` database.
     - `<siteRoot>/shared/upstream.json` & `<siteRoot>/shared/runtime-state.json`: Read by the detached per-site TCP/HTTP/WebSocket **Site Ingress Proxy** process (`RunSiteIngressProxyLoop`), which survives independently of the Forge control plane (`ForgeApp.MVC.Shutdown`).
   - **Separation of Deployable Defaults from Test Fixture Accommodations**:
     - **Service Account vs. Root-Container Fixture Profile (`resolveSiteRuntimeExecutionProfile`)**:
       - On non-root hosts (`euid != 0`), Forge records `RuntimeProfile: "non-root-host"` and never passes `--user=root` or `WP_CLI_ALLOW_ROOT=1`.
       - When running as `euid == 0`, Forge rejects implicit root execution (`ErrRootRuntimeDisallowed`) unless the site specifies a dedicated non-root `ForgeSite.RuntimeUser` (`RuntimeProfile: "non-root-service-account"`) or explicitly opts into the disposable container fixture profile (`ForgeSite.AllowRootFixture: true` or `RAWPRESS_FORGE_ALLOW_ROOT_FIXTURE=1`, `RuntimeProfile: "root-container-fixture"`).
     - **Local Socket vs. Network Database Transport (`buildMariaDBClientArgs`)**:
       - `--skip-ssl` is strictly restricted to local Unix-socket connections (`--protocol=SOCKET`, empty host, port `0`). Requesting `allowUnixSkipSSL=true` on any TCP/network host or port fails closed with `ErrInsecureDatabaseTransport`.
     - **Production-Mode Probe & Fault-Injection Gate (`ForgeSite.AllowTestProbes` & `DeployReleasePayload.EnableTestProbes`)**:
       - By default (`ForgeSite.AllowTestProbes == false` and `DeployReleasePayload.EnableTestProbes == false`), deployments reject `enable_test_probes: true` and `inject_broken_php_syntax: true` with `ErrTestProbesDisallowed` (`400 Bad Request` on HTTP and `PermanentError` in the worker) and install only the authenticated management health endpoint (`/__rawpress/forge-health`, requiring `X-Forge-Secret` / `X-Raw-Secret` matching `RAW_SOCKET_SECRET`) alongside `/__rawpress/status`. Synthetic verification probes (`/__forge/page`, `/__forge/db-state`, `/__forge/db-action`, `/__forge/broadcast`) and syntax fault injection require both `ForgeSite.AllowTestProbes: true` and `DeployReleasePayload.EnableTestProbes: true`.
   - **Zero-Downtime Cutover, Multi-Client WebSocket Transition & Process-Group Retirement**:
     - Exercises real PHP/JS syntax validation (`php -l`), WordPress CLI installation & plugin activation (`wp core install`, `wp plugin activate rawpress`), schema migrations, warm-OPcache verification (`PreReloadObservedReleaseID`), zero-downtime `rawpress serve` bridge cutover across PHP pages, static assets, MariaDB mutations, and multi-client RFC 6455 WebSocket connections (pre-cutover `Client A` drain & reconnect + post-cutover `Client B` live broadcast delivery + verified retirement of the old release's OS process group via `/proc` on Linux and `ps` on Darwin).
   - **Independent Component Failure Recovery (`EnsureSiteServingHealth`)**:
     - Explicit callable Go method and `POST /api/forge/sites/ensure-health` HTTP endpoint that separately detects and heals a killed `rawpress serve` bridge (`ActiveBridgePID`) without restarting a healthy `site-ingress-proxy` (`IngressPID`), or a killed `site-ingress-proxy` without restarting a healthy `rawpress serve` bridge. It does not claim to be an automatic background daemon or host-level `systemd`/reboot supervisor.
   - **Schema-Aware Rollback (`POST /api/forge/sites/rollback`)**:
     - Allows code rollback when `target.SchemaVersion >= state.MinCompatibleSchemaVersion` (preserving newer backwards-compatible DB state) and refuses automatic code rollback (`409 Conflict`, `ROLLBACK_REFUSED_IRREVERSIBLE_SCHEMA`) with explicit recovery steps and backup file path when an irreversible schema migration was applied.
2. **Controlled Filesystem Mode (`RuntimeMode: ""` / `"filesystem"`)**:
   - Fast deterministic local filesystem and OS subprocess mode for unit/CI environments without local WordPress/MariaDB/PHP/Node binaries.
3. **Target Environments & Execution Boundaries (`darwin/amd64` & `linux/amd64`)**:
   - **Verified on `darwin/amd64` (macOS APFS)** and **`linux/amd64` (Linux container `rawpress-forge-linux-target:local`, Kernel `7.0.14-linuxkit`, Debian 13 `trixie`, `overlayfs` on `ext4`, PHP `8.2.30`, Node `v20.19.2`, MariaDB `11.8.6`, WP-CLI `2.12.0`)**.
   - **Explicit Boundary**: Containerized Linux execution validates real Linux process groups (`setpgid`), `/proc/<pid>/stat` zombie/group inspection, Linux signals (`SIGKILL`, `SIGTERM`), `flock`, `fsync`, Unix domain sockets, and TCP/WebSocket proxying, but does **not** exercise a full bare-metal/VM `systemd` unit manager, cgroup v2 controller hierarchy, or host reboot cycle (recorded as unexecuted boundary).

## Verification

```sh
cd examples/rawpress-forge
GOWORK=off CGO_ENABLED=1 go test -race -count=1 -v ./...
GOWORK=off GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go test -c -o /tmp/rawpress-forge-linux.test .
docker run --rm --platform linux/amd64 \
  -v /tmp/rawpress-forge-linux.test:/usr/local/bin/rawpress-forge-linux.test:ro \
  -v /Users/ericsonweah/Sites/projects/javascript/node/wordpress/www.rawpress.org:/opt/rawpress:ro \
  -e RAWPRESS_FORGE_WP_SOURCE=/opt/rawpress \
  -e RAWPRESS_FORGE_ALLOW_ROOT_FIXTURE=1 \
  rawpress-forge-linux-target:local \
  /usr/local/bin/rawpress-forge-linux.test -test.v
```
