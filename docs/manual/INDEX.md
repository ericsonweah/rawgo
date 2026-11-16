# RawGo Official Production Documentation Suite (`mvc/v1.9.0`)

**Go Extended: A Cohesive, 100% Zero-Third-Party-Dependency Full-Stack, Sovereign Admin, Lakehouse/OLAP & Succinct Indexing, Lock-Free/STM & Fountain Systems, Regulated FinTech, Post-Quantum/Vault/Cedar/Transparency Security & Formal Scientific Ecosystem**

Welcome to the official production manual for **RawGo** (`mvc/v1.9.0`, `@rawgo/frontend` `v1.13.0`, `@rawgo/reactive` `v2.2.0`). RawGo pairs the explicit concurrency, single-binary compilation, and native `net/http` / `context.Context` composability of the Go `1.27.4` standard library with full-stack ergonomics, Sovereign `Admin` `v0.2.1` (`mvc/packs/admin` & `@rawgo/frontend/admin`), pure-Go vectorized/morsel-parallel SQLite `v0.15.0` (SQL:2016 `MERGE INTO` + `RETURNING`, `4.29x` 8-worker morsel scan/aggregates, SQL/PGQ `MATCH` graph paths, `DPccp` join optimizer, Split-Block Bloom hash-joins & temporal `ASOF JOIN`) + columnar `OLAP` `v0.2.0` (`DataCube`, `0`-alloc `HLLSketch`/`DDSketch` & `SelectionVector`) + Wavelet/Bidirectional `FM-Index` `v0.2.0` + $O(1)$ `Succinct` `v0.2.0` (`CompactRankSelect`, `SuccinctRMQ` & `LOUDSNavigator`) + `Parquet`/`Roaring`/`Erasure`/`CDC` `v0.2.0`, lock-free `Disruptor` `v0.2.0` (`72 ns/op` `0`-alloc `PublishBatch` & `DiamondPipeline`) + `TL2` `STM` `v0.2.0` + `GF(256)` Systematic Raptor `Fountain` `v0.2.0` + dynamic joint-consensus `Raft` `v0.3.0`, zero-trust WebAuthn Level 3 `PRF` envelope vault + RFC 9396 `RAR` PQ-`DPoP` (`MLDSA65-Ed25519`) + RFC 9470 Step-Up + `CAEP` + `SelectiveMerkleCredential` (`auth v0.14.0` & `@rawgo/frontend@1.13.0` `prf_stepup_rar.js` / `opfs_wal_sync.js`), enclave `Vault` `v0.2.0` (`TransitEngine` `ML-DSA-65 + Ed25519`, Shamir `RekeyCeremony` & `LeaseTreeManager`) + Cedar ABAC & symbolic ROBDD diff (`policy v0.2.0`) + `ZDD`/`CTL`/Rudell-sifted `BDD` `v0.2.0` + RFC 9162 Merkle Transparency & OpenVEX (`sbom v0.2.0`) + FIPS 203/204/205 `PQC`/`ORAM`/`RDP`/`FROST`/`SPDZ`/`BFV`/`IPA`/`GKR`, Goldberg–Tarjan $\varepsilon$-cost-scaling multilateral netting (`mincostflow v0.2.0`) + Basel III `MAR50` `SA-CVA` / `OPE25` `SMA` OpRisk / ISO 20022 `camt.053.001.10` 3-way reconciliation / `SRP31` `IRRBB` / `LCR` / `NSFR` / Pillar-1 `FRTB` (`ledger v0.12.0`) + L3 `Orderbook` & `Auction`, AVL-rope incremental `LSP` `v0.2.0`, `2WL`+`VSIDS`+`DRAT` `CDCL` `v0.2.0`, Faugère $F_4$ `Gröbner` `v0.2.0`, Karp–Miller / Siphon-Trap `Petri` `v0.2.0`, Ruge–Stüben `AMG` (`multigrid v0.2.0`), 5th-order Borges `WENO-Z` 1D Euler (`weno v0.2.0`), and synthetic Hopf fibration / James reduced product / Serre spectral sequence HoTT (`gentzen v0.9.0`)—all built from first principles with **zero external runtime, build, test, CGo, or npm dependencies**.

> [!IMPORTANT]
> Every RawGo standalone primitive (`github.com/ericsonweah/rawgo/primitives/<name>`) is an isolated Go module with zero `require` and zero `replace` directives. Consuming applications can adopt a single primitive in an ordinary Go service, compose the 20-primitive `mvc/core` kernel with opt-in domain packs, or boot the complete 301-primitive `mvc.App` runtime—using the exact same underlying implementations and public APIs.

---

## 1. Ecosystem Snapshot (`mvc/v1.9.0`)

| Ecosystem Layer | Module / Package Count | Canonical Namespace & Version | Dependency Footprint |
| :--- | ---: | :--- | :--- |
| **Standalone Go Primitives** | **301** Go modules | `github.com/ericsonweah/rawgo/primitives/<name>` (`120` past `v0.1.0`, `181` at `v0.1.0`) | `0` external deps, `0` sibling imports, `CGO_ENABLED=0` |
| **MVC Kernel, 8 Domain Packs & CLI** | **1** Go module | `github.com/ericsonweah/rawgo/mvc` (`v1.9.0`), `mvc/core` (`20`), `mvc/packs/*` (`99` / `112` / `113` active), `mvc/cmd/rawgo` | Go `1.27.4` stdlib + first-party `primitives/*` only |
| **Browser Vanilla ESM Runtime** | **2** ESM packages | `@rawgo/frontend` (`v1.13.0`, `49` entrypoints, `36` `#imports`) & `@rawgo/reactive` (`v2.2.0`) | `0` npm packages, `0` `node_modules`, `0` bundlers, `0` `eval` |
| **Showcases & Sovereign Flagships** | **472** Go modules | `examples/*` (standalone ordinary-Go, `mvc/core` + packs, full `mvc.App`) | Go `1.27.4` stdlib + first-party RawGo modules only |
| **Total Repository Roots** | **774** Go modules + **2** ESM | SPDX `MIT` License | Enforced across all `//go:build` tags via `rawgo verify-deps` |

```mermaid
flowchart TD
    subgraph Consumers["472 Reference Showcases & Production Applications"]
        OrdGo["Ordinary Go Services (0 MVC imports)"]
        CoreApps["Lean Web & API Apps (mvc/core + 1..8 Domain Packs: 99 / 112 / 113 Active Primitives)"]
        FullMVC["Full-Stack Sovereign Flagships (mvc.App v1.9.0)"]
    end

    subgraph Composition["Composition & Tooling Layer (github.com/ericsonweah/rawgo/mvc v1.9.0)"]
        CoreKernel["mvc/core (20 Foundational Web/App Primitives)"]
        Packs["8 Opt-In Packs: admin | ai (16) | commerce (22) | data (11) | observability (3) | ops (21) | protocol (7) | scicomp (19)"]
        RootMVC["mvc.App (All 301 Primitives Integrated)"]
        CLI["mvc/cmd/rawgo (verify-deps, audit, release-prepare, deploy-bundle, 35+ --self-test inspectors)"]
    end

    subgraph Browser["Zero-Dependency Browser Runtime (frontend/)"]
        FE["@rawgo/frontend v1.13.0 (49 Entrypoints, 36 #imports, Admin, PRF Vault/RAR Step-Up, OPFS RFC9162 WAL, PQC ML-DSA-65, Nexos, CRDT, SDSPA, Live)"]
        RX["@rawgo/reactive v2.2.0 (IsomorphicBladeEngine, 5-Tier State, PortableValues BigInt/Money)"]
    end

    subgraph Primitives["301 Independent Zero-Dependency Primitives (primitives/*)"]
        PData["Lakehouse, OLAP & Succinct: sqlite v0.15.0, olap v0.2.0, fmindex v0.2.0, succinct v0.2.0, parquet/roaring/erasure/cdc/vector v0.2.0, sql v0.3.0"]
        PDist["Lock-Free, Consensus & Sandboxes: disruptor v0.2.0, stm v0.2.0, fountain v0.2.0, raft v0.3.0, crdt v0.3.0, nexosjs v0.2.0, wasm/wasi v0.2.0"]
        PSec["Zero-Trust, Enclave & Markets: auth v0.14.0, vault/policy/bdd/sbom v0.2.0, pqc/oram/privacy/dkg/mpc/fhe/ipa/zkp v0.2.0, ledger v0.12.0, mincostflow/orderbook/auction v0.2.0"]
        POps["Admin, Networking, LSP, MCP & Ops: admin v0.2.1, unified v0.11.0, quic v0.3.0, lsp v0.2.0, mcp v0.2.0, router v0.3.0, deploy v0.6.0, pm v0.2.0, observe v0.2.0"]
        PFront["Formal, Quant & SciComp: gentzen v0.9.0, petri/cdcl/grobner/multigrid/weno v0.2.0, timedauto/fmm/etdrk4/tucker/dg/parareal v0.2.0, smt/egraph v0.3.0, fem v0.3.0, sde v0.4.0"]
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
# 1. Verify zero third-party dependencies, cross-tag Go AST purity & pure-Go ESM manifests across all 774 Go modules
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo verify-deps --root ..

# 2. Run enterprise security header, secret-redaction & SHA-256 handoff integrity audit
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo audit --root ..

# 3. Prove physical standalone primitive isolation in an empty temp directory (zero siblings, empty GOMODCACHE)
RAWGO_SKIP_NODE=1 sh scripts/verify_isolation.sh sqlite olap fmindex succinct mincostflow ledger vault policy bdd sbom auth disruptor stm fountain cdcl lsp gentzen petri multigrid weno grobner

# 4. Run dual-mode Flagship Treasury v1.8.0 (/api/treasury/v180-unification, WS treasury.v180_unification, TCP FXTK V180: Basel III SA-CVA + SMA OpRisk + camt.053.001.10 reconciliation, cost-scaling netting, WebAuthn PRF + RAR PQ-DPoP, SQLite v0.15.0)
cd ../examples/global-fx-treasury && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run . --demo

# 5. Run dual-mode Epistemic & Quantitative Lab v1.8.0 (9-Panel Observatory: Synthetic Hopf Fibration & Serre Spectral Sequence, Karp-Miller Petri PvP, Ruge-Stuben AMG, Borges WENO-Z 1D Euler Sod Shock Tube, Faugere F4 Grobner)
cd ../epistemic-quant-lab && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run . --demo
```

> [!TIP]
> Need to inspect on-disk WAL files, SQLite `MERGE INTO` / morsel-parallel / `SQL/PGQ` plans, `OLAP` `DataCube`/`HLL`/`DDSketch` & `Succinct` `LOUDS`/`FM-Index` structures, Enclave `Vault` + Cedar `Policy` ROBDD diffs + RFC 9162 `SBOM` VEX gates, `Disruptor` + `Raptor` `Fountain` + `DRAT` `CDCL` proofs, or Synthetic Hopf / `AMG` / `WENO-Z` witnesses in production? Run `go run ./cmd/rawgo <subsystem>-inspect --self-test` inside `mvc/` to execute any of RawGo's **35+ built-in operational inspectors** (`olap-succinct-inspect`, `vault-policy-sbom-inspect`, `disruptor-fountain-cdcl-inspect`, `hopf-amg-weno-inspect`, `sqlite-inspect`, `pqc-oram-inspect`, `egraph-datalog-inspect`, `pushout-tt-inspect`, `orderbook-irrbb-inspect`, `raft-inspect`, `frost-mpc-inspect`, `mcp-vector-inspect`, `directed-dg-inspect`, `zkp-inspect`, `wasm-inspect`, `real-cohesive-inspect`, `cohesive-inspect`, `univalence-inspect`, `homotopy-inspect`, `proof-inspect`, `logic-inspect`, `quant-inspect`, `scicomp-inspect`, `saga-inspect`, `stream-inspect`, `lsm-inspect`, `tsdb-inspect`, `mesh-inspect`, `crdt-inspect`, `gossip-inspect`, `actor-inspect`, `discovery-inspect`, `observe-inspect`, `h3-inspect`, `mcp-inspect`).

---

## 3. Guided Reading Tracks by Engineering Persona

### Track A — Backend & Full-Stack Product Engineer
1. **[Part I: Architectural Laws & Zero-Dependency Boundary](PART_I_FOUNDATIONS_AND_BOUNDARIES.md)** — Understand inert imports, native `http.Handler` / `context.Context` contracts, and how standalone primitives compose without global state.
2. **[Part II: Composition Spectrum — Standalone, `mvc/core`, 7 Packs (`99` / `112` Active Primitives) & `mvc` `v1.8.0`](PART_II_CORE_MVC_AND_DOMAIN_PACKS.md)** — Choose between ordinary Go, the 20-primitive `mvc/core` kernel, domain packs, and `mvc.App`; wire fluent `.Default()` routes, validation changesets, incremental UTF-16 rope `LSP` (`lsp v0.2.0`), Markdown mail, notifications, and durable `queue` workers.
3. **[Part III: Isomorphic Blade, Resumable `NexosJS` `v0.2.0`, Browser `PRF` Vault / `OPFS` WAL & Heliosphere Live UI](PART_III_ISOMORPHIC_BLADE_LIVE_AND_VANILLA_ESM.md)** — Author shared `.blade.html` templates once for Go SSR and browser `IsomorphicBladeEngine`, seal $O(1)$ resumable islands (`nxrs1` HMAC-SHA256) and W3C View Transitions, preserve `int64` / `PortableMoney` precision via `BigInt`, and coordinate `rawgo-sdspa` + `rawgo-live` + `@rawgo/frontend` `v1.13.0` (`prf_stepup_rar.js`, `opfs_wal_sync.js`, `pqc_hybrid.js`, `scim_ssf.js`, `peritext_movetree.js`).
4. **[Part IV (Sections 1–4): SQLite `v0.15.0`, Columnar `OLAP`/`FM-Index`/`Succinct` `v0.2.0`, Lakehouse `Parquet`/`Roaring`/`Erasure` `v0.2.0` & Watermark `CDC`](PART_IV_SQLITE_PERSISTENCE_AND_DISTRIBUTED_SYSTEMS.md)** — Use pure-Go SQLite (SQL:2016 `MERGE INTO` + `RETURNING`, `4.29x` 8-worker morsel parallel scan/aggregates, SQL/PGQ `MATCH` graph paths, `DPccp` join optimizer, Split-Block Bloom hash-joins, `ASOF JOIN`, `VectorizedBatch`, Window `EXCLUDE`, row-value B-Tree seeks, `STRICT` tables, Expression Indexes, `RGW1` WAL streaming, `R*-Tree` $k$-NN, `JSONB`, `FTS5`, `AES-256-GCM`), `olap v0.2.0` (`DataCube`, `0`-alloc `HLLSketch`/`DDSketch` & `SelectionVector`), `fmindex v0.2.0` & `succinct v0.2.0`, `parquet`/`roaring`, DBLog `cdc v0.2.0`, and `HybridOutboxManager`.

### Track B — Distributed Systems, Lock-Free/STM Concurrency, Storage & SRE / Platform Architect
1. **[Part I (Sections 4–6): AST Verification & Two-Phase Release Engineering](PART_I_FOUNDATIONS_AND_BOUNDARIES.md)** — Enforce architectural invariants in CI (`verify-deps`, `verify_isolation.sh`) and orchestrate 301-module topological tagging (`release-prepare --mvc-version v1.8.0`).
2. **[Part IV (Sections 4–7): Lock-Free `Disruptor`, `TL2` `STM`, `GF(256)` Raptor `Fountain`, Cauchy/LRC `Erasure`, Joint-Consensus `Raft` `v0.3.0` & Wasm/WASI Sandboxes](PART_IV_SQLITE_PERSISTENCE_AND_DISTRIBUTED_SYSTEMS.md)** — Deep dive into `disruptor v0.2.0` (`72 ns/op` `0`-alloc `PublishBatch`, `177 ns/op` `0`-alloc `DiamondPipeline` & `WorkPool[T]`), `stm v0.2.0` (`TL2` opacity, blocking `Retry()`, `TChan[T]` & 64-way `TMap[K,V]`), `fountain v0.2.0` (`SystematicRaptorCodec` recovering $K$ symbols from any $K+2$ packets), `erasure v0.2.0` (`935 MB/s` `0`-alloc `CauchyRSCodec` & Azure `LRCCodec`), `raft v0.3.0`, `crdt v0.3.0`, and deterministic `wasm`/`wasi` `v0.2.0`.
3. **[Part V (Sections 4–5): Multiprotocol `unified` `v0.11.0`, `quic` `v0.3.0`, RFC 9162 `SBOM` OpenVEX Gates & `deploy` `v0.6.0`](PART_V_ZERO_TRUST_IDENTITY_TREASURY_AND_RAWX_OPS.md)** — Operate single-port HTTP/WS/TCP/UDP/H3 servers, QUIC migration + `0-RTT` + WebTransport datagrams, RFC 9162 Merkle transparency & OpenVEX release admission (`sbom v0.2.0`), tail-tolerant hedging, and Ed25519 fencing-token quorum rollouts.

### Track C — Security Architect, Cryptographer & Regulated FinTech Lead
1. **[Part V (Sections 1–2): WebAuthn `PRF` Envelope Vault, `RAR` PQ-`DPoP`, Enclave `Vault` `v0.2.0`, Cedar `Policy` + Symbolic ROBDD Diff, `ZDD`/`CTL` `BDD`, `SBOM` Transparency & PQC/ORAM/DP/ZK (`auth` `v0.14.0` + `vault`/`policy`/`bdd`/`sbom` `v0.2.0`)](PART_V_ZERO_TRUST_IDENTITY_TREASURY_AND_RAWX_OPS.md)** — Deploy WebAuthn Level 3 `PRF` DEK wrap/unwrap/rotation, RFC 9396 `RAR` + `MLDSA65-Ed25519` PQ-`DPoP` transaction binding & RFC 9470 Step-Up, OpenID `CAEP` & `SelectiveMerkleCredential`, Enclave `TransitEngine` (`ML-DSA-65 + Ed25519` signing, convergent encryption, zero-plaintext `RewrapCiphertext`, Shamir `RekeyCeremony` & `LeaseTreeManager`), Cedar ABAC + ROBDD privilege-escalation witness synthesis (`DiffCedarPoliciesSymbolic`), RFC 9162 Merkle logs + PQ DSSE + OpenVEX, FIPS 204/205 `PQC`, `RecursivePathORAM`, Rényi `DP`, and `FROST`/`SPDZ`/`BFV`/`IPA`/`GKR`.
2. **[Part V (Section 3): Basel III `SA-CVA` & `SMA` OpRisk, ISO 20022 `camt.053.001.10` Reconciliation, Cost-Scaling Multilateral Netting, `IRRBB / LCR / NSFR`, L3 `Orderbook` & Pillar-1 `FRTB` (`ledger` `v0.12.0` + `mincostflow`/`orderbook`/`auction` `v0.2.0`)](PART_V_ZERO_TRUST_IDENTITY_TREASURY_AND_RAWX_OPS.md)** — Execute Basel III `MAR50` Standardized `SA-CVA`, `OPE25` `SMA` Operational Risk (`BI`, `BIC`, `LC`, `ILM`, `ORC`), ISO 20022 `camt.053.001.10` end-of-day 3-way `FileJournal` reconciliation, Goldberg–Tarjan $\varepsilon$-cost-scaling `OptimizeMultilateralNettingFlow` with complementary-slackness certificates (`mincostflow v0.2.0`), `SRP31` `IRRBB`, `LCR`/`NSFR`, `pacs.009.001.10`, L3 CLOB (`1.05 µs/op`), Frequent Batch / Treasury auctions, and Unified `FRTB` Pillar-1.
3. **[Part VI (Sections 3–5): Regulated Quant Risk, Karp–Miller / Siphon-Trap Atomic PvP Petri Certification & Timed-Automata SLA Verification](PART_VI_PHILOSOPHICAL_QUANTITATIVE_AND_SCICOMP_FRONTIERS.md)** — Bridge continuous rough-volatility/OT/SDP/TDA/3D-DEC/TT-ALS risk models into exact `int64` minor-unit ledger holds and certify deadlock-free atomic PvP settlement via Commoner's Siphon-Trap theorem & Farkas $P$-/$T$-invariants (`petri v0.2.0`) plus Alur–Dill `ExtraLUPlus` (`timedauto v0.2.0`).

### Track D — Formal Methods, Applied Mathematics & AI Safety Researcher
1. **[Part VI (Sections 1–2 & 7–11): Synthetic Hopf Fibration & Serre Spectral Sequence (`gentzen` `v0.9.0`), `2WL`+`DRAT` `CDCL` (`v0.2.0`), Faugère $F_4$ `Gröbner` (`v0.2.0`), `ZDD`/`CTL` `BDD`, Karp–Miller `Petri`, E-Graphs & Datalog](PART_VI_PHILOSOPHICAL_QUANTITATIVE_AND_SCICOMP_FRONTIERS.md)** — Explore `gentzen v0.9.0` (Synthetic Hopf fibration $S^1 \hookrightarrow S^3 \xrightarrow{\eta} S^2$ with $H(\eta)=1$, James reduced product $\Sigma J_m(S^1) \simeq \bigvee S^{k+1}$, exact `*big.Rat` Serre spectral sequence `ComputeSpectralSequence` separating $S^3$ `[1,0,0,1]` via $d_2$ from $S^2 \times S^1$ `[1,1,1,1]` and quaternionic $S^7$ via $d_4$, plus Pushouts/Torus/Mayer–Vietoris & Directed/Real-Cohesive HoTT), `cdcl v0.2.0` (`SolveCDCL2WL` + `VerifyDRATProof`), `grobner v0.2.0` (`ComputeGrobnerF4`, Rabinowitsch `ProveRadicalIdealMembership` & `AnalyzeQuotientAlgebra`), `bdd v0.2.0` (`ZDDManager`, `VerifySymbolicCTL`, Rudell `-96.6%` sifting), `petri v0.2.0`, `egraph v0.3.0`, `datalog v0.2.0`, and `smt v0.3.0`.
2. **[Part VI (Sections 3–12): Ruge–Stüben `AMG` (`multigrid` `v0.2.0`), 5th-Order Borges `WENO-Z` 1D Euler (`weno` `v0.2.0`), 3D Octree `FMM`, Adaptive `ETDRK4` & 6D/10D Tensor-Train `TT-ALS`](PART_VI_PHILOSOPHICAL_QUANTITATIVE_AND_SCICOMP_FRONTIERS.md)** — Dive into `multigrid v0.2.0` (`BuildAMGHierarchy`, `SolveAMG`, `SolveAMGCG` 4–7 iteration mesh-independent convergence `< 1e-10` on $10^4\times$ jumping-conductivity elliptic PDEs & `SolveFMG2D`), `weno v0.2.0` (5th-order Borges `WENO-Z` `order 5.09` + Toro `HLLC` & `SSP-RK3` `SolveEuler1DWENOZ`, Sod shock-tube $L^1$ $\rho$ error `0.22%`, conservation defect `3.8e-14`), `fmm v0.2.0`, `etdrk4 v0.2.0`, `tucker v0.2.0`, `dg v0.2.0`, and `parareal v0.2.0`.

---

## 4. Complete Manual Volumes & Section Directory

### [Part I — Architectural Laws, Zero-Dependency Boundary & Standalone Primitive Isolation](PART_I_FOUNDATIONS_AND_BOUNDARIES.md)
- **1.1** The Two Hard Project Boundaries (`go1.27.4` stdlib + vanilla HTML/CSS/ESM; zero sibling imports across 300 primitives)
- **1.2** Standalone Primitive Isolation & Provenance-Tracked Native Incorporation
- **1.3** The Inert-Import Law & Explicit Lifecycle Ownership (`Open` vs. `Start` vs. `Shutdown`)
- **1.4** Native Go Interoperability Contracts (`http.Handler`, `context.Context`, `database/sql/driver`, `io/fs.FS`, `net.Conn`)
- **1.5** Cross-Platform AST & Manifest Verification (`rawgo verify-deps`, `rawgo audit`, `scripts/verify_isolation.sh`)
- **1.6** Two-Phase Topological Multi-Module Release Engineering (`rawgo release-prepare --mvc-version v1.8.0` — `301` tags)

### [Part II — Composition Spectrum: Standalone Go, `mvc/core`, 7 Domain Packs & Full-Stack `mvc`](PART_II_CORE_MVC_AND_DOMAIN_PACKS.md)
- **2.1** Choosing Your Composition Tier (Standalone Primitives vs. `mvc/core` vs. 7 Domain Packs (`99` / `112` active primitives) vs. Root `mvc.App` `v1.8.0`)
- **2.2** Inside the 20-Primitive `mvc/core` Kernel & `core.Extension` Contract
- **2.3** Catalog of the 7 Opt-In Domain Packs (`ai` `16`, `commerce` `22`, `data` `11`, `observability` `3`, `ops` `21`, `protocol` `7`, `scicomp` `19` / `+13` unique)
- **2.4** Expressive Radix Routing, `.Default()` Starter Overrides, Signed URLs & Admission Middleware
- **2.5** Reusable `OperationFunc` Architecture, Typed Changesets, Safe Markdown Mail & Durable Notifications
- **2.6** Crash-Durable `queue` WAL Workers, Incremental `LSP` `v0.2.0` (`TextRope`, Delta Tokens & Cross-Layer Rename) & the `rawgo` Inspector CLI (`35+` `--self-test` commands)

### [Part III — Zero-Dependency Browser Runtime, Isomorphic Blade, Browser `PRF` Vault & `OPFS` WAL, Resumable `NexosJS`, 5-Tier State & Heliosphere Live UI](PART_III_ISOMORPHIC_BLADE_LIVE_AND_VANILLA_ESM.md)
- **3.1** Bundler-Free ESM Architecture (`@rawgo/frontend` `v1.13.0` — `48` entrypoints, `35` `#imports` including `prf_stepup_rar.js`, `opfs_wal_sync.js`, `pqc_hybrid.js` & `resumable_transitions.js`; `@rawgo/reactive` `v2.2.0` & CSP-Hashed `<script type="importmap">`)
- **3.2** Unified Server/Browser `IsomorphicBladeEngine`, Server-Only Exclusions & Sanitized CommonMark `@markdown`
- **3.3** Lossless `PortableMoney` & `int64` ↔ `BigInt` Wire Serialization (`> Number.MAX_SAFE_INTEGER`)
- **3.4** The 5-Tier State Precedence Contract (Tiers A–E), Local-First `OPFS` RFC 9162 Merkle WAL (`opfs_wal_sync.js`) & Cross-Tab Profile Isolation
- **3.5** Coherent `rawgo-sdspa` Epoch-Keyed Navigation, Resumable `NexosJS` `v0.2.0` Islands (`nxrs1` HMAC-SHA256, Selective Hydration & W3C View Transitions) & Stream/Tunnel Bypass
- **3.6** Heliosphere `rawgo-live` Server-Authoritative Components, `ActionLedger` Replay, WCAG 2.2 AA `AuditComponentHTML` & Interactive 9-Panel Scientific SVG/Canvas Observatories

### [Part IV — Pure-Go SQLite `v0.15.0`, Columnar `OLAP` / `FM-Index` / `Succinct` `v0.2.0`, Lakehouse `Parquet`/`Roaring`/`Erasure`, Lock-Free `Disruptor` / `TL2` `STM` / `Raptor` `Fountain`, Raft `v0.3.0` & Wasm/WASI Sandboxes](PART_IV_SQLITE_PERSISTENCE_AND_DISTRIBUTED_SYSTEMS.md)
- **4.1** Pure-Go `primitives/sqlite` `v0.15.0` Storage Architecture (SQL:2016 `MERGE INTO` + `RETURNING`, Row-Value `(a,b)>(x,y)` Composite B-Tree Seeks `51.5x` speedup, `STRICT` Tables, Expression Indexes, `R*-Tree` `+aux`/$k$-NN, `FTS5`, Binary `JSONB`)
- **4.2** Adaptive Morsel-Driven Parallel Scan/Aggregates (`4.29x` 8-worker speedup), SQL/PGQ Graph-Path `MATCH`, `DPccp` Join Optimizer, Split-Block Bloom Hash-Joins & Temporal `ASOF JOIN` (`sqlite` `v0.15.0`)
- **4.3** Physical WAL-Frame Streaming (`RGW1`), Binary `Changeset`/`Patchset` (`RGC1`/`RGP1`), `AES-256-GCM` Encryption, Browser `OPFSWALJournal` & `/usr/bin/sqlite3` Interoperability
- **4.4** Columnar `OLAP` (`olap` `v0.2.0` `DataCube`, `0`-alloc `HLLSketch`/`DDSketch` & `SelectionVector` `5.09x` speedup), Compressed `FM-Index` (`fmindex` `v0.2.0` Wavelet & Bidirectional) & $O(1)$ `Succinct` (`succinct` `v0.2.0` `CompactRankSelect`, `SuccinctRMQ`, `LOUDSNavigator`), Lakehouse `Parquet`/`Roaring`, Watermark `CDC` & `HybridOutboxManager`
- **4.5** Lock-Free `Disruptor` (`72 ns/op` `0`-alloc `PublishBatch` & `DiamondPipeline`), `TL2` `STM` (`Retry()`, `TChan`, `TMap`), Systematic Raptor `Fountain` ($\text{GF}(256)$ $K+2$ recovery), Cauchy/LRC `Erasure` (`935 MB/s` `0` allocs), Dynamic Consensus (`raft` `v0.3.0`), Rich-Text `CRDT` (`v0.3.0`) & Quantized `Vector` (`v0.2.0`)
- **4.6** Deterministic Wasm 1.0 Bytecode Validation, Instant Snapshots & Capability-Quota `wasi_snapshot_preview1` Sandboxes (`wasm` `v0.2.0` & `wasi` `v0.2.0`)
- **4.7** Consistency Matrix, Single-Writer `LOCK` Fencing & Explicit `*UncertainProposalError` / `*UncertainDeliveryError` Semantics

### [Part V — WebAuthn `PRF` & `RAR` PQ-`DPoP` Identity (`auth` `v0.14.0`), Enclave `Vault` / Cedar `Policy` / `ZDD` `BDD` / RFC 9162 `SBOM`, `FIPS 204/205` × `Path-ORAM` × `RDP`, Cost-Scaling Netting & Basel III `SA-CVA / SMA / IRRBB / FRTB` Treasury](PART_V_ZERO_TRUST_IDENTITY_TREASURY_AND_RAWX_OPS.md)
- **5.1** Zero-Trust WebAuthn `PRF`, `RAR` PQ-`DPoP` & Composite PQ Identity (`primitives/auth` `v0.14.0` & `@rawgo/frontend` `v1.13.0`): WebAuthn L3 `PRF` DEK Wrap/Unwrap/Rotation (`prf_stepup_rar.js`), RFC 9396 `RAR` + `MLDSA65-Ed25519` PQ-`DPoP` Transaction Binding & RFC 9470 Step-Up, OpenID `CAEP`, `SelectiveMerkleCredential`, Composite PQ JWT/JWKS, RFC 9180 `crypto/hpke` (`pqc_hybrid.js`), `SCIM 2.0` + `SSF`/`RISC`, `GNAP`, `X25519MLKEM768`, OpenID4VCI/VP & FAPI 2.0
- **5.2** Enclave `Vault` (`vault` `v0.2.0` `TransitEngine` `ML-DSA-65 + Ed25519`, Shamir `RekeyCeremony` & `LeaseTreeManager`), Cedar ABAC & Symbolic ROBDD Diff (`policy` `v0.2.0` + `bdd` `v0.2.0` `ZDD`/`CTL`/Rudell Sifting), RFC 9162 Transparency & OpenVEX (`sbom` `v0.2.0`), FIPS 204/205 `PQC`, `RecursivePathORAM`, Rényi `DP` & `FROST`/`SPDZ`/`BFV`/`IPA`/`GKR` Custody
- **5.3** Goldberg–Tarjan $\varepsilon$-Cost-Scaling Multilateral Netting (`mincostflow` `v0.2.0`), L3 Microstructure (`orderbook`, `auction` `v0.2.0`) & Regulated Multi-Currency Treasury (`ledger` `v0.12.0`: Basel III `MAR50` `SA-CVA`, `OPE25` `SMA` OpRisk, ISO 20022 `camt.053.001.10` 3-Way `FileJournal` Reconciliation, `SRP31` `IRRBB`, `BCP40` `LCR` & `NSF30` `NSFR`, `pacs.009.001.10`, Unified `FRTB` Pillar-1, CLS PvP & UMR SIMM)
- **5.4** Multiprotocol `primitives/unified` `v0.11.0` & `primitives/quic` `v0.3.0`: RFC 9000 §9 Connection Migration, `0-RTT` `AntiReplayStrikeRegister`, RFC 9221/9297 WebTransport Datagrams, Tail-Tolerant Hedging, `AdaptiveCircuitBreaker`, `TenantFairQueueScheduler`, `SCM_RIGHTS` Hitless Handoff & `cgroup v2` Supervision
- **5.5** Multi-Region Fleet Operations (`primitives/deploy` `v0.6.0` & `primitives/sbom` `v0.2.0`): Failure-Domain Anti-Affinity Placement, Ed25519 Monotonic Epoch Fencing Leases, `QuorumRolloutCoordinator`, OpenVEX Release Gates & Signed Ops Bundles

### [Part VI — Synthetic Hopf Fibrations & Serre Spectral Sequences, `DRAT`-Certified `CDCL`, Faugère $F_4$ `Gröbner`, Karp–Miller `Petri`, Ruge–Stüben `AMG`, Borges `WENO-Z` Euler & Tensor-Train PDEs](PART_VI_PHILOSOPHICAL_QUANTITATIVE_AND_SCICOMP_FRONTIERS.md)
- **6.1** Constructive MLTT, Cubical Univalence, Cohesive/Directed/Pushout HoTT & Synthetic Hopf Fibration / James Reduced Product / Serre Spectral Sequence (`gentzen` `v0.9.0`), Lattice `E-Graphs` (`egraph` `v0.3.0`), `ZDD`/`CTL` `BDD` (`bdd` `v0.2.0`) & Heyting/Galois Lattices (`lattice` `v0.2.0`)
- **6.2** `2WL`+`VSIDS`+`DRAT` SAT (`cdcl` `v0.2.0`), Faugère $F_4$ Sparse Matrix Gröbner Bases & Rabinowitsch Radical Certificates (`grobner` `v0.2.0`), Stratified Magic-Sets `Datalog` (`datalog` `v0.2.0`), `PDEL` (`kripke` `v0.5.0`), AGM/Causal, Nelson–Oppen `QF_AUFLRA` (`smt` `v0.3.0`) & `MCP` `2025-06-18`
- **6.3** Continuous-Time & Rough-Path Quant (`sde` `v0.4.0`), Moment–SOS/SDP (`mehrotra` `v0.4.0`), Optimal Transport / JKO $W_2$ Flows / Cellular Sheaves (`ot`, `sinkhorn`, `tda`, `infogeo`) & 2D/3D Simplicial DEC Hodge (`fem` `v0.3.0`)
- **6.4** The Exact Monetary Boundary: Directional-Ceiling `math/big.Rat` $\to$ `int64` Minor-Unit Holds & Conservation-Exact Execution Slicing
- **6.5** Girard `ILL` Quarantine Sagas (`sessiontype`, `workflow`, `mtl`), Karp–Miller $\omega$-Coverability, Farkas $P$-/$T$-Invariants & Commoner Siphon-Trap Atomic PvP Certification (`petri` `v0.2.0`), Timed Automata `ExtraLUPlus` (`timedauto` `v0.2.0`), Octagons (`absinterp` `v0.2.0`), Büchi Lassos (`buchi` `v0.2.0`), IC3/PDR & HotStuff Safety
- **6.6** Ruge–Stüben Algebraic Multigrid `AMG` & `FMG` (`multigrid` `v0.2.0`), 5th-Order Borges `WENO-Z` 1D Euler `HLLC` Shock-Tube (`weno` `v0.2.0`), 3D Octree `FMM` (`fmm` `v0.2.0`), Adaptive `ETDRK4(3)` Merton Jump PIDE (`etdrk4` `v0.2.0`), 6D/10D Tensor-Train `TT-ALS` (`tucker` `v0.2.0`), Nodal `DG`, `MGRIT` & NUTS/Control
- **6.7** Frontier Wave IV (`mvc/v1.4.0`): Crisp-Cohesive Modal HoTT, DEL/BMS Product Updates, Cellular Sheaf Cohomology, JKO $W_2$ Flows, Koopman `EDMD`/LQR & Lasserre Moment–SOS Hierarchies
- **6.8** Frontier Wave V (`mvc/v1.5.0`): Shulman's Real-Cohesive Adjoint Triple ($\Pi_{\text{shape}} \dashv \flat \dashv \sharp$), Kooi–van Benthem Probabilistic DEL (`PDEL`), 3D Tetrahedral DEC Maxwell Hodge & Lyons–Davie / Lie Log-ODE Rough Differential Equations + Rough Bergomi
- **6.9** Frontier Wave VI (`mvc/v1.6.0`): Riehl–Shulman Simplicial / Directed Type Theory ($\mathbb{2}, \Delta^2/\Delta^3$, Segal & Directed Yoneda), Miné Relational Octagons, Gerth–Peled–Vardi–Wolper LTL-to-Büchi Lasso Synthesis, Hesthaven–Warburton Nodal LGL `DG` (`0 allocs/op`) & Multi-Level `FAS` `MGRIT`
- **6.10** Frontier Wave VII (`mvc/v1.7.0`): Homotopy Pushouts, 2-Torus $T^2$ & Smith Normal Form Mayer–Vietoris Cohomology, Timed Automata `ExtraLUPlus` SLA Verification, 3D Adaptive Octree & Chebyshev `FMM`, Adaptive `ETDRK4(3)` Merton Jump PIDE & 6D/10D Tensor-Train `TT-ALS` PDEs
- **6.11** Frontier Wave VIII (`mvc/v1.8.0`): Synthetic Hopf Fibration $S^1 \hookrightarrow S^3 \to S^2$, James Construction & Serre Spectral Sequence, Karp–Miller / Siphon-Trap Petri Net Settlement Verification, Ruge–Stüben `AMG` / `FMG`, 5th-Order Borges `WENO-Z` 1D Euler Shock-Tube & Faugère $F_4$ Matrix Gröbner Bases
- **6.12** Flagship 9-Panel Observatory (`examples/epistemic-quant-lab` Panel IX + `POST /api/lab/frontier-v180`) & Honest Scope Disclosures

---

## 5. Cross-Links to Canonical Engineering Ledgers & Runbooks

| Document | Purpose |
| :--- | :--- |
| **[Engineering Progress Record & Capability Ledger](../PROGRESS_RECORD.md)** | Chronological engineering ledger, full module inventory, architectural decisions, matched benchmarks, and release provenance through `mvc/v1.8.0` & `@rawgo/frontend@1.13.0`. |
| **[System & MVC Upgrade Guide](../SYSTEM_AND_MVC_UPGRADE_GUIDE.md)** | Capability ownership matrix across Outcomes 1–49, quiescent `-count=3` benchmark medians, migration notes, and explicit scope boundaries. |
| **[Architecture & Module Boundaries](../ARCHITECTURE.md)** | Concise specification of layer separation, distributed consistency semantics, file-lock scope, and module resolution rules. |
| **[Verification & Qualification Guide](../VERIFICATION.md)** | Reproducible canonical pure-Go (`CGO_ENABLED=0`) vs. supplemental (`-race` CGo, `node` ESM, Linux `cgroupv2`) verification suites. |
| **[Multiprotocol Bridge & Runtime Report](../MULTIPROTOCOL_BRIDGE_AND_RUNTIME_REPORT.md)** | Polyglot FastCGI v1 / `RBG1` bridge (`primitives/bridge`), ACME TLS (`primitives/acme`), and `examples/rawgo-runtime`. |
| **[RawX Infrastructure Report](../RAWX_INFRASTRUCTURE_REPORT.md) & [Operator Runbook](../RAWX_OPERATOR_RUNBOOK.md)** | Non-web infrastructure supervision (`rawx-ops`, `rawx-forge`, `rawx-cloud`, `rawx-console`). |
