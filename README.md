# RawGo

**RawGo** is a cohesive, 100% zero-third-party-dependency, batteries-included full-stack ecosystem for Go. It provides **300 self-contained standalone primitives** (`github.com/ericsonweah/rawgo/primitives/<name>`), a zero-dependency vanilla ES module browser runtime (`@rawgo/frontend` `v1.9.0` + `@rawgo/reactive` `v2.2.0`), a lean 20-primitive Core MVC Kernel (`github.com/ericsonweah/rawgo/mvc/core`) with 7 opt-in domain packs (`ai`, `commerce`, `data`, `observability`, `ops`, `protocol`, `scicomp`), and an opinionated full-stack MVC framework (`github.com/ericsonweah/rawgo/mvc`) composed directly from those same primitives through their public APIs.

---

## Durable Engineering Records, Handoff Guides & Documentation

- **[Official 7-Volume RawGo Production Manual (`docs/manual/INDEX.md`)](docs/manual/INDEX.md)** — Complete 7-volume engineering reference covering [Part I: Foundations & Zero-Dependency Architecture](docs/manual/PART_I_FOUNDATIONS_AND_ZERO_DEPENDENCY_ARCHITECTURE.md), [Part II: Core Web, Isomorphic Views & Live UI](docs/manual/PART_II_CORE_WEB_ISOMORPHIC_VIEWS_AND_LIVE_UI.md), [Part III: Persistence, Pure-Go SQLite & Distributed Data](docs/manual/PART_III_PERSISTENCE_PURE_GO_SQLITE_AND_DISTRIBUTED_DATA.md), [Part IV: Enterprise Auth, Cryptography & Zero-Trust](docs/manual/PART_IV_ENTERPRISE_AUTH_CRYPTOGRAPHY_AND_ZERO_TRUST.md), [Part V: Multiprotocol Networking, Consensus & Cloud Ops](docs/manual/PART_V_MULTIPROTOCOL_NETWORKING_CONSENSUS_AND_CLOUD_OPS.md), and [Part VI: Philosophical, Quantitative & SciComp Frontiers](docs/manual/PART_VI_PHILOSOPHICAL_QUANTITATIVE_AND_SCICOMP_FRONTIERS.md).
- **[Engineering Progress Record & Capability Ledger](docs/PROGRESS_RECORD.md)** — Canonical record of architecture decisions, module inventory (**769 Go modules** + **2 ESM packages**), Go-strengths `v0.2.0` Waves 1–3 (`observe`, `raft`, `stream`, `gossip`, `actor`, `tsdb`, `lsm`, `discovery`, `servicemesh`, `crdt`), pure-Go `sqlite` `v0.4.0` (`WITHOUT ROWID`, JSON TVFs, 2D/ND `R-Tree`), BEFORE vs. AFTER & durable WAL / network transport benchmarks, verification evidence, limitations, and continuation state.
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
5. **Explicit Resource Lifecycle & Honest Distributed Semantics**: Importing any primitive never starts background goroutines, opens network sockets, or mutates global state. Durable vs. volatile storage, linearizable quorum replication (`raft`) vs. LWW eventual epidemic convergence (`gossip`), deduplication bounds, overload admission (`429`/`413`), and uncertain outcomes (`504` / `*raft.UncertainProposalError` / `*actor.UncertainDeliveryError`) are explicit.

---

## Repository Structure (`769 Go Modules + 2 Zero-Dependency ESM Packages`)

```text
RawGo/
├── primitives/           # 300 independent zero-dependency Go modules (zero require/replace)
│   ├── observe/          # v0.2.0: O(1) circular log ring, MaxRecordBytes, bounded MaxSeries metrics, rolling P50/P95/P99 Histogram, concurrent panic-safe HealthChecker (/livez, /readyz & SetDraining)
│   ├── raft/             # v0.2.0: Pre-Vote Raft consensus, "RWFTWAL1" CRC32C WAL + atomic snapshots + single-writer LOCK, "RFT1" TCP & HTTP HMAC-SHA256 transports, concurrent majority quorum fan-out, MaxInFlightProposals, UncertainProposalError & session dedup
│   ├── stream/           # v0.2.0: Partitioned commit-log broker, "RWSMWAL1" CRC32C WAL + crash-aborted txns, O(1)/O(log N) sparse offset index, MaxPartitionBytes/Records, circular producer sequence window, channel-woken PollContext & standalone HTTPHandler
│   ├── gossip/           # v0.2.0: SWIM + Hayashibara Phi-accrual detector, "RGS1" UDP transport (indirect PING-REQ(k) rescue, MTU piggyback trimming, HMAC-SHA256), incremental dirty-bucket SHA-256 Merkle anti-entropy, LWW tombstones & "RGST1" TCP sync
│   ├── actor/            # v0.2.0: GC-safe ring mailboxes, pooled epoch-guarded Ask, DirectiveEscalate + recursive child stop, deterministic Shutdown, idle grain passivation, bounded dead-letter ring & "RACT1" TCP remoting (UncertainDeliveryError)
│   ├── tsdb/             # v0.2.0: 64-bit word Gorilla codec, "RWTSWAL1" CRC32C WAL + atomic "RWTSSNP1" checkpoints + LOCK fencing, smallest-first postings intersection, O(1) Prometheus exposition, quantile/stddev_over_time, MaxSeries/MaxSamplesPerQuery & HTTPHandler
│   ├── lsm/              # v0.2.0: "RGLSMWL2" CRC32C WAL + LOCK + atomic MANIFEST, v2 SSTables (O(1) footer open, Bloom filter, sharded LRU block cache), streaming k-way merge Iterator, MVCC Snapshots & HTTPHandler
│   ├── discovery/        # v0.2.0: Zero-concat Rendezvous + locality-aware SelectZoneAwareRendezvous, TTL lease fencing, FileStore LOCK & InspectPersistenceDir
│   ├── servicemesh/      # v0.2.0: 0-alloc lock-free RouteRequest, real L7 HTTP ProxyHandler (idempotent-only retries, MaxInFlight bulkhead, async shadow mirroring), /xds/v1/* control plane + LKG NACK preservation & active health prober
│   ├── crdt/             # v0.2.0: O(log N + Delta) causal delta export, incremental dirty SHA-256 MerkleDigest, tombstone-free AWSet, RGAText DeleteText, "RCRD1" TCP/HTTP wire sync & durable "RWCRDWL1" DocumentStore
│   ├── sqlite/           # v0.4.0: 100% pure-Go (zero-CGo) SQLite 3 B-Tree + WAL engine, WITHOUT ROWID clustered Index B-Trees, JSON/json_each/json_tree/->>, 2D/ND Guttman R-Tree spatial indexes, CTEs/window functions, FKs, triggers/views, FTS5 & ATTACH DATABASE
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
│   ├── gentzen/          # v0.5.0: Martin-Lof MLTT + CCHM De Morgan Cubical + Computational Univalence (Glue, ua, S^1) + Crisp-Cohesive Modal HoTT (Box/Dia, Modal Univalence & BoxPathEquiv)
│   ├── kripke/           # v0.4.0: Deontic KD / Epistemic S5 + Artemov Justification Logic LP + Dynamic Epistemic Logic (DEL: PAL, Moore's Paradox, BMS Product Update & Paige-Tarjan Bisimulation)
│   ├── fem/              # v0.2.0: 2D P1 Galerkin FEM + Simplicial Discrete Exterior Calculus (DEC d_1∘d_0=0, Hodge stars, orthogonal Hodge-Helmholtz decomposition & FX harmonic arbitrage cohomology)
│   ├── sde/              # v0.3.0: Heston COS / American LSM + 1D Lasry-Lions coupled HJB-FPK Mean-Field Games (MFG) & Lyons-Chen truncated Rough-Path Signatures (Chen identity & shuffle algebra)
│   ├── mehrotra/         # v0.4.0: Wasserstein DRO / Almgren-Chriss + Primal-Dual SDP/SOS + Lasserre Moment-SOS Dual Hierarchies & Curto-Fialkow GNS Global Minimizer Extraction
│   ├── egraph/           # v0.2.0: Equality saturation + Typed SMC, Compact-Closed (Zorro Yank/Snake) & Special Commutative Frobenius string diagrams with verified proofs
│   ├── tda/              # v0.3.0: Vietoris-Rips H_0..H_2 homology, exact Bottleneck d_B / W_p, Landscapes + Hansen-Ghrist Cellular Sheaf Cohomology (H^0/H^1, Mobius/SO(2) holonomy & oracle diffusion)
│   ├── eikonal/          # v0.2.0: Fast-sweeping Eikonal + Crandall-Lions viscosity 2D Hamilton-Jacobi-Bellman (HJB) & zero-sum Hamilton-Jacobi-Isaacs (HJI) Reach-Avoid PDEs
│   ├── control/          # v0.3.0: LQR/MPC/CBF + continuous-time H_inf GARE synthesis + Spectral Koopman Operator EDMD/EDMDc & Lifted Koopman-LQR nonlinear stabilization
│   ├── lattice/          # v0.2.0: Complete Heyting Algebras (Kripke open-set non-LEM & Glivenko), Knaster-Tarski LFP/GFP & Galois (alpha,gamma)
│   ├── ot/               # v0.2.0: Exact 1D W_p & McCann geodesics, exact Network-Simplex Kantorovich OT (0 gap) & Sliced Wasserstein (SWD)
│   ├── sinkhorn/         # v0.3.0: Chizat-Peyre KL-Unbalanced OT, Feydy Debiased Sinkhorn Divergence, log-domain W_2 barycenters & JKO Variational Wasserstein-2 Fokker-Planck/McKean-Vlasov flows
│   ├── infogeo/          # v0.2.0: Multivariate Gaussian SPD Fisher-Rao geodesics, Amari Legendre Pythagorean theorem & Natural Gradient
│   ├── pdr/              # v0.2.0: TLA+-style guarded-action IC3/PDR symbolic safety, minimal inductive cores & SAT temporal k-induction
│   ├── bft/              # v0.2.0: Quorum-Intersection prover, exhaustive HotStuff LockedQC safety model checker & Accountable fork forensics
│   └── ...               # All 300 standalone full-stack, systems, networking, security, data & scientific primitives
├── frontend/             # @rawgo/frontend v1.9.0 (zero-dependency ESM subsystems) & @rawgo/reactive v2.2.0 (0 npm deps)
├── mvc/                  # Integrated 300-primitive MVC (v1.4.0 / v0.11.0), lean 20-primitive mvc/core, 7 mvc/packs/* & CLI (mvc/cmd/rawgo)
└── examples/             # 471 standalone showcases & full-stack reference applications
    ├── epistemic-quant-lab/ # Dual-mode Part VI + Waves I–IV flagship & 5-panel /lab/observatory Zero-Dependency Visual Observatory (standalone 0-MVC + MVC over unified TCP/UDP/HTTP: Crisp-Cohesive HoTT, DEL BMS, Cellular Sheaf H^1, JKO W_2 flows, Koopman EDMD/LQR, Lasserre Moment-SOS, Univalence/S^1, Artemov LP/Gettier, DEC Hodge, MFG/Signatures & Girard ILL MPST)
    ├── global-fx-treasury/ # Dual-mode CLS Atomic PvP FX Treasury (SA-CCR & BA-CVA capital, camt.052 liquidity sweeps, UMR SIMM custodian IM, camt.056/029 recalls, FAPI 2.0 OpenID4VCI/RFC 8693/CAEP/SD-JWT/mso_mdoc/Step-Up, camt.053/054, colr.003/004, BCBS 248 & SQLite v0.11.0)
    ├── observe-showcase/ # Standalone observe v0.2.0 HTTP service (/livez, /readyz, SetDraining, bounded metrics, P50/P95/P99 & redacting ring)
    ├── raft-showcase/    # Standalone 3-node durable Raft cluster over real "RFT1" TCP sockets with HMAC-SHA256, WAL crash recovery & fencing locks
    ├── stream-showcase/  # Standalone durable commit-log broker ("RWSMWAL1" WAL, crash-aborted txns, compaction, PollContext & HTTP handler)
    ├── gossip-showcase/  # Standalone 3-node "RGS1" UDP SWIM + indirect PING-REQ rescue + "RGST1" TCP Merkle anti-entropy cluster
    ├── actor-showcase/   # Standalone 2-node "RACT1" TCP actor cluster (supervision escalation, grain passivation, pooled Ask & backpressure)
    ├── tsdb-showcase/    # Standalone durable "RWTSWAL1" Gorilla TSDB, crash/checkpoint recovery, quantile/stddev PromQL & HTTP service
    ├── lsm-showcase/     # Standalone durable "RGLSMWL2" LSM engine, MVCC snapshots, streaming k-way iterator, LOCK recovery & HTTP service
    ├── servicemesh-showcase/ # Standalone L7 SidecarProxy + /xds/v1/* control plane, idempotent retry, shadow mirror & active health prober
    ├── crdt-showcase/    # Standalone 3-node "RCRD1" TCP/HTTP CRDT cluster (AWSet, RGAText DeleteText, CompactOpLog & "RWCRDWL1" WAL recovery)
    ├── sqlite-showcase/  # Standalone pure-Go SQLite 3 v0.4.0 (WAL, WITHOUT ROWID, json_each/json_tree/->>, 2D R-Tree, FTS5, triggers & ATTACH)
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
RAWGO_SKIP_NODE=1 sh scripts/verify_isolation.sh observe raft stream gossip actor tsdb lsm discovery servicemesh crdt sqlite

# Standalone ordinary-Go showcases & MVC / Core / CLI suites
cd examples/observe-showcase     && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd examples/raft-showcase        && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd examples/stream-showcase      && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd examples/gossip-showcase      && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd examples/actor-showcase       && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd examples/tsdb-showcase        && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd examples/lsm-showcase         && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd examples/servicemesh-showcase && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd examples/crdt-showcase        && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd examples/sqlite-showcase      && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test ./...

# Operational WAL, cluster, broker, actor, gossip, TSDB, LSM, Mesh, CRDT, Discovery, SQLite & observability CLI inspectors
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo raft-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo stream-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo observe-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo gossip-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo actor-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo tsdb-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo lsm-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo mesh-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo crdt-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo discovery-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo sqlite-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo logic-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo quant-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo scicomp-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo saga-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo proof-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo homotopy-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo univalence-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo cohesive-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo release-prepare --root .. --mvc-version v1.4.0 --self-test
```

### 2. Supplemental Verification (`-race` Requires Host CGo; Frontend JS Runtime Tests Use `node`)

```sh
# Go race-detector verification across concurrent primitives, showcases & MVC core/CLI
cd primitives/observe && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
cd primitives/raft    && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
cd primitives/stream  && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
cd primitives/gossip  && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
cd primitives/actor   && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
cd primitives/tsdb    && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
cd mvc && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./core/... ./cmd/rawgo/...

# Zero-dependency ESM runtime verification (@rawgo/reactive v2.1.0 & @rawgo/frontend v1.2.0)
cd frontend/reactive && node tools/check-zero-deps.js && node tools/check-exports.js
cd frontend && node tools/check-zero-deps.js && node tools/check-exports.js && node tools/test-auth-passkeys.mjs && node tools/test-ai-stream.mjs && node tools/test-i18n.mjs && node tools/test-feature.mjs && node tools/test-nexos.mjs
```
