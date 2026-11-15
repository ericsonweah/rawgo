# RawGo Official Production Documentation Suite (`mvc/v1.6.0`)

**Go Extended: A Cohesive, 100% Zero-Third-Party-Dependency Full-Stack, Distributed Systems, Regulated FinTech, Post-Quantum/Threshold/ZK Security & Formal Scientific Ecosystem**

Welcome to the official production manual for **RawGo** (`mvc/v1.6.0`, `@rawgo/frontend` `v1.11.0`, `@rawgo/reactive` `v2.2.0`). RawGo pairs the explicit concurrency, single-binary compilation, and native `net/http` / `context.Context` composability of the Go `1.27.4` standard library with full-stack ergonomics, pure-Go vectorized SQLite `v0.13.0` + watermark `CDC` `v0.2.0`, dynamic joint-consensus Raft, zero-trust FAPI 2.0 / RFC 7643 `SCIM 2.0` / OpenID `SSF`/`RISC` / RFC 9635 `GNAP` / NIST FIPS 203 post-quantum hybrid identity, RFC 9591 `FROST` threshold custody, maliciously-secure `SPDZ` MPC, Ring-LWE `BFV` FHE, Halo `IPA` & `GKR` zero-knowledge proofs, regulated Basel III Pillar-1 (`SBM + DRC + RRAO`) clearing, deterministic Wasm/WASI sandboxing, MCP `2025-06-18` + `IVF-PQ`/`RaBitQ` vector retrieval, `Peritext`/`MoveTree` CRDTs, and constructive/directed/quantitative formal verification—all built from first principles with **zero external runtime, build, test, CGo, or npm dependencies**.

> [!IMPORTANT]
> Every RawGo standalone primitive (`github.com/ericsonweah/rawgo/primitives/<name>`) is an isolated Go module with zero `require` and zero `replace` directives. Consuming applications can adopt a single primitive in an ordinary Go service, compose the 20-primitive `mvc/core` kernel with opt-in domain packs, or boot the complete 300-primitive `mvc.App` runtime—using the exact same underlying implementations and public APIs.

---

## 1. Ecosystem Snapshot (`mvc/v1.6.0`)

| Ecosystem Layer | Module / Package Count | Canonical Namespace & Version | Dependency Footprint |
| :--- | ---: | :--- | :--- |
| **Standalone Go Primitives** | **300** Go modules | `github.com/ericsonweah/rawgo/primitives/<name>` (`v0.1.0` – `v1.0.0`) | `0` external deps, `0` sibling imports, `CGO_ENABLED=0` |
| **MVC Kernel, 7 Domain Packs & CLI** | **1** Go module | `github.com/ericsonweah/rawgo/mvc` (`v1.6.0`), `mvc/core`, `mvc/packs/*`, `mvc/cmd/rawgo` | Go `1.27.4` stdlib + first-party `primitives/*` only |
| **Browser Vanilla ESM Runtime** | **2** ESM packages | `@rawgo/frontend` (`v1.11.0`, `42` entrypoints, `31` `#imports`) & `@rawgo/reactive` (`v2.2.0`) | `0` npm packages, `0` `node_modules`, `0` bundlers, `0` `eval` |
| **Showcases & Sovereign Flagships** | **471** Go modules | `examples/*` (standalone ordinary-Go, `mvc/core` + packs, full `mvc.App`) | Go `1.27.4` stdlib + first-party RawGo modules only |
| **Total Repository Roots** | **772** Go modules + **2** ESM | SPDX `MIT` License | Enforced across all `//go:build` tags via `rawgo verify-deps` |

```mermaid
flowchart TD
    subgraph Consumers["471 Reference Showcases & Production Applications"]
        OrdGo["Ordinary Go Services (0 MVC imports)"]
        CoreApps["Lean Web & API Apps (mvc/core + 1..7 Domain Packs)"]
        FullMVC["Full-Stack Sovereign Flagships (mvc.App v1.6.0)"]
    end

    subgraph Composition["Composition & Tooling Layer (github.com/ericsonweah/rawgo/mvc v1.6.0)"]
        CoreKernel["mvc/core (20 Foundational Web/App Primitives)"]
        Packs["7 Opt-In Packs: ai | commerce | data | observability | ops | protocol | scicomp"]
        RootMVC["mvc.App (All 300 Primitives Integrated)"]
        CLI["mvc/cmd/rawgo (verify-deps, audit, release-prepare, deploy-bundle, 26+ --self-test inspectors)"]
    end

    subgraph Browser["Zero-Dependency Browser Runtime (frontend/)"]
        FE["@rawgo/frontend v1.11.0 (42 Entrypoints, 31 #imports, SCIM/SSF/GNAP/PQ-Hybrid, Peritext/MoveTree CRDT, SDSPA, Live)"]
        RX["@rawgo/reactive v2.2.0 (IsomorphicBladeEngine, 5-Tier State, PortableValues BigInt/Money)"]
    end

    subgraph Primitives["300 Independent Zero-Dependency Primitives (primitives/*)"]
        PData["Persistence & Vector: sqlite v0.13.0, cdc v0.2.0, vector v0.2.0, sql v0.3.0, store v0.2.0, rawmongo v0.2.0, lsm v0.2.0, tsdb v0.2.0"]
        PDist["Distributed & Sandboxes: raft v0.3.0, crdt v0.3.0, stream v0.2.0, gossip v0.2.0, actor v0.2.0, servicemesh v0.2.0, wasm v0.2.0, wasi v0.2.0"]
        PSec["Identity, Threshold/MPC/FHE/ZK & FinTech: auth v0.12.0, dkg v0.2.0, mpc v0.2.0, fhe v0.2.0, ipa v0.2.0, zkp v0.2.0, ledger v0.10.0"]
        POps["Networking, Agentic MCP & Ops: unified v0.11.0, quic v0.3.0, mcp v0.2.0, router v0.3.0, deploy v0.6.0, pm v0.2.0, observe v0.2.0"]
        PFront["Formal, Quant & SciComp: gentzen v0.7.0, absinterp v0.2.0, buchi v0.2.0, smt v0.3.0, kripke v0.5.0, dg v0.2.0, parareal v0.2.0, fem v0.3.0, sde v0.4.0, mehrotra v0.4.0"]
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
RAWGO_SKIP_NODE=1 sh scripts/verify_isolation.sh sqlite quic cdc ledger auth dkg mpc fhe ipa mcp vector crdt gentzen absinterp buchi dg parareal

# 4. Run dual-mode Flagship Treasury (FRTB Pillar-1 SBM+DRC+RRAO, camt.054/BCBS 248, SCIM 2.0 + SSF/RISC, GNAP + X25519MLKEM768, FROST/SPDZ/BFV, SQLite v0.13.0)
cd ../examples/global-fx-treasury && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run . --demo

# 5. Run dual-mode Epistemic & Quantitative Lab (7-Panel Observatory: Directed & Real-Cohesive HoTT, Büchi Lasso, Nodal DG Shock-Wave, MGRIT PinT, 3D DEC, rBergomi)
cd ../epistemic-quant-lab && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run . --demo
```

> [!TIP]
> Need to inspect on-disk WAL files, SQLite vectorized/row-value B-Tree pages, FROST/SPDZ/BFV/IPA cryptographic ceremonies, MCP `2025-06-18` & `IVF-PQ`/`RaBitQ` vector indexes, Directed HoTT / Nodal DG / MGRIT witnesses, or Raft joint-consensus logs in production? Run `go run ./cmd/rawgo <subsystem>-inspect --self-test` inside `mvc/` to execute any of RawGo's **26+ built-in operational inspectors** (`sqlite-inspect`, `raft-inspect`, `frost-mpc-inspect`, `mcp-vector-inspect`, `directed-dg-inspect`, `zkp-inspect`, `wasm-inspect`, `real-cohesive-inspect`, `cohesive-inspect`, `univalence-inspect`, `homotopy-inspect`, `proof-inspect`, `logic-inspect`, `quant-inspect`, `scicomp-inspect`, `saga-inspect`, `stream-inspect`, `lsm-inspect`, `tsdb-inspect`, `mesh-inspect`, `crdt-inspect`, `gossip-inspect`, `actor-inspect`, `discovery-inspect`, `observe-inspect`, `h3-inspect`, `mcp-inspect`).

---

## 3. Guided Reading Tracks by Engineering Persona

### Track A — Backend & Full-Stack Product Engineer
1. **[Part I: Architectural Laws & Zero-Dependency Boundary](PART_I_FOUNDATIONS_AND_BOUNDARIES.md)** — Understand inert imports, native `http.Handler` / `context.Context` contracts, and how standalone primitives compose without global state.
2. **[Part II: Composition Spectrum — Standalone, `mvc/core`, 7 Packs & `mvc`](PART_II_CORE_MVC_AND_DOMAIN_PACKS.md)** — Choose between ordinary Go, the 20-primitive `mvc/core` kernel, domain packs, and `mvc.App`; wire fluent `.Default()` routes, validation changesets, Markdown mail, notifications, and durable `queue` workers.
3. **[Part III: Isomorphic Blade, 5-Tier State & Heliosphere Live UI](PART_III_ISOMORPHIC_BLADE_LIVE_AND_VANILLA_ESM.md)** — Author shared `.blade.html` templates once for Go SSR and browser `IsomorphicBladeEngine`, preserve `int64` / `PortableMoney` precision via `BigInt`, and coordinate `rawgo-sdspa` + `rawgo-live` + `@rawgo/frontend` `v1.11.0` (`scim_ssf.js`, `peritext_movetree.js`).
4. **[Part IV (Sections 1–4): SQLite `v0.13.0`, Watermark `CDC` `v0.2.0` & Wire-Native SQL/NoSQL](PART_IV_SQLITE_PERSISTENCE_AND_DISTRIBUTED_SYSTEMS.md)** — Use pure-Go SQLite (`VectorizedBatch` `GroupBy`/`HashJoin`, SQL:2011 window `EXCLUDE`, multi-column row-value `(a,b)>(x,y)` B-Tree seeks, `STRICT` tables, Expression Indexes, `PERCENTILE_CONT`/`MEDIAN`, `RGW1` WAL streaming, `R*-Tree` $k$-NN, `CUBE`, `JSONB`, `FTS5`, `AES-256-GCM`), DBLog `cdc v0.2.0`, and `HybridOutboxManager`.

### Track B — Distributed Systems, Wasm Sandbox & SRE / Platform Architect
1. **[Part I (Sections 4–6): AST Verification & Two-Phase Release Engineering](PART_I_FOUNDATIONS_AND_BOUNDARIES.md)** — Enforce architectural invariants in CI (`verify-deps`, `verify_isolation.sh`) and orchestrate 301-module topological tagging (`release-prepare --mvc-version v1.6.0`).
2. **[Part IV (Sections 5–7): Dynamic Joint-Consensus Raft `v0.3.0`, `CRDT` `v0.3.0`, `Vector` `v0.2.0` & Wasm/WASI Sandboxes](PART_IV_SQLITE_PERSISTENCE_AND_DISTRIBUTED_SYSTEMS.md)** — Deep dive into `raft v0.3.0` (Ongaro §6 two-phase Joint-Consensus $C_{\text{old,new}} \to C_{\text{new}}$, non-voting `Learners`, §6.4 lease-free coalesced `LinearizableGetReadIndex` at `2.23 µs/op` with `0` WAL writes), `crdt v0.3.0` (`PeritextRichText` + Kleppmann cycle-free `MoveTree`), `vector v0.2.0` (`IVFPQIndex` `32x` + `RaBitQIndex` POPCNT), `cdc v0.2.0`, and deterministic `wasm v0.2.0` + `wasi v0.2.0` multi-tenant sandboxes.
3. **[Part V (Sections 4–5): Multiprotocol `unified` `v0.11.0`, `quic` `v0.3.0` & `deploy` `v0.6.0`](PART_V_ZERO_TRUST_IDENTITY_TREASURY_AND_RAWX_OPS.md)** — Operate single-port HTTP/WS/TCP/UDP/H3 servers, QUIC RFC 9000 §9 Connection Migration + `0-RTT` `AntiReplayStrikeRegister` + RFC 9221/9297 WebTransport datagrams, tail-tolerant `HedgedExecutor`/`HedgedRoundTripper` + `AdaptiveCircuitBreaker`, `TenantFairQueueScheduler`, `SCM_RIGHTS` hitless handoff, and Ed25519 fencing-token quorum rollouts.

### Track C — Security Architect, Cryptographer & Regulated FinTech Lead
1. **[Part V (Sections 1–2): Zero-Trust `SCIM 2.0`, `SSF`/`RISC`, `GNAP`, PQ-Hybrid & Threshold/MPC/FHE/ZK (`auth` `v0.12.0` + `dkg`/`mpc`/`fhe`/`ipa`/`zkp` `v0.2.0`)](PART_V_ZERO_TRUST_IDENTITY_TREASURY_AND_RAWX_OPS.md)** — Deploy RFC 7643/7644 `SCIMServer` + OpenID `SSFStreamServer` (`RISC`/`CAEP`), RFC 9635 `GNAPServer`, NIST FIPS 203 `X25519MLKEM768`, RFC 9591 2-round `(t, n)` `FROST` Schnorr (`dkg v0.2.0`), maliciously-secure `SPDZ` & `ECDH-PSI` (`mpc v0.2.0`), Ring-LWE `BFV` NTT/SIMD/Relin/Rotations (`fhe v0.2.0`), Halo `FoldIPA`/`VerifyAccumulatedIPA` (`ipa v0.2.0`), and `GKR`/Pedersen Solvency (`zkp v0.2.0`).
2. **[Part V (Section 3): Multi-Currency Treasury & Unified Basel III Pillar-1 Capital (`ledger` `v0.10.0`)](PART_V_ZERO_TRUST_IDENTITY_TREASURY_AND_RAWX_OPS.md)** — Execute exact `int64` double-entry accounting, Unified Basel III Pillar-1 (`MAR21 SBM + MAR22 DRC + MAR23 RRAO`), ISO 20022 `camt.054.001.08` + BCBS 248 Intraday Liquidity Ladders, CRE52 `SA-CCR` & MAR50 `BA-CVA`, CLS-style atomic FX PvP (`pacs.009`), stateful `pacs.004.001.09` returns, UMR SIMM IM, and SCRA `6.00%` caps.
3. **[Part VI (Sections 3–5): Regulated Quant Risk & Linear Settlement Sagas](PART_VI_PHILOSOPHICAL_QUANTITATIVE_AND_SCICOMP_FRONTIERS.md)** — Bridge continuous rough-volatility/OT/SDP/TDA/3D-DEC risk models into exact `int64` minor-unit ledger holds via `math/big.Rat` directional ceiling rounding and Girard `ILL` `StatusQuarantined` sagas.

### Track D — Formal Methods, Applied Mathematics & AI Safety Researcher
1. **[Part VI (Sections 1–2 & 7–9): Directed & Real-Cohesive HoTT, Sovereign `MCP` `2025-06-18`, Octagons/Büchi, SMT & `PDEL`](PART_VI_PHILOSOPHICAL_QUANTITATIVE_AND_SCICOMP_FRONTIERS.md)** — Explore `gentzen v0.7.0` (MLTT, CCHM Cubical, Voevodsky `Glue`/`ua`, $S^1$, Crisp-Cohesive $\Box/\Diamond$, Shulman's Real-Cohesive adjoint triple $\Pi_{\text{shape}} \dashv \flat \dashv \sharp$, and Riehl–Shulman Directed Simplicial HoTT $\mathbb{2}, \Delta^2/\Delta^3$, Segal & Directed Yoneda), `absinterp v0.2.0` (Miné Relational Octagons), `buchi v0.2.0` (LTL-to-Büchi Nested DFS lassos), `mcp v0.2.0` + `vector v0.2.0`, `smt v0.3.0`, and `kripke v0.5.0`.
2. **[Part VI (Sections 3–9): Shock-Capturing Nodal `DG`, Parallel-in-Time `MGRIT`, Rough Bergomi, 3D DEC Hodge & Moment–SOS](PART_VI_PHILOSOPHICAL_QUANTITATIVE_AND_SCICOMP_FRONTIERS.md)** — Dive into `dg v0.2.0` (Hesthaven–Warburton Nodal LGL + `HLLC`/`TVB` + Zhang–Shu positivity `SSPRK3`, `0 allocs/op`), `parareal v0.2.0` (concurrent Parareal + multi-level `FAS` `MGRIT`), `sde v0.4.0` (Lyons–Davie/Log-ODE `RDE`s & Rough Bergomi), `fem v0.3.0` (3D Tetrahedral DEC Hodge), `mehrotra v0.4.0` (Lasserre Moment–SOS), `tda v0.3.0`, `sinkhorn v0.3.0`, and `control v0.3.0`.

---

## 4. Complete Manual Volumes & Section Directory

### [Part I — Architectural Laws, Zero-Dependency Boundary & Standalone Primitive Isolation](PART_I_FOUNDATIONS_AND_BOUNDARIES.md)
- **1.1** The Two Hard Project Boundaries (`go1.27.4` stdlib + vanilla HTML/CSS/ESM; zero sibling imports across 300 primitives)
- **1.2** Standalone Primitive Isolation & Provenance-Tracked Native Incorporation
- **1.3** The Inert-Import Law & Explicit Lifecycle Ownership (`Open` vs. `Start` vs. `Shutdown`)
- **1.4** Native Go Interoperability Contracts (`http.Handler`, `context.Context`, `database/sql/driver`, `io/fs.FS`, `net.Conn`)
- **1.5** Cross-Platform AST & Manifest Verification (`rawgo verify-deps`, `rawgo audit`, `scripts/verify_isolation.sh`)
- **1.6** Two-Phase Topological Multi-Module Release Engineering (`rawgo release-prepare --mvc-version v1.6.0`)

### [Part II — Composition Spectrum: Standalone Go, `mvc/core`, 7 Domain Packs & Full-Stack `mvc`](PART_II_CORE_MVC_AND_DOMAIN_PACKS.md)
- **2.1** Choosing Your Composition Tier (Standalone Primitives vs. `mvc/core` vs. 7 Domain Packs vs. Root `mvc.App` `v1.6.0`)
- **2.2** Inside the 20-Primitive `mvc/core` Kernel & `core.Extension` Contract
- **2.3** Catalog of the 7 Opt-In Domain Packs (`ai`, `commerce`, `data`, `observability`, `ops`, `protocol`, `scicomp`)
- **2.4** Expressive Radix Routing, `.Default()` Starter Overrides, Signed URLs & Admission Middleware
- **2.5** Reusable `OperationFunc` Architecture, Typed Changesets, Safe Markdown Mail & Durable Notifications
- **2.6** Crash-Durable `queue` WAL Workers, `scheduler` Cron/Intervals & the `rawgo` Inspector CLI (`26+` `--self-test` commands)

### [Part III — Zero-Dependency Browser Runtime, Isomorphic Blade, 5-Tier State & Heliosphere Live UI](PART_III_ISOMORPHIC_BLADE_LIVE_AND_VANILLA_ESM.md)
- **3.1** Bundler-Free ESM Architecture (`@rawgo/frontend` `v1.11.0` — `42` entrypoints, `31` `#imports` across 18 subsystems; `@rawgo/reactive` `v2.2.0` & CSP-Hashed `<script type="importmap">`)
- **3.2** Unified Server/Browser `IsomorphicBladeEngine`, Server-Only Exclusions & Sanitized CommonMark `@markdown`
- **3.3** Lossless `PortableMoney` & `int64` ↔ `BigInt` Wire Serialization (`> Number.MAX_SAFE_INTEGER`)
- **3.4** The 5-Tier State Precedence Contract (Tiers A–E) & Cross-Tab Profile Isolation
- **3.5** Coherent `rawgo-sdspa` Epoch-Keyed Navigation & Stream/Tunnel Bypass (`WebSocket`, `SSE`, `WebTransport`)
- **3.6** Heliosphere `rawgo-live` Server-Authoritative Components, `ActionLedger` Replay, WCAG 2.2 AA `AuditComponentHTML` & Interactive 7-Panel Scientific SVG/Canvas Observatories

### [Part IV — Pure-Go SQLite `v0.13.0`, Watermark `CDC` `v0.2.0`, Raft `v0.3.0`, `CRDT` `v0.3.0` & Deterministic Wasm/WASI Sandboxes](PART_IV_SQLITE_PERSISTENCE_AND_DISTRIBUTED_SYSTEMS.md)
- **4.1** Pure-Go `primitives/sqlite` `v0.13.0` Storage Architecture (Row-Value `(a,b)>(x,y)` Composite B-Tree Seeks `51.5x` speedup, `STRICT` Tables, True Expression Indexes, `R*-Tree` `+aux`/$k$-NN, `FTS5`, Binary `JSONB`)
- **4.2** Vectorized Columnar Execution & Analytical Planner (`VectorizedBatch` `ExecuteVectorizedGroupBy` & `ExecuteVectorizedHashJoin`, SQL:2011 Window `EXCLUDE`, Expression Index Pushdown `104.6x` speedup, `PERCENTILE_CONT`/`MEDIAN`, `CUBE`, `sqlite_stat4`, `MERGE JOIN`, Bloom Semi/Anti-Joins)
- **4.3** Physical WAL-Frame Streaming (`RGW1`), Binary `Changeset`/`Patchset` (`RGC1`/`RGP1`), `AES-256-GCM` Encryption & `/usr/bin/sqlite3` Interoperability
- **4.4** Watermark-Consistent DBLog `CDC` (`cdc` `v0.2.0`), Wire-Native PostgreSQL v3 / MySQL 8.4 (`sql` `v0.3.0`), `rawmongo` & `HybridOutboxManager`
- **4.5** Dynamic Consensus, Rich-Text CRDTs & Quantized Vectors (`raft` `v0.3.0`, `crdt` `v0.3.0` `PeritextRichText` & `MoveTree`, `vector` `v0.2.0` `IVF-PQ` & `RaBitQ`, `stream`, `gossip`, `actor`, `tsdb`, `lsm`, `discovery`, `servicemesh`)
- **4.6** Deterministic Wasm 1.0 Bytecode Validation, Instant Snapshots & Capability-Quota `wasi_snapshot_preview1` Sandboxes (`wasm` `v0.2.0` & `wasi` `v0.2.0`)
- **4.7** Consistency Matrix, Single-Writer `LOCK` Fencing & Explicit `*UncertainProposalError` / `*UncertainDeliveryError` Semantics

### [Part V — Zero-Trust Identity (`SCIM 2.0`, `SSF/RISC`, `GNAP` & PQ-Hybrid), Threshold Custody (`FROST` × `SPDZ` × `BFV` × `IPA` / ZK), Basel III Treasury & QUIC / RawX Ops](PART_V_ZERO_TRUST_IDENTITY_TREASURY_AND_RAWX_OPS.md)
- **5.1** High-Assurance & Post-Quantum Identity (`primitives/auth` `v0.12.0` & `@rawgo/frontend` `v1.11.0`): RFC 7643/7644 `SCIM 2.0` + OpenID `SSF`/`RISC` (`scim_ssf.js`), RFC 9635 `GNAPServer`, NIST FIPS 203 `X25519MLKEM768`, OpenID4VCI 1.0, RFC 8693, CAEP 1.0, ISO 18013-5 `mso_mdoc`, `statuslist+jwt`, RFC 9470 Step-Up, OpenID4VP `DCQL`, Passkeys & FAPI 2.0
- **5.2** Threshold Custody, Multiparty Compute, Homomorphic Risk, Halo IPA & Confidential ZK Solvency (`dkg` `v0.2.0` RFC 9591 `FROST`, `mpc` `v0.2.0` `SPDZ`/`ECDH-PSI`, `fhe` `v0.2.0` Ring-LWE `BFV`, `ipa` `v0.2.0` Halo `FoldIPA`, `zkp` `v0.2.0` `GKR`/Solvency)
- **5.3** Regulated Multi-Currency Treasury & Unified Basel III Pillar-1 Capital (`primitives/ledger` `v0.10.0`): MAR21 `FRTB-SBM` + MAR22 `FRTB-DRC` + MAR23 `FRTB-RRAO`, `camt.054.001.08` & BCBS 248 Intraday Ladder, CRE52 `SA-CCR` & MAR50 `BA-CVA`, `pacs.004.001.09` Returns, CLS Atomic FX PvP & UMR SIMM IM
- **5.4** Multiprotocol `primitives/unified` `v0.11.0` & `primitives/quic` `v0.3.0`: RFC 9000 §9 Connection Migration, `0-RTT` `AntiReplayStrikeRegister`, RFC 9221/9297 WebTransport Datagrams, Tail-Tolerant Hedging, `AdaptiveCircuitBreaker`, `TenantFairQueueScheduler`, `SCM_RIGHTS` Hitless Handoff & `cgroup v2` Supervision
- **5.5** Multi-Region Fleet Operations (`primitives/deploy` `v0.6.0`): Failure-Domain Anti-Affinity Placement, Ed25519 Monotonic Epoch Fencing Leases, `QuorumRolloutCoordinator` & Signed Ops Bundles

### [Part VI — Formal Philosophy, Directed & Real-Cohesive HoTT, Nelson–Oppen SMT, Octagon/Büchi Model Checking, Shock-Capturing DG & PinT SciComp](PART_VI_PHILOSOPHICAL_QUANTITATIVE_AND_SCICOMP_FRONTIERS.md)
- **6.1** Constructive MLTT, CCHM Cubical, Univalence (`Glue`/`ua`), Circle $S^1$, Crisp/Real-Cohesive & Directed Simplicial HoTT (`gentzen` `v0.7.0`), String-Diagram E-Graphs (`egraph` `v0.2.0`) & Heyting/Galois Lattices (`lattice` `v0.2.0`)
- **6.2** Deontic/Epistemic Worlds & `PDEL` (`kripke` `v0.5.0`), AGM Revision (`belief` `v0.2.0`), Rung-3 Counterfactuals (`causal` `v0.2.0`), Nelson–Oppen `QF_UFLRA` + Arrays (`smt` `v0.3.0`), and Agentic `MCP` `2025-06-18` (`mcp` `v0.2.0`) + `IVF-PQ`/`RaBitQ` (`vector` `v0.2.0`)
- **6.3** Continuous-Time & Rough-Path Quant (`sde` `v0.4.0`), Moment–SOS/SDP (`mehrotra` `v0.4.0`), Optimal Transport / JKO $W_2$ Flows / Cellular Sheaves (`ot`, `sinkhorn`, `tda`, `infogeo`) & 2D/3D Simplicial DEC Hodge (`fem` `v0.3.0`)
- **6.4** The Exact Monetary Boundary: Directional-Ceiling `math/big.Rat` $\to$ `int64` Minor-Unit Holds & Conservation-Exact Execution Slicing
- **6.5** Girard `ILL` Quarantine Sagas (`sessiontype`, `workflow`, `mtl`), Miné Relational Octagons (`absinterp` `v0.2.0`), LTL Büchi Nested DFS Lassos (`buchi` `v0.2.0`), IC3/PDR (`pdr` `v0.2.0`) & HotStuff Safety (`bft` `v0.2.0`)
- **6.6** Differentiable SciComp, Shock-Capturing Nodal LGL `DG` (`dg` `v0.2.0`), Parallel-in-Time `Parareal`/`MGRIT` (`parareal` `v0.2.0`), NUTS, Symplectic Chaos & Viscosity HJB/Koopman Control (`tensor`, `sim`, `symplectic`, `eikonal`, `control`)
- **6.7** Frontier Wave IV (`mvc/v1.4.0`): Crisp-Cohesive Modal HoTT, DEL/BMS Product Updates, Cellular Sheaf Cohomology, JKO $W_2$ Flows, Koopman `EDMD`/LQR & Lasserre Moment–SOS Hierarchies
- **6.8** Frontier Wave V (`mvc/v1.5.0`): Shulman's Real-Cohesive Adjoint Triple ($\Pi_{\text{shape}} \dashv \flat \dashv \sharp$), Kooi–van Benthem Probabilistic DEL (`PDEL`), 3D Tetrahedral DEC Maxwell Hodge & Lyons–Davie / Lie Log-ODE Rough Differential Equations + Rough Bergomi
- **6.9** Frontier Wave VI (`mvc/v1.6.0`): Riehl–Shulman Simplicial / Directed Type Theory ($\mathbb{2}, \Delta^2/\Delta^3$, Segal & Directed Yoneda), Miné Relational Octagons, Gerth–Peled–Vardi–Wolper LTL-to-Büchi Lasso Synthesis, Hesthaven–Warburton Nodal LGL `DG` (`0 allocs/op`) & Multi-Level `FAS` `MGRIT`
- **6.10** Flagship 7-Panel Observatory (`examples/epistemic-quant-lab` Panel VII) & Honest Scope Disclosures

---

## 5. Cross-Links to Canonical Engineering Ledgers & Runbooks

| Document | Purpose |
| :--- | :--- |
| **[Engineering Progress Record & Capability Ledger](../PROGRESS_RECORD.md)** | Chronological engineering ledger, full module inventory, architectural decisions, matched benchmarks, and release provenance through `mvc/v1.6.0`. |
| **[System & MVC Upgrade Guide](../SYSTEM_AND_MVC_UPGRADE_GUIDE.md)** | Capability ownership matrix across Outcomes 1–41, quiescent `-count=3` benchmark medians, migration notes, and explicit scope boundaries. |
| **[Architecture & Module Boundaries](../ARCHITECTURE.md)** | Concise specification of layer separation, distributed consistency semantics, file-lock scope, and module resolution rules. |
| **[Verification & Qualification Guide](../VERIFICATION.md)** | Reproducible canonical pure-Go (`CGO_ENABLED=0`) vs. supplemental (`-race` CGo, `node` ESM, Linux `cgroupv2`) verification suites. |
| **[Multiprotocol Bridge & Runtime Report](../MULTIPROTOCOL_BRIDGE_AND_RUNTIME_REPORT.md)** | Polyglot FastCGI v1 / `RBG1` bridge (`primitives/bridge`), ACME TLS (`primitives/acme`), and `examples/rawgo-runtime`. |
| **[RawX Infrastructure Report](../RAWX_INFRASTRUCTURE_REPORT.md) & [Operator Runbook](../RAWX_OPERATOR_RUNBOOK.md)** | Non-web infrastructure supervision (`rawx-ops`, `rawx-forge`, `rawx-cloud`, `rawx-console`). |
