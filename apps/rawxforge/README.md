# RawXForge

**RawXForge** is **FIRST PRINCIPLE LAB, LLC**'s paid server provisioning, configuration, application deployment, and operations control plane for **customer-controlled infrastructure** (customer-owned cloud accounts, VPS instances, bare-metal Linux servers, and local qualification hosts).

> **Delivery State:** Unpublished production implementation (`Version 1.0`). Live cloud mutations, public DNS/ACME Let's Encrypt production issuance, live payment gateway charges, and Git remote pushes are disabled by default behind explicit local/sandbox safety gates.

---

## 1. Product Boundary

| System | Role & Ownership |
| :--- | :--- |
| **RawGo (`primitives/*`, `mvc/`)** | Free, open-source, 100% zero-third-party-dependency Go ecosystem and MVC framework. Preserved intact with zero product coupling. |
| **RawXForge (`apps/rawxforge/`)** | Paid management control plane (`cmd/rawxforge`) + autonomous customer-host agent (`cmd/rawxforge-agent`) built atop RawGo's public APIs and scoped Vuexy v3.1.0 UI assets. |
| **Customer Infrastructure** | Owned and paid for directly by the customer (e.g., DigitalOcean droplets or Bring-Your-Own-Server Ubuntu/Debian hosts). |
| **RawXCloud / RawXAi** | Separate company-operated products. RawXForge runs with zero dependency on RawXCloud or RawXAi. |

Customers retain full ownership of their source repositories, servers, TLS keys, persistent databases/uploads, and standalone runtime configuration. Stopping RawXForge or letting a RawXForge subscription expire **never** stops running customer workloads, deletes customer data, or blocks standalone offboarding export.

---

## 2. Supported First Principle Lab Framework Family (All 8)

RawXForge implements validated deployment profiles (`internal/profiles/catalog.go`), isolated artifact builders (`internal/profiles/builders.go`), health-gated atomic release cutovers, persistent data separation, and rollback protection for all eight frameworks:

1. **NexosJs** (`nexosjs/v1`) — *Initial Public Launch Target* (manifest-only enterprise build + `rawnode-unified` HTTP/TCP/UDP runtime)
2. **RawNode** (`rawnode/v1`) — *Initial Public Launch Target* (both `@rawnode/*` standalone primitives and `rawnode-mvc` composition modes, HTTP + WebSocket)
3. **RawGo** (`rawgo/v1`) — Compiled zero-dependency Go binary (HTTP, HTTPS, WebSocket, TCP, UDP, `primitives/store`)
4. **RawPy** (`rawpy/v1`) — Native Python 3.12+ `asyncio` `rawpy_http` (`HTTPServer`, `Router`) + `rawpy_mvc` + SQLite + WebSocket + UDP (zero ASGI/uvicorn/FastAPI)
5. **RawPHP** (`rawphp/v1`) — Long-lived `RawPHP\HttpServer\HttpServer` + `HttpServerKernelBridge` per-request sandbox + `RawPHP\Validation\Validator`
6. **RawPress** (`rawpress/v1`) — Immutable WordPress + RawPress release (`DISALLOW_FILE_MODS=true`), non-root enforcement, persistent `uploads/` & DB, HTTP + WebSocket
7. **RawRust** (`rawrust/v1`) — Compiled zero-crate-dependency Rust binary (`rawrust-http` + `rawrust-ws` + UDP)
8. **RawCPP** (`rawcpp/v1`) — Compiled C++20 native binary (`raw::mvc` + `raw::http` + `raw::ws` + UDP)

---

## 3. Three-Boundary Dependency Policy

1. **Boundary A — RawGo Framework & Primitives (`../../primitives/*`, `../../mvc`)**: 100% zero third-party Go/JS/CSS dependencies; every primitive builds and tests in complete isolation without sibling imports.
2. **Boundary B — RawXForge Application UI (`web/vendor/vuexy/`)**: Scoped exclusively to 21 inventoried, SHA-256-verified Vuexy v3.1.0 HTML vertical-menu assets (`web/vendor/vuexy/VENDOR_INVENTORY.json` + `NOTICE.md`). First-party RawXForge Go code, HTML templates (`web/views/`), CSS (`web/forge/forge.css`), and progressive-enhancement JS (`web/forge/forge.js`) have zero external dependencies.
3. **Boundary C — Managed Customer Workloads**: Customer repositories retain freedom to declare their own application packages and lockfiles, which RawXForge records in build provenance without relaxing RawGo's own zero-dependency boundary.

---

## 4. Entry Points & Quickstart

Build both binaries offline using only the local Go toolchain and first-party modules:

```sh
cd apps/rawxforge
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go build -o bin/rawxforge ./cmd/rawxforge
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go build -o bin/rawxforge-agent ./cmd/rawxforge-agent
```

### CLI Commands (`cmd/rawxforge`)

```sh
# 1. Inspect host toolchains, isolation substrate, and all 8 framework qualifications
./bin/rawxforge doctor --rawgo-root ../..

# 2. Enforce Three-Boundary dependency, primitive isolation, and Vuexy SHA-256 checks
./bin/rawxforge verify-boundaries --rawgo-root ../.. --app-root .

# 3. Start the RawXForge Management Control Plane (generates 0600 bootstrap.token on first run)
./bin/rawxforge serve --data-dir ./var/control --addr 127.0.0.1:8090 --rawgo-root ../..

# 4. Mint a scoped Customer-Host Agent enrollment token
./bin/rawxforge mint-agent-token --server-id srv_prod_01
```

### Customer-Host Agent (`cmd/rawxforge-agent`)

```sh
./bin/rawxforge-agent serve \
  --host-id srv_prod_01 \
  --data-dir ./var/agent \
  --rpc-addr 127.0.0.1:9443 \
  --http-addr 127.0.0.1:8080 \
  --https-addr 127.0.0.1:8443 \
  --token-sha256 <token_sha256_from_mint>
```

---

## 5. Documentation Index

- [Architecture & Failure Boundaries](docs/ARCHITECTURE.md)
- [8-Framework & Host Support Matrix](docs/SUPPORT_MATRIX.md)
- [Security, Multi-Tenancy & Secret Handling](docs/SECURITY_AND_TENANCY.md)
- [Operator Runbook & Recovery Drills](docs/OPERATOR_RUNBOOK.md)
- [Commercial Plans & Zero-Lock-In Offboarding](docs/COMMERCIAL_AND_OFFBOARDING.md)
- [Vuexy Vendor Asset Inventory & License Notice](docs/VUEXY_ASSET_INVENTORY.md)
- [Verification Report & Quantitative Benchmarks](docs/VERIFICATION_REPORT.md)
