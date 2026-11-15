# RawGo Official Production Documentation Suite (`mvc/v1.4.0`)

**Go Extended: A Cohesive, 100% Zero-Third-Party-Dependency Full-Stack, Distributed Systems, Regulated FinTech & Formal Scientific Ecosystem**

Welcome to the official production manual for **RawGo** (`mvc/v1.4.0`, `@rawgo/frontend` `v1.9.0`, `@rawgo/reactive` `v2.2.0`). RawGo pairs the explicit concurrency, single-binary compilation, and native `net/http` / `context.Context` composability of the Go `1.27.4` standard library with full-stack ergonomics, wire-native persistence, crash-durable consensus, zero-trust FAPI 2.0 / ISO 18013-5 identity, regulated multi-currency clearing, and constructive/quantitative formal verification—all built from first principles with **zero external runtime, build, test, CGo, or npm dependencies**.

> [!IMPORTANT]
> Every RawGo standalone primitive (`github.com/ericsonweah/rawgo/primitives/<name>`) is an isolated Go module with zero `require` and zero `replace` directives. Consuming applications can adopt a single primitive in an ordinary Go service, compose the 20-primitive `mvc/core` kernel with opt-in domain packs, or boot the complete 300-primitive `mvc.App` runtime—using the exact same underlying implementations and public APIs.

---

## 1. Ecosystem Snapshot (`mvc/v1.4.0`)

| Ecosystem Layer | Module / Package Count | Canonical Namespace & Version | Dependency Footprint |
| :--- | ---: | :--- | :--- |
| **Standalone Go Primitives** | **300** Go modules | `github.com/ericsonweah/rawgo/primitives/<name>` (`v0.1.0` – `v1.0.0`) | `0` external deps, `0` sibling imports, `CGO_ENABLED=0` |
| **MVC Kernel, 7 Domain Packs & CLI** | **1** Go module | `github.com/ericsonweah/rawgo/mvc` (`v1.4.0`), `mvc/core`, `mvc/packs/*`, `mvc/cmd/rawgo` | Go `1.27.4` stdlib + first-party `primitives/*` only |
| **Browser Vanilla ESM Runtime** | **2** ESM packages | `@rawgo/frontend` (`v1.9.0`) & `@rawgo/reactive` (`v2.2.0`) | `0` npm packages, `0` `node_modules`, `0` bundlers, `0` `eval` |
| **Showcases & Sovereign Flagships** | **471** Go modules | `examples/*` (standalone ordinary-Go, `mvc/core` + packs, full `mvc.App`) | Go `1.27.4` stdlib + first-party RawGo modules only |
| **Total Repository Roots** | **772** Go modules + **2** ESM | SPDX `MIT` License | Enforced across all `//go:build` tags via `rawgo verify-deps` |

```mermaid
flowchart TD
    subgraph Consumers["471 Reference Showcases & Production Applications"]
        OrdGo["Ordinary Go Services (0 MVC imports)"]
        CoreApps["Lean Web & API Apps (mvc/core + 1..7 Domain Packs)"]
        FullMVC["Full-Stack Sovereign Flagships (mvc.App v1.4.0)"]
    end

    subgraph Composition["Composition & Tooling Layer (github.com/ericsonweah/rawgo/mvc v1.4.0)"]
        CoreKernel["mvc/core (20 Foundational Web/App Primitives)"]
        Packs["7 Opt-In Packs: ai | commerce | data | observability | ops | protocol | scicomp"]
        RootMVC["mvc.App (All 300 Primitives Integrated)"]
        CLI["mvc/cmd/rawgo (verify-deps, audit, release-prepare, deploy-bundle, 20+ --self-test inspectors)"]
    end

    subgraph Browser["Zero-Dependency Browser Runtime (frontend/)"]
        FE["@rawgo/frontend v1.9.0 (18 ESM Subsystems, Import Maps, WebCrypto Auth, SDSPA, Live)"]
        RX["@rawgo/reactive v2.2.0 (IsomorphicBladeEngine, 5-Tier State, PortableValues BigInt/Money)"]
    end

    subgraph Primitives["300 Independent Zero-Dependency Primitives (primitives/*)"]
        PData["Persistence: sqlite v0.11.0, sql v0.3.0, store v0.2.0, rawmongo v0.2.0, lsm v0.2.0, tsdb v0.2.0"]
        PDist["Distributed: raft v0.2.0, stream v0.2.0, gossip v0.2.0, actor v0.2.0, crdt v0.2.0, servicemesh v0.2.0"]
        PSec["Identity & FinTech: auth v0.10.0, access v0.3.0, security v0.2.0, vault v0.2.0, ledger v0.8.0"]
        POps["Networking & Ops: unified v0.10.0, quic v0.2.0, router v0.3.0, deploy v0.6.0, pm v0.2.0, observe v0.2.0"]
        PFront["Formal, Quant & SciComp: gentzen v0.5.0, egraph v0.2.0, kripke v0.4.0, fem v0.2.0, sde v0.3.0, mehrotra v0.4.0, tda v0.3.0, sinkhorn v0.3.0, control v0.3.0, tensor v0.3.0, sim v0.3.0"]
    end

    OrdGo --> PData & PDist & PSec & POps & PFront
    CoreApps --> CoreKernel & Packs & FE
    FullMVC --> RootMVC & FE
    Packs --> CoreKernel
    CoreKernel --> PData & PSec & POps
    Packs --> PData & PDist & PSec & POps & PFront
    RootMVC --> PData & PDist & PSec & POps & PFront
    FE --> RX
```

---

## 2. 60-Second Canonical Quickstart (`CGO_ENABLED=0`)

All canonical builds, dependency-boundary proofs, isolated module tests, and operational self-tests run completely offline using only the Go `1.27.4` standard toolchain:

```sh
# 1. Verify zero third-party dependencies, cross-tag Go AST purity & pure-Go ESM manifests across all 772 Go modules
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo verify-deps --root ..

# 2. Run enterprise security header, secret-redaction & SHA-256 handoff integrity audit
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo audit --root ..

# 3. Prove physical standalone primitive isolation in an empty temp directory (zero siblings, empty GOMODCACHE)
RAWGO_SKIP_NODE=1 sh scripts/verify_isolation.sh sqlite auth ledger unified deploy raft gentzen sde mehrotra fem

# 4. Run dual-mode Flagship Treasury (CLS PvP, UMR SIMM, camt.056/029, ISO 18013-5 mdoc, SQLite v0.10.0)
cd ../examples/global-fx-treasury && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run . --demo

# 5. Run dual-mode Epistemic & Quantitative Lab (Univalence/MLTT, LP Justification, MFG/Signatures, SDP/SOS, DEC Hodge)
cd ../epistemic-quant-lab && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run . --demo
```

> [!TIP]
> Need to inspect on-disk WAL files, SQLite B-Tree pages, Raft quorum logs, or formal proof witnesses in production? Run `go run ./cmd/rawgo <subsystem>-inspect --self-test` inside `mvc/` to execute any of RawGo's **20+ built-in operational inspectors** (`sqlite-inspect`, `raft-inspect`, `stream-inspect`, `lsm-inspect`, `tsdb-inspect`, `mesh-inspect`, `crdt-inspect`, `gossip-inspect`, `actor-inspect`, `discovery-inspect`, `observe-inspect`, `logic-inspect`, `quant-inspect`, `scicomp-inspect`, `saga-inspect`, `proof-inspect`, `homotopy-inspect`, `univalence-inspect`, `cohesive-inspect`, `h3-inspect`, `mcp-inspect`).

---

## 3. Guided Reading Tracks by Engineering Persona

### Track A — Backend & Full-Stack Product Engineer
1. **[Part I: Architectural Laws & Zero-Dependency Boundary](PART_I_FOUNDATIONS_AND_BOUNDARIES.md)** — Understand inert imports, native `http.Handler` / `context.Context` contracts, and how standalone primitives compose without global state.
2. **[Part II: Composition Spectrum — Standalone, `mvc/core`, 7 Packs & `mvc`](PART_II_CORE_MVC_AND_DOMAIN_PACKS.md)** — Choose between ordinary Go, the 20-primitive `mvc/core` kernel, domain packs, and `mvc.App`; wire fluent `.Default()` routes, validation changesets, Markdown mail, notifications, and durable `queue` workers.
3. **[Part III: Isomorphic Blade, 5-Tier State & Heliosphere Live UI](PART_III_ISOMORPHIC_BLADE_LIVE_AND_VANILLA_ESM.md)** — Author shared `.blade.html` templates once for Go SSR and browser `IsomorphicBladeEngine`, preserve `int64` / `PortableMoney` precision via `BigInt`, and coordinate `rawgo-sdspa` + `rawgo-live`.
4. **[Part IV (Sections 1–3): SQLite `v0.10.0` & Wire-Native SQL/NoSQL](PART_IV_SQLITE_PERSISTENCE_AND_DISTRIBUTED_SYSTEMS.md)** — Use pure-Go SQLite (`JSONB`, `FTS5`, `R-Tree`, `UPDATE ... FROM`, AES-256-GCM encryption) and `HybridOutboxManager`.

### Track B — Distributed Systems & SRE / Platform Architect
1. **[Part I (Sections 4–6): AST Verification & Two-Phase Release Engineering](PART_I_FOUNDATIONS_AND_BOUNDARIES.md)** — Enforce architectural invariants in CI (`verify-deps`, `verify_isolation.sh`) and orchestrate 301-module topological tagging (`release-prepare`).
2. **[Part IV (Sections 4–6): Consensus, Storage & Consistency Guarantees](PART_IV_SQLITE_PERSISTENCE_AND_DISTRIBUTED_SYSTEMS.md)** — Deep dive into `raft` (`RWFTWAL1` + `*UncertainProposalError`), `stream` (`IsolationReadCommitted`), `gossip` (`RGS1` UDP SWIM + `RGST1` TCP Merkle), `actor` (`RACT1` + `*UncertainDeliveryError`), `tsdb`, `lsm`, `discovery`, `servicemesh` (`/xds/v1/*` LKG), and `crdt`.
3. **[Part V (Sections 3–4): Multiprotocol `unified` `v0.9.0` & `deploy` `v0.5.0`](PART_V_ZERO_TRUST_IDENTITY_TREASURY_AND_RAWX_OPS.md)** — Operate single-port HTTP/WS/TCP/UDP/QUIC servers, lock-free drain load shedding, `SCM_RIGHTS` hitless rolling handoff, Vegas/Gradient2 adaptive concurrency, `cgroup v2` worker pools, and multi-shard `QuorumRolloutCoordinator` waves.

### Track C — Security Architect & Regulated FinTech Lead
1. **[Part V (Section 1): Zero-Trust FAPI 2.0 & Verifiable Identity (`auth` `v0.9.0`)](PART_V_ZERO_TRUST_IDENTITY_TREASURY_AND_RAWX_OPS.md)** — Deploy WebAuthn Passkeys (`prf` + hardware X.509 attestation), `DPoP`, `PAR`, `mTLS`, `CIBA`, `JWS-in-JWE` `JAR`, `RAR`, `SD-JWT` / OpenID4VCI, OpenID4VP `DCQL`, ISO/IEC 18013-5 `mso_mdoc`, IETF `statuslist+jwt`, RFC 9470 Step-Up Auth, and RFC 9421 HTTP Signatures.
2. **[Part V (Section 2): Multi-Currency Treasury & Clearing (`ledger` `v0.7.0`)](PART_V_ZERO_TRUST_IDENTITY_TREASURY_AND_RAWX_OPS.md)** — Execute exact `int64` double-entry accounting, CLS-style atomic FX PvP (`pacs.009`), multilateral netting, ISDA/CSA Variation Margin (`colr.003`/`004`), BCBS-IOSCO UMR segregated SIMM Initial Margin, stateful `camt.056`/`camt.029` recalls, NACHA ACH, SCRA `6.00%` caps, and BCBS 248 liquidity stress.
3. **[Part VI (Sections 3–5): Regulated Quant Risk & Linear Settlement Sagas](PART_VI_PHILOSOPHICAL_QUANTITATIVE_AND_SCICOMP_FRONTIERS.md)** — Bridge continuous stochastic/OT/SDP/TDA risk models into exact `int64` minor-unit ledger holds via `math/big.Rat` directional ceiling rounding and Girard `ILL` `StatusQuarantined` sagas.

### Track D — Formal Methods, Applied Mathematics & AI Safety Researcher
1. **[Part VI (Sections 1–2): Univalent Cubical Type Theory, Categorical E-Graphs & Justification Epistemology](PART_VI_PHILOSOPHICAL_QUANTITATIVE_AND_SCICOMP_FRONTIERS.md)** — Explore `gentzen v0.4.0` (MLTT, CCHM De Morgan Cubical, Voevodsky `Glue`/`ua` Univalence, $S^1$), `egraph v0.2.0` (SMC, Compact-Closed Zorro, Frobenius spiders), `kripke v0.3.0` (`KD`, `S5`, Artemov `LP` Justification Logic & Gettier countermodels), `belief v0.2.0` (AGM-8), `causal v0.2.0` (Pearl Rung-3), and `smt v0.2.0` (exact `big.Rat` Farkas CEGAR gates).
2. **[Part VI (Sections 3–6): Mean-Field Games, Rough Signatures, SDP/SOS, DEC Hodge, BFT/PDR & Differentiable SciComp](PART_VI_PHILOSOPHICAL_QUANTITATIVE_AND_SCICOMP_FRONTIERS.md)** — Dive into `sde v0.3.0` (Heston COS, Lasry–Lions MFG, Chen Rough-Path Signatures), `mehrotra v0.3.0` (Wasserstein DRO-CVaR, Primal-Dual SDP, SOS Positivstellensatz), `ot`/`sinkhorn`/`tda`/`infogeo`, `fem v0.2.0` (DEC Hodge arbitrage decomposition), `pdr`/`bft`, `tensor`/`sim`/`symplectic`, and `eikonal`/`control`.

---

## 4. Complete Manual Volumes & Section Directory

### [Part I — Architectural Laws, Zero-Dependency Boundary & Standalone Primitive Isolation](PART_I_FOUNDATIONS_AND_BOUNDARIES.md)
- **1.1** The Two Hard Project Boundaries (`go1.27.4` stdlib + vanilla HTML/CSS/ESM; zero sibling imports across 300 primitives)
- **1.2** Standalone Primitive Isolation & Provenance-Tracked Native Incorporation
- **1.3** The Inert-Import Law & Explicit Lifecycle Ownership (`Open` vs. `Start` vs. `Shutdown`)
- **1.4** Native Go Interoperability Contracts (`http.Handler`, `context.Context`, `database/sql/driver`, `io/fs.FS`, `net.Conn`)
- **1.5** Cross-Platform AST & Manifest Verification (`rawgo verify-deps`, `rawgo audit`, `scripts/verify_isolation.sh`)
- **1.6** Two-Phase Topological Multi-Module Release Engineering (`rawgo release-prepare`)

### [Part II — Composition Spectrum: Standalone Go, `mvc/core`, 7 Domain Packs & Full-Stack `mvc`](PART_II_CORE_MVC_AND_DOMAIN_PACKS.md)
- **2.1** Choosing Your Composition Tier (Standalone Primitives vs. `mvc/core` vs. 7 Domain Packs vs. Root `mvc.App`)
- **2.2** Inside the 20-Primitive `mvc/core` Kernel & `core.Extension` Contract
- **2.3** Catalog of the 7 Opt-In Domain Packs (`ai`, `commerce`, `data`, `observability`, `ops`, `protocol`, `scicomp`)
- **2.4** Expressive Radix Routing, `.Default()` Starter Overrides, Signed URLs & Admission Middleware
- **2.5** Reusable `OperationFunc` Architecture, Typed Changesets, Safe Markdown Mail & Durable Notifications
- **2.6** Crash-Durable `queue` WAL Workers, `scheduler` Cron/Intervals & the `rawgo` Inspector CLI (`18+` `--self-test` commands)

### [Part III — Zero-Dependency Browser Runtime, Isomorphic Blade, 5-Tier State & Heliosphere Live UI](PART_III_ISOMORPHIC_BLADE_LIVE_AND_VANILLA_ESM.md)
- **3.1** Bundler-Free ESM Architecture (`@rawgo/frontend` `v1.8.0`, `@rawgo/reactive` `v2.2.0` & CSP-Hashed `<script type="importmap">`)
- **3.2** Unified Server/Browser `IsomorphicBladeEngine`, Server-Only Exclusions & Sanitized CommonMark `@markdown`
- **3.3** Lossless `PortableMoney` & `int64` ↔ `BigInt` Wire Serialization (`> Number.MAX_SAFE_INTEGER`)
- **3.4** The 5-Tier State Precedence Contract (Tiers A–E) & Cross-Tab Profile Isolation
- **3.5** Coherent `rawgo-sdspa` Epoch-Keyed Navigation & Stream/Tunnel Bypass (`WebSocket`, `SSE`, `WebTransport`)
- **3.6** Heliosphere `rawgo-live` Server-Authoritative Components, `ActionLedger` Replay, WCAG 2.2 AA `AuditComponentHTML` & Interactive Scientific SVG/Canvas Observatories

### [Part IV — Pure-Go SQLite `v0.10.0`, Wire-Native SQL/NoSQL & Distributed Consensus/Storage](PART_IV_SQLITE_PERSISTENCE_AND_DISTRIBUTED_SYSTEMS.md)
- **4.1** Pure-Go `primitives/sqlite` `v0.10.0` Storage Architecture (B-Tree, WAL, `WITHOUT ROWID`, `R-Tree`, `FTS5`, Binary `JSONB`)
- **4.2** Cost-Based Query Planner (`sqlite_stat1`/`sqlite_stat4`, DP Join Reordering, Streaming `MERGE JOIN`, 64-Bit Bloom Semi/Anti-Joins, `UPDATE ... FROM`)
- **4.3** Binary Session `Changeset`/`Patchset` Replication (`RGC1`/`RGP1`), `AES-256-GCM` Page/WAL Encryption & `/usr/bin/sqlite3` Interoperability
- **4.4** Wire-Native PostgreSQL v3 (`SCRAM-SHA-256-PLUS`, Binary Protocol, `LISTEN/NOTIFY`, `COPY`), MySQL 8.4, `rawmongo` & `HybridOutboxManager`
- **4.5** Distributed Consensus, Messaging & Storage (`raft`, `stream`, `gossip`, `actor`, `tsdb`, `lsm`, `discovery`, `servicemesh`, `crdt`)
- **4.6** Consistency Matrix, Single-Writer `LOCK` Fencing & Explicit `*UncertainProposalError` / `*UncertainDeliveryError` Semantics

### [Part V — FAPI 2.0 / Verifiable Identity, Regulated Multi-Currency Treasury & Hitless Cloud Operations](PART_V_ZERO_TRUST_IDENTITY_TREASURY_AND_RAWX_OPS.md)
- **5.1** High-Assurance Identity (`primitives/auth` `v0.9.0` & `@rawgo/frontend/auth`): Passkeys + `prf` + X.509 Attestation, `DPoP`, `PAR`, `mTLS`, `CIBA`, `JWS-in-JWE` `JAR`, `RAR`, `SD-JWT`/OpenID4VCI, OpenID4VP `DCQL`, ISO 18013-5 `mso_mdoc`, `statuslist+jwt`, RFC 9470 Step-Up & RFC 9421 HTTP Signatures
- **5.2** Regulated Multi-Currency Treasury (`primitives/ledger` `v0.7.0`): Exact `int64` Double-Entry GL, CLS Atomic FX PvP (`pacs.009`), Multilateral Netting, ISDA/CSA VM (`colr.003`/`004`), BCBS-IOSCO UMR Segregated SIMM IM, Stateful `camt.056`/`camt.029` Recalls, NACHA ACH, SCRA `6.00%` & BCBS 248
- **5.3** Multiprotocol `primitives/unified` `v0.9.0`: Single-Port HTTP/WS/TCP/UDP/QUIC Demux, Lock-Free `DrainController` Load Shedding, Authenticated `SCM_RIGHTS` Hitless Handoff, Vegas/Gradient2 Adaptive Concurrency & `cgroup v2` `SubprocessExecutionPool`
- **5.4** Production Fleet Operations (`primitives/deploy` `v0.5.0`): Ed25519 Signed Ops Bundles (`systemd`/`launchd`), Zero-Downtime TLS/mTLS Rotation, `RollingCanarySupervisor` & Multi-Shard `QuorumRolloutCoordinator`

### [Part VI — Formal Philosophy, Epistemic/Univalent AI, Regulated Quant Risk, Linear Sagas & Differentiable SciComp](PART_VI_PHILOSOPHICAL_QUANTITATIVE_AND_SCICOMP_FRONTIERS.md)
- **6.1** Constructive MLTT, CCHM De Morgan Cubical Type Theory, Voevodsky Univalence (`Glue`/`ua`), Circle $S^1$ (`gentzen` `v0.5.0`), Categorical String-Diagram E-Graphs (`egraph` `v0.2.0`) & Heyting/Galois Lattices (`lattice` `v0.2.0`)
- **6.2** Modal Deontic/Epistemic Worlds, Artemov `LP` Explicit Justification Logic & Gettier Countermodels (`kripke` `v0.4.0`), AGM 8-Postulate Revision (`belief` `v0.2.0`), Pearl Rung-3 Counterfactuals (`causal` `v0.2.0`) & Exact `big.Rat` Farkas CEGAR Gates (`smt` `v0.2.0`)
- **6.3** Continuous-Time Quant, Lasry–Lions Mean-Field Games & Chen Rough-Path Signatures (`sde` `v0.3.0`), Primal-Dual SDP & SOS Positivstellensatz (`mehrotra` `v0.4.0`), Optimal Transport / Sinkhorn / TDA $H_2$ Regime Risk (`ot`, `sinkhorn`, `tda`, `infogeo`) & DEC Hodge Arbitrage Decomposition (`fem` `v0.2.0`)
- **6.4** The Exact Monetary Boundary: Directional-Ceiling `math/big.Rat` $\to$ `int64` Minor-Unit Holds & Conservation-Exact Execution Slicing
- **6.5** Girard `ILL` Multiparty Session-Typed Quarantine Sagas (`sessiontype`, `workflow`, `mtl`), Symbolic IC3/PDR (`pdr` `v0.2.0`) & Accountable HotStuff Safety (`bft` `v0.2.0`)
- **6.6** Differentiable SciComp, Pontryagin ODE Adjoints, Pure-Go NUTS, Symplectic Lyapunov Chaos, Viscosity HJB/Isaacs PDEs & $H_\infty$ Differential Games (`tensor`, `sim`, `symplectic`, `eikonal`, `control`)
- **6.7** Frontier Wave IV (`mvc/v1.4.0`): Crisp-Cohesive Modal HoTT (`gentzen` `v0.5.0`), Dynamic Epistemic Logic & BMS Product Updates (`kripke` `v0.4.0`), Cellular Sheaf Cohomology (`tda` `v0.3.0`), JKO Wasserstein-2 Flows (`sinkhorn` `v0.3.0`), Spectral Koopman EDMD/LQR (`control` `v0.3.0`) & Lasserre Moment–SOS Global Hierarchies (`mehrotra` `v0.4.0`) + Dual-Mode 5-Panel `examples/epistemic-quant-lab` Observatory

---

## 5. Cross-Links to Canonical Engineering Ledgers & Runbooks

| Document | Purpose |
| :--- | :--- |
| **[Engineering Progress Record & Capability Ledger](../PROGRESS_RECORD.md)** | Chronological engineering ledger, full module inventory, architectural decisions, matched benchmarks, and release provenance. |
| **[System & MVC Upgrade Guide](../SYSTEM_AND_MVC_UPGRADE_GUIDE.md)** | Capability ownership matrix across Outcomes 1–26+, quiescent `-count=3` benchmark medians, migration notes, and explicit scope boundaries. |
| **[Architecture & Module Boundaries](../ARCHITECTURE.md)** | Concise specification of layer separation, distributed consistency semantics, file-lock scope, and module resolution rules. |
| **[Verification & Qualification Guide](../VERIFICATION.md)** | Reproducible canonical pure-Go (`CGO_ENABLED=0`) vs. supplemental (`-race` CGo, `node` ESM, Linux `cgroupv2`) verification suites. |
| **[Multiprotocol Bridge & Runtime Report](../MULTIPROTOCOL_BRIDGE_AND_RUNTIME_REPORT.md)** | Polyglot FastCGI v1 / `RBG1` bridge (`primitives/bridge`), ACME TLS (`primitives/acme`), and `examples/rawgo-runtime`. |
| **[RawX Infrastructure Report](../RAWX_INFRASTRUCTURE_REPORT.md) & [Operator Runbook](../RAWX_OPERATOR_RUNBOOK.md)** | Non-web infrastructure supervision (`rawx-ops`, `rawx-forge`, `rawx-cloud`, `rawx-console`). |
