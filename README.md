# RawGo

**RawGo** is a cohesive, 100% zero-third-party-dependency, batteries-included full-stack ecosystem for Go. It provides **300 self-contained standalone primitives** (`github.com/ericsonweah/rawgo/primitives/<name>`), a zero-dependency vanilla ES module browser runtime (`@rawgo/frontend` `v1.2.0` + `@rawgo/reactive` `v2.1.0`), a lean 20-primitive Core MVC Kernel (`github.com/ericsonweah/rawgo/mvc/core`) with 6 opt-in domain packs, and an opinionated full-stack MVC framework (`github.com/ericsonweah/rawgo/mvc`) composed directly from those same primitives through their public APIs.

---

## Durable Engineering Records, Handoff Guides & Documentation

- **[Engineering Progress Record & Capability Ledger](docs/PROGRESS_RECORD.md)** — Canonical record of architecture decisions, module inventory (**769 Go modules** + **2 ESM packages**), Go-strengths `v0.2.0` upgrades (`observe`, `raft`, `stream`), BEFORE vs. AFTER & durable WAL benchmarks, verification evidence, limitations, and continuation state.
- **[Go-Strengths Engineering Handoff Guide (Archived Nov 5 Cover Sheet)](docs/GO_STRENGTHS_HANDOFF_GUIDE.md)** — Verbatim archived `README.md` cover sheet from the 5 November 2026 Go-Strengths handoff (`SHA256SUMS.txt` SHA-256 `6b8bdd3b7029dcc780e3c326d94ae40072ddab73a8982f40c551ad2ab4b7ab58`).
- **[Architecture & Module Boundaries](docs/ARCHITECTURE.md)** — Specification of standalone primitive independence, native Go contracts, distributed/durability & liveness/readiness semantics, `mvc`/`mvc/core` composition, and cross-tag AST boundary enforcement.
- **[Verification & Qualification Guide](docs/VERIFICATION.md)** — Reproducible commands separating **canonical pure-Go (`CGO_ENABLED=0`) verification** from **supplemental (`-race` CGo, `node` ESM runtime, Linux kernel)** checks.
- **[Multiprotocol Server, Cross-Language Bridge & Application Runtime Report](docs/MULTIPROTOCOL_BRIDGE_AND_RUNTIME_REPORT.md)** — `rawgo-acme` (`v0.1.0`), `rawgo-unified` (`v0.3.0`), `rawgo-bridge` (`v0.2.0`), and `examples/rawgo-runtime` v2 Enterprise Kernel.
- **[RawGo Beyond the Web — RawX Infrastructure Report](docs/RAWX_INFRASTRUCTURE_REPORT.md)** & **[Operator Runbook](docs/RAWX_OPERATOR_RUNBOOK.md)** — `rawx-ops`, `rawx-forge`, `rawx-cloud`, and `rawx-console`.
- **[MVC Authenticated Edit Workflow Report](docs/MVC_WORKFLOW_REPORT.md)** & **[RawPress Forge Capability Map](docs/FORGE_CAPABILITY_MAP.md)**.
- **[Standing Repository Guidance](AGENTS.md)** | **[Standing Project Instructions](RAWGO_ANTIGRAVITY_PROJECT_INSTRUCTIONS.txt)** | **[Engineering Outcomes & Evidence](ENGINEERING_OUTCOMES_AND_EVIDENCE.md)**

---

## Non-Negotiable Architectural Principles

1. **Zero Third-Party Dependencies**: All RawGo source, runtime, tests, generators, examples, and frontend assets use only the Go standard library/toolchain (`go1.27.4`) and native vanilla HTML, CSS, and JavaScript. No `golang.org/x/...` packages, npm packages, bundlers, CGo libraries, or external helper binaries are required in the canonical build and verification workflow.
2. **Independent, Self-Contained Primitives**: Every standalone primitive under `primitives/<name>` is an independent Go module with zero `require` and zero `replace` directives. No primitive imports or depends on another RawGo primitive, a shared RawGo runtime, or MVC infrastructure across any source, test, example, or `//go:build` tag.
3. **Native Go Interoperability**: Integration boundaries use standard Go contracts (`http.Handler`, `context.Context`, `io.Reader`, `io.Writer`, `log/slog`, `io/fs.FS`, `net.Listener`, `net.Conn`, `database/sql/driver`) and focused consumer-defined interfaces.
4. **MVC Through Composition**: `mvc` (`github.com/ericsonweah/rawgo/mvc`) and `mvc/core` compose standalone primitives through their public APIs without forking primitive implementations.
5. **Explicit Resource Lifecycle & Honest Distributed Semantics**: Importing any primitive never starts background goroutines, opens network sockets, or mutates global state. Durable vs. volatile storage, quorum replication, deduplication bounds, overload admission (`429`/`413`), and uncertain outcomes (`504` / `*raft.UncertainProposalError`) are explicit.

---

## Repository Structure (`769 Go Modules + 2 Zero-Dependency ESM Packages`)

```text
RawGo/
├── primitives/           # 300 independent zero-dependency Go modules (zero require/replace)
│   ├── observe/          # v0.2.0: O(1) circular log ring, MaxRecordBytes, bounded MaxSeries metrics, rolling P50/P95/P99 Histogram, concurrent panic-safe HealthChecker (/livez, /readyz & SetDraining)
│   ├── raft/             # v0.2.0: Pre-Vote Raft consensus, "RWFTWAL1" CRC32C WAL + atomic snapshots + single-writer LOCK, "RFT1" TCP & HTTP HMAC-SHA256 transports, concurrent majority quorum fan-out, MaxInFlightProposals, UncertainProposalError & session dedup
│   ├── stream/           # v0.2.0: Partitioned commit-log broker, "RWSMWAL1" CRC32C WAL + crash-aborted in-flight txns, O(1)/O(log N) sparse offset index, MaxPartitionBytes/Records, circular producer sequence window, channel-woken PollContext & standalone HTTPHandler
│   ├── sqlite/           # v0.3.0: 100% pure-Go (zero-CGo) SQLite 3 B-Tree + WAL engine, CTEs/window functions, ALTER TABLE, FKs, triggers/views, FTS5 & ATTACH DATABASE
│   ├── sql/              # v0.2.0: Pure-Go MySQL 8.4/MariaDB 12.3 & PostgreSQL v3 wire drivers (SCRAM-SHA-256-PLUS, binary protocol, LISTEN/NOTIFY, COPY), ORM & Migrator
│   ├── unified/          # v0.3.0: Single-port HTTP/WS/TCP/UDP + QUIC demux, hitless FD/SCM_RIGHTS handoff & PROXY v1/v2
│   ├── bridge/           # v0.2.0: Cross-language SSRF-guarded TCP/UDP/HTTP/FastCGI v1 & bidirectional "RBG1" wire bridge
│   ├── quic/             # v0.2.0: RFC 9000/9001 TLS 1.3 QUIC, RFC 9114 HTTP/3, RFC 9204 QPACK & RFC 9297 WebTransport
│   ├── mcp/              # Model Context Protocol (2025-03-26 / 2024-11-05) Stdio & Streamable HTTP+SSE server/client
│   ├── lsp/              # Language Server Protocol (LSP 3.17) Go/Blade/.rawgo.html/.env/i18n analyzer & server
│   ├── auth/             # v0.3.0: FIDO2/WebAuthn Passkeys, OAuth2+PKCE SSO, Argon2id/PBKDF2, TOTP MFA, API keys, OIDC & Gate
│   ├── access/           # v0.3.0: Scoped RBAC DAG, ABAC, ownership, ReBAC hierarchies, delegation & durable FileStore
│   ├── security/         # BREACH CSRF, CSP nonces, CORS, 32-shard rate/concurrency limits, webhooks & SSRF guard
│   ├── router/           # v0.2.0: Zero-alloc ServeMux/PathValue HTTP router, TrustedHostPolicy & zero-I/O Dispatcher[M]
│   ├── concurrency/      # Bounded task execution, task groups, pipelines, cancellation & admission budgets
│   ├── resilience/       # Context-aware retries, uncertain-outcome refusal, circuit breakers, bulkheads & rate limiters
│   ├── reconcile/        # Per-key single-flight state convergence, incarnation fencing, uncertainty ledger & drift resync
│   ├── queue/            # v0.3.0: Durable WAL background jobs, leases, tenant quotas, idempotency & online backup
│   ├── pm/               # v0.2.0: OS process supervisor, DAG startup, PID recovery, resource limits & Linux namespaces/cgroupv2
│   ├── deploy/           # v0.2.0: 9 rawx.profile/v1 ecosystems, Ed25519 artifacts, symlink cutover/rollback & OCI/Firecracker specs
│   ├── vault/            # v0.2.0: Durable AES-256-GCM / HKDF-SHA256 KMS, Shamir quorum, scoped tokens & RAM zeroization
│   ├── live/             # Heliosphere v1.2 server-driven Live Components, Sankey/Contour/Sparkline SVG & WCAG 2.2 AA UI
│   └── ...               # All 300 standalone full-stack, systems, networking, security, data & scientific primitives
├── frontend/             # @rawgo/frontend v1.2.0 (17 zero-dependency ESM subsystems) & @rawgo/reactive v2.1.0 (0 npm deps)
├── mvc/                  # Integrated 300-primitive MVC, lean 20-primitive mvc/core, 6 mvc/packs/* & CLI (mvc/cmd/rawgo)
└── examples/             # 468 standalone showcases & full-stack reference applications
    ├── observe-showcase/ # Standalone observe v0.2.0 HTTP service (/livez, /readyz, SetDraining, bounded metrics, P50/P95/P99 & redacting ring)
    ├── raft-showcase/    # Standalone 3-node durable Raft cluster over real "RFT1" TCP sockets with HMAC-SHA256, WAL crash recovery & fencing locks
    ├── stream-showcase/  # Standalone durable commit-log broker ("RWSMWAL1" WAL, crash-aborted txns, compaction, PollContext & HTTP handler)
    ├── mvc-core-showcase/# Lean 20-primitive mvc/core + 6 opt-in domain packs showcase
    ├── rawx-ops/         # Non-web standalone infrastructure CLI & durable worker (0 MVC imports)
    ├── rawx-forge/       # Multi-ecosystem deployment, TLS RawGo-RPC v1 host agent, zero-downtime cutover & rollback
    ├── rawx-cloud/       # Multi-tenant hosting, untrusted WASI/OCI sandboxes, noisy-neighbor quotas & micro-batched metering
    ├── rawx-console/     # Live WCAG 2.2 AA operator console uniting Forge, Cloud & SSE topology
    ├── rawgo-runtime/    # Multiprotocol polyglot runtime kernel uniting Go, PHP 8.4 & Python 3.12 on one TCP+UDP port
    ├── rawdesk/          # Full-stack mvc/core + packs AI issue & knowledge workspace (SQLite 3, HTTP/3, MCP, Hybrid RAG)
    ├── rawcommerce/      # Full-stack mvc/core + packs multi-currency commerce, SQLite v0.3.0 FTS5/triggers & PDF 1.7 platform
    ├── rawcloud/         # Full-stack mvc/core + all 6 packs zero-trust cloud control plane, Vault KMS, ACME & HTTP/3
    ├── opsboard/         # Full-stack MVC reference application (Incident & Project Operations)
    └── ...               # All 468 standalone primitive showcases & 160 Sovereign Flagship applications
```

---

## Quick Verification Commands

### 1. Canonical Pure-Go Verification (`CGO_ENABLED=0`, Zero External Binaries)

```sh
# Parallel dependency graph, cross-tag Go AST import/generate & pure-Go frontend zero-deps audit (769 Go modules)
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo verify-deps --root ..

# Enterprise security headers, secret redaction, pure-Go frontend manifest & SHA-256 handoff integrity audit
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo audit --root ..

# Isolated zero-sibling primitive build & test proof (no Node.js or CGo required)
RAWGO_SKIP_NODE=1 sh scripts/verify_isolation.sh observe raft stream

# Standalone ordinary-Go showcases & MVC / Core / CLI suites
cd examples/observe-showcase && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd examples/raft-showcase    && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd examples/stream-showcase  && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test ./...

# Operational WAL, cluster, broker & observability CLI inspectors
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo raft-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo stream-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo observe-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo release-prepare --root .. --self-test
```

### 2. Supplemental Verification (`-race` Requires Host CGo; Frontend JS Runtime Tests Use `node`)

```sh
# Go race-detector verification across concurrent primitives, showcases & MVC core/CLI
cd primitives/observe && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
cd primitives/raft    && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
cd primitives/stream  && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
cd mvc && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./core/... ./cmd/rawgo/...

# Zero-dependency ESM runtime verification (@rawgo/reactive v2.1.0 & @rawgo/frontend v1.2.0)
cd frontend/reactive && node tools/check-zero-deps.js && node tools/check-exports.js
cd frontend && node tools/check-zero-deps.js && node tools/check-exports.js && node tools/test-auth-passkeys.mjs && node tools/test-ai-stream.mjs && node tools/test-i18n.mjs && node tools/test-feature.mjs && node tools/test-nexos.mjs
```
