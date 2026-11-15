# RawGo Official Production Documentation Suite (`mvc/v1.7.0`)

**Go Extended: A Cohesive, 100% Zero-Third-Party-Dependency Full-Stack, Lakehouse & Distributed Systems, Regulated FinTech, Post-Quantum/ORAM/Threshold/ZK Security & Formal Scientific Ecosystem**

Welcome to the official production manual for **RawGo** (`mvc/v1.7.0`, `@rawgo/frontend` `v1.12.0`, `@rawgo/reactive` `v2.2.0`). RawGo pairs the explicit concurrency, single-binary compilation, and native `net/http` / `context.Context` composability of the Go `1.27.4` standard library with full-stack ergonomics, pure-Go vectorized SQLite `v0.14.0` (`DPccp` join optimizer + Split-Block Bloom hash-joins + temporal `ASOF JOIN`) + `Parquet` `v0.2.0` + 64-bit `Roaring` `v0.2.0` + Cauchy/LRC `Erasure` `v0.2.0` + watermark `CDC` `v0.2.0`, dynamic joint-consensus Raft, zero-trust IETF JOSE Composite PQ (`MLDSA65-Ed25519`) + RFC 9180 `HPKE` + NIST FIPS 203/204/205 (`pqc v0.2.0`) + RFC 7643 `SCIM 2.0` + OpenID `SSF`/`RISC` + RFC 9635 `GNAP` identity, recursive Path-`ORAM` `v0.2.0` + Rényi Differential Privacy (`privacy v0.2.0`), RFC 9591 `FROST` threshold custody, maliciously-secure `SPDZ` MPC, Ring-LWE `BFV` FHE, Halo `IPA` & `GKR` zero-knowledge proofs, institutional L3 `Orderbook` `v0.2.0` + `Auction` `v0.2.0` + Basel III `SRP31` `IRRBB` / `LCR` / `NSFR` & Pillar-1 `FRTB` clearing (`ledger v0.11.0`), resumable `NexosJS` `v0.2.0` islands, stratified provenance `Datalog` `v0.2.0` + lattice `E-Graph` `v0.3.0`, deterministic Wasm/WASI sandboxing, MCP `2025-06-18` + `IVF-PQ`/`RaBitQ` vector retrieval, `Peritext`/`MoveTree` CRDTs, and constructive Homotopy Pushout / Timed-Automata / 3D Fast-Multipole / Tensor-Train PDE verification—all built from first principles with **zero external runtime, build, test, CGo, or npm dependencies**.

> [!IMPORTANT]
> Every RawGo standalone primitive (`github.com/ericsonweah/rawgo/primitives/<name>`) is an isolated Go module with zero `require` and zero `replace` directives. Consuming applications can adopt a single primitive in an ordinary Go service, compose the 20-primitive `mvc/core` kernel with opt-in domain packs, or boot the complete 300-primitive `mvc.App` runtime—using the exact same underlying implementations and public APIs.

---

## 1. Ecosystem Snapshot (`mvc/v1.7.0`)

| Ecosystem Layer | Module / Package Count | Canonical Namespace & Version | Dependency Footprint |
| :--- | ---: | :--- | :--- |
| **Standalone Go Primitives** | **300** Go modules | `github.com/ericsonweah/rawgo/primitives/<name>` (`v0.1.0` – `v1.0.0`) | `0` external deps, `0` sibling imports, `CGO_ENABLED=0` |
| **MVC Kernel, 7 Domain Packs & CLI** | **1** Go module | `github.com/ericsonweah/rawgo/mvc` (`v1.7.0`), `mvc/core` (`20`), `mvc/packs/*` (`96` active), `mvc/cmd/rawgo` | Go `1.27.4` stdlib + first-party `primitives/*` only |
| **Browser Vanilla ESM Runtime** | **2** ESM packages | `@rawgo/frontend` (`v1.12.0`, `46` entrypoints, `33` `#imports`) & `@rawgo/reactive` (`v2.2.0`) | `0` npm packages, `0` `node_modules`, `0` bundlers, `0` `eval` |
| **Showcases & Sovereign Flagships** | **471** Go modules | `examples/*` (standalone ordinary-Go, `mvc/core` + packs, full `mvc.App`) | Go `1.27.4` stdlib + first-party RawGo modules only |
| **Total Repository Roots** | **772** Go modules + **2** ESM | SPDX `MIT` License | Enforced across all `//go:build` tags via `rawgo verify-deps` |

```mermaid
flowchart TD
    subgraph Consumers["471 Reference Showcases & Production Applications"]
        OrdGo["Ordinary Go Services (0 MVC imports)"]
        CoreApps["Lean Web & API Apps (mvc/core + 1..7 Domain Packs: 96 Active Primitives)"]
        FullMVC["Full-Stack Sovereign Flagships (mvc.App v1.7.0)"]
    end

    subgraph Composition["Composition & Tooling Layer (github.com/ericsonweah/rawgo/mvc v1.7.0)"]
        CoreKernel["mvc/core (20 Foundational Web/App Primitives)"]
        Packs["7 Opt-In Packs: ai (13) | commerce (21) | data (8) | observability (3) | ops (17) | protocol (4) | scicomp (17)"]
        RootMVC["mvc.App (All 300 Primitives Integrated)"]
        CLI["mvc/cmd/rawgo (verify-deps, audit, release-prepare, deploy-bundle, 30+ --self-test inspectors)"]
    end

    subgraph Browser["Zero-Dependency Browser Runtime (frontend/)"]
        FE["@rawgo/frontend v1.12.0 (46 Entrypoints, 33 #imports, PQC ML-DSA-65/Ed25519, Resumable Nexos, SCIM/SSF, CRDT, SDSPA, Live)"]
        RX["@rawgo/reactive v2.2.0 (IsomorphicBladeEngine, 5-Tier State, PortableValues BigInt/Money)"]
    end

    subgraph Primitives["300 Independent Zero-Dependency Primitives (primitives/*)"]
        PData["Lakehouse & Persistence: sqlite v0.14.0, parquet v0.2.0, roaring v0.2.0, erasure v0.2.0, cdc v0.2.0, vector v0.2.0, sql v0.3.0, lsm v0.2.0, tsdb v0.2.0"]
        PDist["Distributed, SSR & Sandboxes: raft v0.3.0, crdt v0.3.0, nexosjs v0.2.0, stream v0.2.0, gossip v0.2.0, actor v0.2.0, wasm v0.2.0, wasi v0.2.0"]
        PSec["PQC/ORAM/DP, Custody & Markets: auth v0.13.0, pqc v0.2.0, oram v0.2.0, privacy v0.2.0, dkg/mpc/fhe/ipa/zkp v0.2.0, ledger v0.11.0, orderbook v0.2.0, auction v0.2.0"]
        POps["Networking, Agentic MCP & Ops: unified v0.11.0, quic v0.3.0, mcp v0.2.0, router v0.3.0, deploy v0.6.0, pm v0.2.0, observe v0.2.0"]
        PFront["Formal, Quant & SciComp: gentzen v0.8.0, timedauto v0.2.0, egraph v0.3.0, datalog v0.2.0, fmm v0.2.0, etdrk4 v0.2.0, tucker v0.2.0, dg v0.2.0, parareal v0.2.0, fem v0.3.0, sde v0.4.0"]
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
RAWGO_SKIP_NODE=1 sh scripts/verify_isolation.sh sqlite parquet roaring erasure orderbook auction ledger pqc auth oram privacy egraph datalog nexosjs gentzen timedauto fmm etdrk4 tucker

# 4. Run dual-mode Flagship Treasury v1.7.0 (Basel III SRP31 IRRBB + LCR/NSFR, pacs.009.001.10 cover, L3 orderbook/auction, FRTB Pillar-1, Composite PQ MLDSA65-Ed25519 + HPKE, SQLite v0.14.0)
cd ../examples/global-fx-treasury && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run . --demo

# 5. Run dual-mode Epistemic & Quantitative Lab v1.7.0 (8-Panel Observatory: Homotopy Pushouts / Torus T^2, Timed Automata ExtraLUPlus, 3D Octree FMM, Merton Jump PIDE, 6D/10D Tensor-Train TT-ALS)
cd ../epistemic-quant-lab && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run . --demo
```

> [!TIP]
> Need to inspect on-disk WAL files, SQLite `DPccp`/Bloom/`ASOF JOIN` plans, FIPS 204/205 PQC + recursive Path-ORAM traces, lattice E-Graphs + Magic-Sets Datalog provenance, Homotopy Pushout / Tensor-Train PDE witnesses, L3 CLOB + Basel III `IRRBB`/`LCR`/`NSFR` ladders, or Raft joint-consensus logs in production? Run `go run ./cmd/rawgo <subsystem>-inspect --self-test` inside `mvc/` to execute any of RawGo's **30+ built-in operational inspectors** (`sqlite-inspect`, `pqc-oram-inspect`, `egraph-datalog-inspect`, `pushout-tt-inspect`, `orderbook-irrbb-inspect`, `raft-inspect`, `frost-mpc-inspect`, `mcp-vector-inspect`, `directed-dg-inspect`, `zkp-inspect`, `wasm-inspect`, `real-cohesive-inspect`, `cohesive-inspect`, `univalence-inspect`, `homotopy-inspect`, `proof-inspect`, `logic-inspect`, `quant-inspect`, `scicomp-inspect`, `saga-inspect`, `stream-inspect`, `lsm-inspect`, `tsdb-inspect`, `mesh-inspect`, `crdt-inspect`, `gossip-inspect`, `actor-inspect`, `discovery-inspect`, `observe-inspect`, `h3-inspect`, `mcp-inspect`).

---

## 3. Guided Reading Tracks by Engineering Persona

### Track A — Backend & Full-Stack Product Engineer
1. **[Part I: Architectural Laws & Zero-Dependency Boundary](PART_I_FOUNDATIONS_AND_BOUNDARIES.md)** — Understand inert imports, native `http.Handler` / `context.Context` contracts, and how standalone primitives compose without global state.
2. **[Part II: Composition Spectrum — Standalone, `mvc/core`, 7 Packs (`96` Active Primitives) & `mvc` `v1.7.0`](PART_II_CORE_MVC_AND_DOMAIN_PACKS.md)** — Choose between ordinary Go, the 20-primitive `mvc/core` kernel, domain packs, and `mvc.App`; wire fluent `.Default()` routes, validation changesets, Markdown mail, notifications, and durable `queue` workers.
3. **[Part III: Isomorphic Blade, Resumable `NexosJS` `v0.2.0`, 5-Tier State & Heliosphere Live UI](PART_III_ISOMORPHIC_BLADE_LIVE_AND_VANILLA_ESM.md)** — Author shared `.blade.html` templates once for Go SSR and browser `IsomorphicBladeEngine`, seal $O(1)$ resumable islands (`nxrs1` HMAC-SHA256) and W3C View Transitions (`resumable_transitions.js`), preserve `int64` / `PortableMoney` precision via `BigInt`, and coordinate `rawgo-sdspa` + `rawgo-live` + `@rawgo/frontend` `v1.12.0` (`pqc_hybrid.js`, `scim_ssf.js`, `peritext_movetree.js`).
4. **[Part IV (Sections 1–4): SQLite `v0.14.0`, Lakehouse `Parquet`/`Roaring`/`Erasure` `v0.2.0`, Watermark `CDC` `v0.2.0` & Wire-Native SQL/NoSQL](PART_IV_SQLITE_PERSISTENCE_AND_DISTRIBUTED_SYSTEMS.md)** — Use pure-Go SQLite (`DPccp` bitmask join optimizer, Split-Block Bloom hash-joins, temporal `ASOF JOIN` / `LEFT ASOF JOIN`, `VectorizedBatch` `GroupBy`/`HashJoin`, SQL:2011 window `EXCLUDE`, row-value `(a,b)>(x,y)` B-Tree seeks, `STRICT` tables, Expression Indexes, `PERCENTILE_CONT`, `RGW1` WAL streaming, `R*-Tree` $k$-NN, `CUBE`, `JSONB`, `FTS5`, `AES-256-GCM`), `parquet v0.2.0` (`DELTA_BINARY_PACKED`/`BYTE_STREAM_SPLIT` + Bloom projection pushdown), 64-bit `roaring v0.2.0` (`0 allocs/op` cardinality), DBLog `cdc v0.2.0`, and `HybridOutboxManager`.

### Track B — Distributed Systems, Lakehouse Storage, Wasm Sandbox & SRE / Platform Architect
1. **[Part I (Sections 4–6): AST Verification & Two-Phase Release Engineering](PART_I_FOUNDATIONS_AND_BOUNDARIES.md)** — Enforce architectural invariants in CI (`verify-deps`, `verify_isolation.sh`) and orchestrate 301-module topological tagging (`release-prepare --mvc-version v1.7.0`).
2. **[Part IV (Sections 4–7): Cauchy/LRC `Erasure` `v0.2.0`, Joint-Consensus Raft `v0.3.0`, `CRDT` `v0.3.0`, `Vector` `v0.2.0` & Wasm/WASI Sandboxes](PART_IV_SQLITE_PERSISTENCE_AND_DISTRIBUTED_SYSTEMS.md)** — Deep dive into `erasure v0.2.0` (systematic `CauchyRSCodec` at `935 MB/s` & `0 allocs/op`, Azure `LRCCodec(k, l, g)`, `ScrubAndLocateCorruptedShard` blind syndrome repair), `raft v0.3.0` (Ongaro §6 Joint-Consensus $C_{\text{old,new}} \to C_{\text{new}}$, `Learners`, §6.4 lease-free `LinearizableGetReadIndex` at `2.23 µs/op`), `crdt v0.3.0`, `vector v0.2.0`, and deterministic `wasm v0.2.0` + `wasi v0.2.0` sandboxes.
3. **[Part V (Sections 4–5): Multiprotocol `unified` `v0.11.0`, `quic` `v0.3.0` & `deploy` `v0.6.0`](PART_V_ZERO_TRUST_IDENTITY_TREASURY_AND_RAWX_OPS.md)** — Operate single-port HTTP/WS/TCP/UDP/H3 servers, QUIC RFC 9000 §9 Connection Migration + `0-RTT` `AntiReplayStrikeRegister` + RFC 9221/9297 WebTransport datagrams, tail-tolerant `HedgedExecutor`/`HedgedRoundTripper` + `AdaptiveCircuitBreaker`, `TenantFairQueueScheduler`, `SCM_RIGHTS` hitless handoff, and Ed25519 fencing-token quorum rollouts.

### Track C — Security Architect, Cryptographer & Regulated FinTech Lead
1. **[Part V (Sections 1–2): Composite PQ `MLDSA65-Ed25519`, FIPS 204/205 `PQC`, `HPKE`, Recursive Path-`ORAM`, Rényi `DP` & Threshold/MPC/FHE/ZK (`auth` `v0.13.0` + `pqc`/`oram`/`privacy`/`dkg`/`mpc`/`fhe`/`ipa`/`zkp` `v0.2.0`)](PART_V_ZERO_TRUST_IDENTITY_TREASURY_AND_RAWX_OPS.md)** — Deploy IETF JOSE Composite PQ JWT/JWKS (`MLDSA65-Ed25519`), PQ-bound RFC 9449 DPoP, RFC 9180 `crypto/hpke` envelopes, NIST FIPS 204 `ML-DSA-44/65/87` + FIPS 205 `SLH-DSA-SHA2-128s/128f` (`pqc v0.2.0`), Stefanov `RecursivePathORAM` (`oram v0.2.0`), Mironov `RDPAccountant` + exact discrete Gaussian/Laplace (`privacy v0.2.0`), `SCIM 2.0` + `SSF`/`RISC`, `GNAP`, and `FROST`/`SPDZ`/`BFV`/`IPA`/`GKR`.
2. **[Part V (Section 3): Basel III `IRRBB / LCR / NSFR`, L3 `Orderbook`, `Auction` Clearing & Pillar-1 `FRTB` (`ledger` `v0.11.0` + `orderbook`/`auction` `v0.2.0`)](PART_V_ZERO_TRUST_IDENTITY_TREASURY_AND_RAWX_OPS.md)** — Execute Basel III `SRP31` Standardized `IRRBB` (19 buckets, 6 BCBS rate shocks, 15% Tier-1 outlier test), `BCP40` `LCR` & `NSF30` `NSFR`, ISO 20022 `pacs.009.001.10` FI cover settlement, institutional L3 price-time CLOB (`1.05 µs/op` with FIFO Icebergs & STP), Budish–Cramton–Shim Frequent Batch Auctions + 35%-capped Treasury auctions + VCG IR/DSIC, and Unified Basel III Pillar-1 (`SBM + DRC + RRAO`).
3. **[Part VI (Sections 3–5): Regulated Quant Risk, Timed-Automata SLA Verification & Linear Settlement Sagas](PART_VI_PHILOSOPHICAL_QUANTITATIVE_AND_SCICOMP_FRONTIERS.md)** — Bridge continuous rough-volatility/OT/SDP/TDA/3D-DEC/TT-ALS risk models into exact `int64` minor-unit ledger holds and verify real-time CLS PvP SLAs via Alur–Dill `ClockZoneDBM` `ExtraLUPlus` (`timedauto v0.2.0`).

### Track D — Formal Methods, Applied Mathematics & AI Safety Researcher
1. **[Part VI (Sections 1–2 & 7–10): Homotopy Pushout / Torus $T^2$ / Mayer–Vietoris HoTT, Lattice `E-Graph` `v0.3.0`, Stratified Magic-Sets `Datalog` `v0.2.0`, `TimedAuto` `ExtraLUPlus` & SMT/MCP](PART_VI_PHILOSOPHICAL_QUANTITATIVE_AND_SCICOMP_FRONTIERS.md)** — Explore `gentzen v0.8.0` (Homotopy Pushouts, $\Sigma\mathbf{2} \simeq S^1$, Higher Inductive 2-Torus $T^2$ vs. $S^1 \vee S^1$ non-abelian separation, Smith Normal Form Mayer–Vietoris torsion, Riehl–Shulman Directed HoTT, and Real-Cohesive HoTT), `egraph v0.3.0` (`EClassAnalysis[D]`, `ConditionalRewriteRule[D]`, `ExtractDAGSharedSchedule`), `datalog v0.2.0` (Tarjan SCC stratification, $\mathbb{N}[X]$ `ExplainWhyProvenance`, `RewriteMagicSets` `4.3x` speedup), `timedauto v0.2.0` (`NormalizeExtraLUPlus` + `ReplayConcreteTimedTrace`), `absinterp v0.2.0`, `buchi v0.2.0`, `smt v0.3.0`, and `kripke v0.5.0`.
2. **[Part VI (Sections 3–11): 3D Adaptive Octree `FMM`, Adaptive `ETDRK4(3)` Merton Jump PIDE, 6D/10D Tensor-Train `TT-ALS`, Shock-Capturing `DG` & `MGRIT`](PART_VI_PHILOSOPHICAL_QUANTITATIVE_AND_SCICOMP_FRONTIERS.md)** — Dive into `fmm v0.2.0` (3D Laplace, Screened Yukawa & Black-Box Chebyshev FMM at $< 10^{-7}$ error and $O(N)$ scaling), `etdrk4 v0.2.0` (`IntegrateAdaptiveETDRK43`, 2D Allen–Cahn/Gray–Scott & 1D Fourier `SolveMertonJumpPIDEETDRK4`), `tucker v0.2.0` (`TTTensor`, `TTSVD`, `TTRound` & `SolveTTALS` 6D $16^6$ / 10D $16^{10}$ basket PDEs with `> 14,500x` compression and `< 10^{-11}` error), `dg v0.2.0`, `parareal v0.2.0`, `sde v0.4.0`, and `fem v0.3.0`.

---

## 4. Complete Manual Volumes & Section Directory

### [Part I — Architectural Laws, Zero-Dependency Boundary & Standalone Primitive Isolation](PART_I_FOUNDATIONS_AND_BOUNDARIES.md)
- **1.1** The Two Hard Project Boundaries (`go1.27.4` stdlib + vanilla HTML/CSS/ESM; zero sibling imports across 300 primitives)
- **1.2** Standalone Primitive Isolation & Provenance-Tracked Native Incorporation
- **1.3** The Inert-Import Law & Explicit Lifecycle Ownership (`Open` vs. `Start` vs. `Shutdown`)
- **1.4** Native Go Interoperability Contracts (`http.Handler`, `context.Context`, `database/sql/driver`, `io/fs.FS`, `net.Conn`)
- **1.5** Cross-Platform AST & Manifest Verification (`rawgo verify-deps`, `rawgo audit`, `scripts/verify_isolation.sh`)
- **1.6** Two-Phase Topological Multi-Module Release Engineering (`rawgo release-prepare --mvc-version v1.7.0`)

### [Part II — Composition Spectrum: Standalone Go, `mvc/core`, 7 Domain Packs & Full-Stack `mvc`](PART_II_CORE_MVC_AND_DOMAIN_PACKS.md)
- **2.1** Choosing Your Composition Tier (Standalone Primitives vs. `mvc/core` vs. 7 Domain Packs (`96` active primitives) vs. Root `mvc.App` `v1.7.0`)
- **2.2** Inside the 20-Primitive `mvc/core` Kernel & `core.Extension` Contract
- **2.3** Catalog of the 7 Opt-In Domain Packs (`ai` `13`, `commerce` `21`, `data` `8`, `observability` `3`, `ops` `17`, `protocol` `4`, `scicomp` `17` / `+11` unique)
- **2.4** Expressive Radix Routing, `.Default()` Starter Overrides, Signed URLs & Admission Middleware
- **2.5** Reusable `OperationFunc` Architecture, Typed Changesets, Safe Markdown Mail & Durable Notifications
- **2.6** Crash-Durable `queue` WAL Workers, `scheduler` Cron/Intervals & the `rawgo` Inspector CLI (`30+` `--self-test` commands)

### [Part III — Zero-Dependency Browser Runtime, Isomorphic Blade, Resumable `NexosJS`, 5-Tier State & Heliosphere Live UI](PART_III_ISOMORPHIC_BLADE_LIVE_AND_VANILLA_ESM.md)
- **3.1** Bundler-Free ESM Architecture (`@rawgo/frontend` `v1.12.0` — `46` entrypoints, `33` `#imports` including `pqc_hybrid.js` & `resumable_transitions.js`; `@rawgo/reactive` `v2.2.0` & CSP-Hashed `<script type="importmap">`)
- **3.2** Unified Server/Browser `IsomorphicBladeEngine`, Server-Only Exclusions & Sanitized CommonMark `@markdown`
- **3.3** Lossless `PortableMoney` & `int64` ↔ `BigInt` Wire Serialization (`> Number.MAX_SAFE_INTEGER`)
- **3.4** The 5-Tier State Precedence Contract (Tiers A–E) & Cross-Tab Profile Isolation
- **3.5** Coherent `rawgo-sdspa` Epoch-Keyed Navigation, Resumable `NexosJS` `v0.2.0` Islands (`nxrs1` HMAC-SHA256, Selective Hydration & W3C View Transitions) & Stream/Tunnel Bypass
- **3.6** Heliosphere `rawgo-live` Server-Authoritative Components, `ActionLedger` Replay, WCAG 2.2 AA `AuditComponentHTML` & Interactive 8-Panel Scientific SVG/Canvas Observatories

### [Part IV — Pure-Go SQLite `v0.14.0`, Lakehouse `Parquet`/`Roaring`/`Erasure` `v0.2.0`, Watermark `CDC` `v0.2.0`, Raft `v0.3.0` & Deterministic Wasm/WASI Sandboxes](PART_IV_SQLITE_PERSISTENCE_AND_DISTRIBUTED_SYSTEMS.md)
- **4.1** Pure-Go `primitives/sqlite` `v0.14.0` Storage Architecture (Row-Value `(a,b)>(x,y)` Composite B-Tree Seeks `51.5x` speedup, `STRICT` Tables, True Expression Indexes, `R*-Tree` `+aux`/$k$-NN, `FTS5`, Binary `JSONB`)
- **4.2** Cost-Based `DPccp` Join Optimizer, Split-Block Bloom Hash-Joins & Temporal `ASOF JOIN` (`sqlite` `v0.14.0`: `PlanJoinOrderDP`/`OptimizeJoinOrderDP`, `ExecuteVectorizedBloomHashJoin`, `ASOF JOIN` / `LEFT ASOF JOIN` `35.7x` vectorized speedup, Window `EXCLUDE`, `PERCENTILE_CONT`, `CUBE`, `sqlite_stat4`)
- **4.3** Physical WAL-Frame Streaming (`RGW1`), Binary `Changeset`/`Patchset` (`RGC1`/`RGP1`), `AES-256-GCM` Encryption & `/usr/bin/sqlite3` Interoperability
- **4.4** Lakehouse Columnar Analytics (`parquet` `v0.2.0` `DELTA_BINARY_PACKED`/`BYTE_STREAM_SPLIT`/Bloom Pushdown, 64-bit `roaring` `v0.2.0` `0 allocs/op` Cardinality), Watermark `CDC` (`cdc` `v0.2.0`), Wire-Native SQL/NoSQL & `HybridOutboxManager`
- **4.5** Erasure-Coded Durability (`erasure` `v0.2.0` `935 MB/s` `0 allocs/op` Cauchy RS & Azure `LRCCodec`), Dynamic Consensus (`raft` `v0.3.0`), Rich-Text CRDTs (`crdt` `v0.3.0`) & Quantized Vectors (`vector` `v0.2.0`)
- **4.6** Deterministic Wasm 1.0 Bytecode Validation, Instant Snapshots & Capability-Quota `wasi_snapshot_preview1` Sandboxes (`wasm` `v0.2.0` & `wasi` `v0.2.0`)
- **4.7** Consistency Matrix, Single-Writer `LOCK` Fencing & Explicit `*UncertainProposalError` / `*UncertainDeliveryError` Semantics

### [Part V — Post-Quantum Identity (`MLDSA65-Ed25519` / `HPKE` / `SCIM 2.0`), `FIPS 204/205` × `Path-ORAM` × `RDP`, Threshold/ZK Custody, L3 Markets & Basel III `IRRBB / LCR / NSFR` Treasury](PART_V_ZERO_TRUST_IDENTITY_TREASURY_AND_RAWX_OPS.md)
- **5.1** Composite Post-Quantum & Zero-Trust Identity (`primitives/auth` `v0.13.0` & `@rawgo/frontend` `v1.12.0`): IETF JOSE `MLDSA65-Ed25519` Composite PQ JWT/JWKS, PQ-Bound RFC 9449 DPoP, RFC 9180 `crypto/hpke` Token Envelopes (`pqc_hybrid.js`), `SCIM 2.0` + `SSF`/`RISC` (`scim_ssf.js`), RFC 9635 `GNAP`, FIPS 203 `X25519MLKEM768`, OpenID4VCI/VP, RFC 8693, CAEP 1.0, `mso_mdoc`, Passkeys & FAPI 2.0
- **5.2** Post-Quantum Signatures (`pqc` `v0.2.0` FIPS 204 `ML-DSA-44/65/87` & FIPS 205 `SLH-DSA`), Oblivious RAM (`oram` `v0.2.0` `RecursivePathORAM`), Rényi Differential Privacy (`privacy` `v0.2.0` `RDPAccountant` & Discrete Gaussian), and Threshold/MPC/FHE/IPA/ZK Custody (`dkg`, `mpc`, `fhe`, `ipa`, `zkp` `v0.2.0`)
- **5.3** Institutional Market Microstructure (`orderbook` `v0.2.0` L3 CLOB `1.05 µs/op`, `auction` `v0.2.0` Frequent Batch / 35%-Cap Treasury / VCG) & Regulated Multi-Currency Treasury (`ledger` `v0.11.0`: Basel III `SRP31` `IRRBB` 19-Bucket/6-Shock + 15% Tier-1 Outlier, `BCP40` `LCR` & `NSF30` `NSFR`, `pacs.009.001.10` Cover Settlement, Unified `FRTB` Pillar-1, `SA-CCR`/`BA-CVA`, CLS PvP & UMR SIMM)
- **5.4** Multiprotocol `primitives/unified` `v0.11.0` & `primitives/quic` `v0.3.0`: RFC 9000 §9 Connection Migration, `0-RTT` `AntiReplayStrikeRegister`, RFC 9221/9297 WebTransport Datagrams, Tail-Tolerant Hedging, `AdaptiveCircuitBreaker`, `TenantFairQueueScheduler`, `SCM_RIGHTS` Hitless Handoff & `cgroup v2` Supervision
- **5.5** Multi-Region Fleet Operations (`primitives/deploy` `v0.6.0`): Failure-Domain Anti-Affinity Placement, Ed25519 Monotonic Epoch Fencing Leases, `QuorumRolloutCoordinator` & Signed Ops Bundles

### [Part VI — Homotopy Pushout Cohomology, Stratified Datalog, Timed Automata `ExtraLUPlus`, 3D Octree `FMM`, Adaptive `ETDRK4` & Tensor-Train PDEs](PART_VI_PHILOSOPHICAL_QUANTITATIVE_AND_SCICOMP_FRONTIERS.md)
- **6.1** Constructive MLTT, Cubical Univalence, Cohesive/Directed HoTT & Homotopy Pushouts / Torus $T^2$ / Mayer–Vietoris (`gentzen` `v0.8.0`), Lattice `EClassAnalysis` & DAG Extraction (`egraph` `v0.3.0`), and Heyting/Galois Lattices (`lattice` `v0.2.0`)
- **6.2** Stratified Seminaive Datalog, $\mathbb{N}[X]$ Why-Provenance & Magic Sets (`datalog` `v0.2.0`), Deontic/Epistemic `PDEL` (`kripke` `v0.5.0`), AGM/Causal Reasoning (`belief`, `causal` `v0.2.0`), Nelson–Oppen `QF_AUFLRA` (`smt` `v0.3.0`), and `MCP` `2025-06-18` (`mcp`, `vector` `v0.2.0`)
- **6.3** Continuous-Time & Rough-Path Quant (`sde` `v0.4.0`), Moment–SOS/SDP (`mehrotra` `v0.4.0`), Optimal Transport / JKO $W_2$ Flows / Cellular Sheaves (`ot`, `sinkhorn`, `tda`, `infogeo`) & 2D/3D Simplicial DEC Hodge (`fem` `v0.3.0`)
- **6.4** The Exact Monetary Boundary: Directional-Ceiling `math/big.Rat` $\to$ `int64` Minor-Unit Holds & Conservation-Exact Execution Slicing
- **6.5** Girard `ILL` Quarantine Sagas (`sessiontype`, `workflow`, `mtl`), Alur–Dill Timed Automata `ExtraLUPlus` & Concrete Trace Replay (`timedauto` `v0.2.0`), Miné Relational Octagons (`absinterp` `v0.2.0`), LTL Büchi Lassos (`buchi` `v0.2.0`), IC3/PDR (`pdr` `v0.2.0`) & HotStuff Safety (`bft` `v0.2.0`)
- **6.6** 3D Adaptive Octree & Chebyshev `FMM` (`fmm` `v0.2.0`), Adaptive `ETDRK4(3)` & Merton Jump PIDE (`etdrk4` `v0.2.0`), Oseledets Tensor-Train `TT-ALS` 6D/10D PDEs (`tucker` `v0.2.0`), Shock-Capturing Nodal `DG` (`dg` `v0.2.0`), `Parareal`/`MGRIT` (`parareal` `v0.2.0`) & Differentiable NUTS/Control (`tensor`, `sim`, `symplectic`, `eikonal`, `control`)
- **6.7** Frontier Wave IV (`mvc/v1.4.0`): Crisp-Cohesive Modal HoTT, DEL/BMS Product Updates, Cellular Sheaf Cohomology, JKO $W_2$ Flows, Koopman `EDMD`/LQR & Lasserre Moment–SOS Hierarchies
- **6.8** Frontier Wave V (`mvc/v1.5.0`): Shulman's Real-Cohesive Adjoint Triple ($\Pi_{\text{shape}} \dashv \flat \dashv \sharp$), Kooi–van Benthem Probabilistic DEL (`PDEL`), 3D Tetrahedral DEC Maxwell Hodge & Lyons–Davie / Lie Log-ODE Rough Differential Equations + Rough Bergomi
- **6.9** Frontier Wave VI (`mvc/v1.6.0`): Riehl–Shulman Simplicial / Directed Type Theory ($\mathbb{2}, \Delta^2/\Delta^3$, Segal & Directed Yoneda), Miné Relational Octagons, Gerth–Peled–Vardi–Wolper LTL-to-Büchi Lasso Synthesis, Hesthaven–Warburton Nodal LGL `DG` (`0 allocs/op`) & Multi-Level `FAS` `MGRIT`
- **6.10** Frontier Wave VII (`mvc/v1.7.0`): Homotopy Pushouts, 2-Torus $T^2$ & Smith Normal Form Mayer–Vietoris Cohomology, Timed Automata `ExtraLUPlus` SLA Verification, 3D Adaptive Octree & Chebyshev `FMM`, Adaptive `ETDRK4(3)` Merton Jump PIDE & 6D/10D Tensor-Train `TT-ALS` PDEs
- **6.11** Flagship 8-Panel Observatory (`examples/epistemic-quant-lab` Panel VIII + `POST /api/lab/frontier-v170`) & Honest Scope Disclosures

---

## 5. Cross-Links to Canonical Engineering Ledgers & Runbooks

| Document | Purpose |
| :--- | :--- |
| **[Engineering Progress Record & Capability Ledger](../PROGRESS_RECORD.md)** | Chronological engineering ledger, full module inventory, architectural decisions, matched benchmarks, and release provenance through `mvc/v1.7.0` & `@rawgo/frontend@1.12.0`. |
| **[System & MVC Upgrade Guide](../SYSTEM_AND_MVC_UPGRADE_GUIDE.md)** | Capability ownership matrix across Outcomes 1–45, quiescent `-count=3` benchmark medians, migration notes, and explicit scope boundaries. |
| **[Architecture & Module Boundaries](../ARCHITECTURE.md)** | Concise specification of layer separation, distributed consistency semantics, file-lock scope, and module resolution rules. |
| **[Verification & Qualification Guide](../VERIFICATION.md)** | Reproducible canonical pure-Go (`CGO_ENABLED=0`) vs. supplemental (`-race` CGo, `node` ESM, Linux `cgroupv2`) verification suites. |
| **[Multiprotocol Bridge & Runtime Report](../MULTIPROTOCOL_BRIDGE_AND_RUNTIME_REPORT.md)** | Polyglot FastCGI v1 / `RBG1` bridge (`primitives/bridge`), ACME TLS (`primitives/acme`), and `examples/rawgo-runtime`. |
| **[RawX Infrastructure Report](../RAWX_INFRASTRUCTURE_REPORT.md) & [Operator Runbook](../RAWX_OPERATOR_RUNBOOK.md)** | Non-web infrastructure supervision (`rawx-ops`, `rawx-forge`, `rawx-cloud`, `rawx-console`). |
