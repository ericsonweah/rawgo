# RawXForge 8-Framework & Host Support Matrix

## 1. Complete First Principle Lab Framework Compatibility Matrix

All eight frameworks are implemented via `rawxforge.profile.ext/v2` contracts in `internal/profiles/catalog.go`, isolated build staging in `internal/profiles/builders.go`, and supervised runtime execution in `internal/agent/host_agent.go`.

| Framework | Profile | Launch Tier | Composition Modes | Build & Artifact Model | Transports | Persistent State (`shared/*`) |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| **NexosJs** | `nexosjs/v1` | **Initial Launch Target** | `enterprise` | `BuildCoordinator` deterministic `.nexos/manifest.json` + compiled `.nexos/service/tcp-client.mjs` & `.nexos/device/udp-client.mjs`; manifest-only runtime | `http`, `https`, `tcp`, `udp` (`rawnode-unified` single port; WS disabled on `0.1.0-r1.2` source line) | `data`, `storage` |
| **RawNode** | `rawnode/v1` | **Initial Launch Target** | `standalone`, `mvc` | `@rawnode/*` zero-dependency primitives + `rawnode-mvc` (`Hash`, `Pipeline`), `node --check` build verification | `http`, `https`, `ws` | `data`, `storage` |
| **RawGo** | `rawgo/v1` | Supported Family | `mvc`, `standalone` | Static Go binary (`CGO_ENABLED=0 GOWORK=off GOPROXY=off go build -trimpath`) | `http`, `https`, `ws`, `tcp`, `udp` | `data`, `storage` (`primitives/store` WAL) |
| **RawPy** | `rawpy/v1` | Supported Family | `mvc`, `standalone`, `rpt1-rpu1-workers` | `python3 -m py_compile` + native `asyncio` `rawpy_http` (`HTTPServer`, `Router`) & `rawpy_mvc` (zero ASGI/FastAPI/uvicorn) | `http`, `https`, `ws`, `tcp`, `udp` | `data`, `storage` (SQLite) |
| **RawPHP** | `rawphp/v1` | Supported Family | `http-server-daemon`, `standalone-packages` | `php -l` syntax gate + long-lived `RawPHP\HttpServer\HttpServer` & `HttpServerKernelBridge` per-request sandbox | `http`, `https` | `data`, `views` |
| **RawPress** | `rawpress/v1` | Supported Family | `wordpress-mariadb-bridge`, `php-sapi-sqlite` | Immutable WordPress + RawPress release (`DISALLOW_FILE_MODS=true`), non-root enforcement, `php -l` build gate | `http`, `https`, `ws` | `uploads`, `db`, `storage` |
| **RawRust** | `rawrust/v1` | Supported Family | `mvc`, `standalone-crates` | Isolated `cargo build --offline --target-dir` native binary (`rawrust-http` + `rawrust-ws`) | `http`, `https`, `ws`, `udp` | `data` |
| **RawCPP** | `rawcpp/v1` | Supported Family | `mvc`, `standalone-primitives` | Out-of-source C++20 compilation (`clang++ -std=c++20`) linking `raw::mvc`, `raw::http`, `raw::ws` | `http`, `https`, `ws`, `udp` | `data`, `storage` |

---

## 2. Target Production Host vs Local Qualification Fixture Matrix

| Dimension | Production Customer Target Hosts | Local Qualification Environment (Verified Here) |
| :--- | :--- | :--- |
| **Operating Systems** | Ubuntu 24.04 LTS, Ubuntu 22.04 LTS, Debian 12 | macOS (`darwin/amd64`, `darwin/arm64`) |
| **Architectures** | `linux/amd64`, `linux/arm64` | `darwin/amd64` native + `linux/amd64` cross-compilation (`RawGo`) |
| **Host Hardening** | Cloud-init / BYOS bootstrap (`ufw`, SSH key-only, dedicated `rawxforge` system user, `systemd` service) | Isolated `0700` temp/var directories; **zero** host OS/firewall/user/daemon mutations |
| **Process Supervision** | `rawxforge-agent` (`primitives/pm` PGID process groups + `systemd` host unit) | `rawxforge-agent` (`primitives/pm` PGID process groups + `envs_state.json` recovery) |
| **TLS / ACME** | RFC 8555 ACME v2 (`primitives/acme`, HTTP-01 / DNS-01) | Local RFC 8555 `acme.StartLocalTestCA` + `FileCertStore` (zero live public DNS/TLS calls) |
| **Untrusted / Hostile Code Tier** | Requires verified `IsolationLinuxOCI` (rootless OCI / cgroups v2 / seccomp) or `IsolationKVM` | **Fails closed** (`ErrUntrustedIsolationRequired`) when Linux OCI/KVM isolation is absent |

---

## 3. Operational Runtime Prerequisites

RawXForge's `doctor` command (`rawxforge doctor --rawgo-root ../..`) probes installed runtimes and reports missing prerequisites explicitly rather than masking them:

- **Go (`>=1.25`)**: Required to build RawXForge binaries and `rawgo/v1` customer services.
- **Node.js (`>=20`)**: Required for `nexosjs/v1`, `rawnode/v1`, and `rawpress/v1` Node bridge.
- **Python (`>=3.12`) + `sqlite3`**: Required for `rawpy/v1`.
- **PHP CLI (`>=8.2`, `pcntl` + `pdo_sqlite` / `pdo_mysql`)**: Required for `rawphp/v1` and `rawpress/v1`.
- **MariaDB (`mariadbd`, `mariadb-dump`) + `wp` CLI**: Optional for `rawpress/v1` when using `wordpress-mariadb-bridge` mode (`php-sapi-sqlite` mode runs without external MariaDB).
- **Rust (`cargo`, `rustc >=1.85`)**: Required for `rawrust/v1`.
- **C++20 (`clang++ >=16` or `g++ >=13`) + `cmake >=3.20`**: Required for `rawcpp/v1`.
- **Git (`>=2.39`)**: Required for pinned repository checkouts.
