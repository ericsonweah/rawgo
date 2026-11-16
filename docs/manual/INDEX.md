# RawGo Official Production Documentation Suite (`mvc/v1.13.0`)

**Go Extended: A Cohesive, 100% Zero-Third-Party-Dependency Full-Stack, Sovereign Multilingual Admin & Publishing, Adaptive Lakehouse/OLAP & Compressed Suffix/FST Indexing, Distributed 2PC/Sharding/NetCalc/WebRTC Systems, Regulated IRB/DvP FinTech, PrivacyPass/DBSC/SLSA/OSCAL Zero-Trust Security & Formal Scientific Ecosystem**

Welcome to the official production manual for **RawGo** (`mvc/v1.13.0`, `@rawgo/frontend` `v1.14.0`, `@rawgo/reactive` `v2.2.0`). RawGo pairs the explicit concurrency, single-binary compilation, and native `net/http` / `context.Context` composability of the Go `1.27.4` standard library with full-stack ergonomics, Sovereign Multilingual `Admin` `v0.4.0` (`mvc/packs/admin`, `@rawgo/frontend/admin` & `examples/sovereign-press`), pure-Go adaptive/vectorized/morsel-parallel SQLite `v0.16.0` (`AQE` broadcast switch & skew split, DBSP $\mathbb{Z}$-bag `IncrementalMaterializedView` `25.87 µs/op`, native `PIVOT` & `UNPIVOT`, SQL:2016 `MERGE INTO` + `RETURNING`, `4.29x` 8-worker morsel scan/aggregates, SQL/PGQ `MATCH`, `DPccp` join optimizer, Split-Block Bloom hash-joins & temporal `ASOF JOIN`) + `0`-alloc Minimal Acyclic `FST` `v0.2.0` (`88.12 ns/op`) + linear-time `SA-IS` `v0.2.0` (`70.72 ns/op` `0`-alloc `LCE`) + Elias–Fano `CSA` `v0.2.0` (`4.46 µs/op` `0`-alloc `Count` with zero raw text stored) + columnar `OLAP`/`FM-Index`/`Succinct`/`Parquet`/`Roaring`/`Erasure`/`CDC` `v0.2.0`, Presumed-Abort WAL `2PC`/`3PC`/`Wound-Wait` (`twopc v0.2.0`), `0`-alloc `Maglev` (`20.67 ns/op`) & `Jump` `Sharding` `v0.2.0`, `(min, +)` `NetCalc` `v0.2.0`, `STUN`/`ICE-Lite`/`DCEP` `WebRTC` `v0.2.0`, lock-free `Disruptor` + `TL2` `STM` + Raptor `Fountain` + dynamic joint-consensus `Raft` `v0.3.0`, unlinkable RFC 9380/9497/9577 `VOPRF` `PrivacyPass` + W3C `DBSC` + PQ-Composite `MLDSA65-Ed25519` RFC 9421/9530 HTTP Signatures (`auth v0.15.0` & `@rawgo/frontend@1.14.0` `privacy_pass_dbsc.js` / `http_sig_content_digest.js`), automated `ACME` `v0.2.0` (`tls-alpn-01`/`ARI`/`EAB`) + zero-ReDoS lexical `WAF` `v0.2.0` + SLSA v1.1 PQ `Provenance` `v0.2.0` + 4-framework OSCAL `Compliance` `v0.2.0` + enclave `Vault`/`Cedar`/`BDD`/`SBOM`/`PQC`/`ORAM`/`RDP`/`FROST`/`SPDZ`/`BFV`/`IPA`/`GKR`, Magnanti–Wong two-stage stochastic `Benders` `v0.2.0` + Basel III `CRE30–36` `F-IRB`/`A-IRB` Vasicek / `LEV30` / `LEX10–40` / ISO 20022 `sese.023/025` Securities `DvP` / `SA-CVA` / `SMA` / `IRRBB` / `LCR` / `NSFR` / Pillar-1 `FRTB` (`ledger v0.13.0`), Pager/Wagner–Graham incremental `LR(1)` `v0.2.0` + AVL-rope `LSP` `v0.2.0`, Knuth–Bendix completion (`knuthbendix v0.2.0`), Inductive/$A^*$ `ProcessMine` `v0.2.0`, HKM `SDP` `v0.2.0`, adaptive Restarted `PDHG` `v0.2.0` (`30,070x` tighter KKT), 2D MUSCL-HLLC Euler & Audusse Well-Balanced `SWE` (`fvm v0.2.0`), Ruge–Stüben `AMG`, Borges `WENO-Z`, Faugère $F_4$ `Gröbner`, and Freudenthal suspension / $K(G,n)$ / Alexander–Whitney cup-product cohomology ring HoTT (`gentzen v0.10.0`)—all built from first principles with **zero external runtime, build, test, CGo, or npm dependencies**.

> [!IMPORTANT]
> Every RawGo standalone primitive (`github.com/ericsonweah/rawgo/primitives/<name>`) is an isolated Go module with zero `require` and zero `replace` directives. Consuming applications can adopt a single primitive in an ordinary Go service, compose the 20-primitive `mvc/core` kernel with opt-in domain packs, or boot the complete 301-primitive `mvc.App` runtime—using the exact same underlying implementations and public APIs.

---

## 1. Ecosystem Snapshot (`mvc/v1.13.0`)

| Ecosystem Layer | Module / Package Count | Canonical Namespace & Version | Dependency Footprint |
| :--- | ---: | :--- | :--- |
| **Standalone Go Primitives** | **301** Go modules | `github.com/ericsonweah/rawgo/primitives/<name>` (`139` past `v0.1.0`, `162` at `v0.1.0`) | `0` external deps, `0` sibling imports, `CGO_ENABLED=0` |
| **MVC Kernel, 8 Domain Packs & CLI** | **1** Go module | `github.com/ericsonweah/rawgo/mvc` (`v1.13.0`), `mvc/core` (`20`), `mvc/packs/*` (`112` / `128` / `132` active), `mvc/cmd/rawgo` | Go `1.27.4` stdlib + first-party `primitives/*` only |
| **Browser Vanilla ESM Runtime** | **2** ESM packages | `@rawgo/frontend` (`v1.14.0`, `51` entrypoints, `38` `#imports`) & `@rawgo/reactive` (`v2.2.0`, `37` entrypoints) | `0` npm packages, `0` `node_modules`, `0` bundlers, `0` `eval` |
| **Showcases & Sovereign Flagships** | **473** Go modules | `examples/*` (standalone ordinary-Go, `mvc/core` + packs, full `mvc.App`, `sovereign-press`) | Go `1.27.4` stdlib + first-party RawGo modules only |
| **Total Repository Roots** | **775** Go modules + **2** ESM | SPDX `MIT` License (`302` topological release tags) | Enforced across all `//go:build` tags via `rawgo verify-deps` |

```mermaid
flowchart TD
    subgraph Consumers["473 Reference Showcases & Production Applications"]
        OrdGo["Ordinary Go Services (0 MVC imports)"]
        CoreApps["Lean Web & API Apps (mvc/core + 1..8 Domain Packs: 112 / 128 / 132 Active Primitives)"]
        FullMVC["Full-Stack Sovereign Flagships (mvc.App v1.13.0)"]
    end

    subgraph Composition["Composition & Tooling Layer (github.com/ericsonweah/rawgo/mvc v1.13.0)"]
        CoreKernel["mvc/core (20 Foundational Web/App Primitives)"]
        Packs["8 Opt-In Packs: admin (v0.4.0) | ai (18) | commerce (23) | data (15) | observability (3) | ops (25) | protocol (9) | scicomp (22)"]
        RootMVC["mvc.App (All 301 Primitives Integrated)"]
        CLI["mvc/cmd/rawgo (verify-deps, audit, release-prepare, deploy-bundle, 40+ --self-test inspectors)"]
    end

    subgraph Browser["Zero-Dependency Browser Runtime (frontend/)"]
        FE["@rawgo/frontend v1.14.0 (51 Entrypoints, 38 #imports, Admin, PrivacyPass/DBSC, PQ RFC9421 HTTPSig, PRF/OPFS WAL, PQC, Nexos, CRDT, SDSPA, Live)"]
        RX["@rawgo/reactive v2.2.0 (37 Entrypoints, IsomorphicBladeEngine, 5-Tier State, PortableValues BigInt/Money)"]
    end

    subgraph Primitives["301 Independent Zero-Dependency Primitives (primitives/*)"]
        PData["Lakehouse, OLAP & Compressed Text: sqlite v0.16.0, fst/sais/csa/sharding v0.2.0, olap/fmindex/succinct/parquet/roaring/erasure/cdc/vector v0.2.0, sql v0.4.0"]
        PDist["Distributed, Networking & Consensus: twopc/netcalc/webrtc v0.2.0, disruptor/stm/fountain v0.2.0, raft v0.3.0, crdt v0.3.0, nexosjs v0.2.0, wasm/wasi v0.2.0"]
        PSec["Zero-Trust, Supply-Chain & Markets: auth v0.15.0, acme/waf/provenance/compliance v0.2.0, vault/policy/bdd/sbom/pqc/oram/privacy/dkg/mpc/fhe/ipa/zkp v0.2.0, ledger v0.13.0, benders/mincostflow/orderbook/auction v0.2.0"]
        POps["Admin, Compilers, LSP, MCP & Ops: admin v0.4.0, lr1/lsp/mcp/processmine v0.2.0, unified v0.12.0, quic v0.3.0, router v0.3.0, deploy v0.7.0, pm/observe v0.2.0"]
        PFront["Formal, Optimization & SciComp: gentzen v0.10.0, knuthbendix/sdp/pdhg/fvm v0.2.0, petri/cdcl/grobner/multigrid/weno/timedauto/fmm/etdrk4/tucker/dg/parareal v0.2.0, smt/egraph v0.3.0, fem v0.3.0, sde v0.4.0"]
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
# 1. Verify zero third-party dependencies, cross-tag Go AST purity & pure-Go ESM manifests across all 775 Go modules
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo verify-deps --root ..

# 2. Run enterprise security header, secret-redaction & SHA-256 handoff integrity audit
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo audit --root ..

# 3. Prove physical standalone primitive isolation in an empty temp directory (zero siblings, empty GOMODCACHE)
RAWGO_SKIP_NODE=1 sh scripts/verify_isolation.sh sqlite fst sais csa benders ledger acme waf provenance compliance auth twopc sharding netcalc webrtc lr1 gentzen knuthbendix processmine sdp pdhg fvm

# 4. Run dual-mode Flagship Treasury v1.12.0 (/api/treasury/v1120-unification, WS treasury.v1120_unification, TCP FXTK V1120: Basel III IRB + LEV30/LEX + sese.023 DvP, Magnanti-Wong Benders, VOPRF PrivacyPass + DBSC + PQ RFC 9421, SQLite v0.16.0 AQE/IVM/PIVOT)
cd ../examples/global-fx-treasury && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run . --demo

# 5. Run dual-mode Epistemic & Quantitative Lab v1.12.0 (10-Panel Observatory Panel X: Freudenthal Suspension & Cup-Product Ring H*(CP^2;Z), Knuth-Bendix, Process Mining, HKM SDP, Restarted PDHG, 2D MUSCL-HLLC Euler & Audusse SWE)
cd ../epistemic-quant-lab && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run . --demo
```

> [!TIP]
> Need to inspect on-disk WAL files, SQLite `AQE` / $\mathbb{Z}$-bag `IVM` / `PIVOT` / `MERGE INTO` plans, `FST`/`SA-IS`/`CSA` compressed text indexes, `ACME` `tls-alpn-01`/`ARI` + lexical `WAF` + SLSA PQ `Provenance` + OSCAL `Compliance` postures, `2PC`/`Maglev` `Sharding`/`(min,+)` `NetCalc`/`WebRTC`/`LR(1)` engines, or Freudenthal / `SDP` / Restarted `PDHG` / 2D `FVM` witnesses in production? Run `go run ./cmd/rawgo <subsystem>-inspect --self-test` inside `mvc/` to execute any of RawGo's **40+ built-in operational inspectors** (`fst-sais-csa-inspect`, `acme-waf-provenance-inspect`, `twopc-netcalc-lr1-inspect`, `freudenthal-sdp-fvm-inspect`, `admin-inspect`, `olap-succinct-inspect`, `vault-policy-sbom-inspect`, `disruptor-fountain-cdcl-inspect`, `hopf-amg-weno-inspect`, `sqlite-inspect`, `pqc-oram-inspect`, `egraph-datalog-inspect`, `pushout-tt-inspect`, `orderbook-irrbb-inspect`, `raft-inspect`, `frost-mpc-inspect`, `mcp-vector-inspect`, `directed-dg-inspect`, `zkp-inspect`, `wasm-inspect`, `real-cohesive-inspect`, `cohesive-inspect`, `univalence-inspect`, `homotopy-inspect`, `proof-inspect`, `logic-inspect`, `quant-inspect`, `scicomp-inspect`, `saga-inspect`, `stream-inspect`, `lsm-inspect`, `tsdb-inspect`, `mesh-inspect`, `crdt-inspect`, `gossip-inspect`, `actor-inspect`, `discovery-inspect`, `observe-inspect`, `h3-inspect`, `mcp-inspect`).

---

## 3. Guided Reading Tracks by Engineering Persona

### Track A — Backend & Full-Stack Product Engineer
1. **[Part I: Architectural Laws & Zero-Dependency Boundary](PART_I_FOUNDATIONS_AND_BOUNDARIES.md)** — Understand inert imports, native `http.Handler` / `context.Context` contracts, and how standalone primitives compose without global state across all **301** primitives.
2. **[Part II: Composition Spectrum — Standalone, `mvc/core`, 8 Packs (`112` / `128` / `132` Active Primitives) & `mvc` `v1.13.0`](PART_II_CORE_MVC_AND_DOMAIN_PACKS.md)** — Choose between ordinary Go, the 20-primitive `mvc/core` kernel, 8 domain packs (including Sovereign `admin v0.4.0` & `examples/sovereign-press`), and `mvc.App`; wire fluent `.Default()` routes, validation changesets, Pager/Wagner–Graham incremental `LR(1)` (`lr1 v0.2.0`) & UTF-16 rope `LSP` (`lsp v0.2.0`), Markdown mail, notifications, and durable `queue` workers.
3. **[Part III: Isomorphic Blade, Browser `PrivacyPass`/`DBSC` & PQ RFC 9421, Resumable `NexosJS` `v0.2.0` & Heliosphere Live UI](PART_III_ISOMORPHIC_BLADE_LIVE_AND_VANILLA_ESM.md)** — Author shared `.blade.html` templates once for Go SSR and browser `IsomorphicBladeEngine`, seal $O(1)$ resumable islands (`nxrs1` HMAC-SHA256) and W3C View Transitions, preserve `int64` / `PortableMoney` precision via `BigInt`, and coordinate `rawgo-sdspa` + `rawgo-live` + `@rawgo/frontend` `v1.14.0` (`privacy_pass_dbsc.js`, `http_sig_content_digest.js`, `prf_stepup_rar.js`, `opfs_wal_sync.js`, `pqc_hybrid.js`, `admin/index.js`).
4. **[Part IV (Sections 1–4): SQLite `v0.16.0`, Minimal `FST` / `SA-IS` / `CSA` `v0.2.0`, Columnar `OLAP`/`Succinct` & Lakehouse `Parquet`/`Roaring`](PART_IV_SQLITE_PERSISTENCE_AND_DISTRIBUTED_SYSTEMS.md)** — Use pure-Go SQLite (`AQE` adaptive join plans, DBSP $\mathbb{Z}$-bag `IncrementalMaterializedView` `25.87 µs/op`, native `PIVOT`/`UNPIVOT`, SQL:2016 `MERGE INTO`, `4.29x` morsel parallel scan/aggregates, SQL/PGQ `MATCH`, `DPccp`, Bloom hash-joins, `ASOF JOIN`, `STRICT` tables, Expression Indexes, `RGW1` WAL streaming, `R*-Tree` $k$-NN, `JSONB`, `FTS5`, `AES-256-GCM`), `fst`/`sais`/`csa` `v0.2.0`, `olap`/`fmindex`/`succinct` `v0.2.0`, DBLog `cdc v0.2.0`, and `HybridOutboxManager`.

### Track B — Distributed Systems, `2PC`/`Sharding`/`NetCalc`/`WebRTC`, Lock-Free Concurrency & SRE / Platform Architect
1. **[Part I (Sections 4–6): AST Verification & Two-Phase Release Engineering](PART_I_FOUNDATIONS_AND_BOUNDARIES.md)** — Enforce architectural invariants in CI (`verify-deps`, `verify_isolation.sh`) and orchestrate **302-tag** topological staging (`release-prepare --mvc-version v1.12.0`).
2. **[Part IV (Sections 5–7): Presumed-Abort `2PC`/`3PC`/`Wound-Wait`, `0`-Alloc `Maglev`/`Jump` `Sharding`, `(min, +)` `NetCalc`, `WebRTC`, Lock-Free `Disruptor`/`STM`/`Fountain`, `Raft` `v0.3.0` & Wasm/WASI Sandboxes](PART_IV_SQLITE_PERSISTENCE_AND_DISTRIBUTED_SYSTEMS.md)** — Deep dive into `twopc v0.2.0` (`854.8 ns/op` WAL `2PC`, non-blocking `3PC` & `WoundWaitLockManager`), `sharding v0.2.0` (`20.67 ns/op` `0`-alloc `MaglevTable`, `43.61 ns/op` `0`-alloc `JumpConsistentHashBuckets` & live dual-write `ShardSplitOrchestrator`), `netcalc v0.2.0` (`MinPlusConvolve` & 5-hop PBOO `AnalyzeTandemNetworkPBOO`), `webrtc v0.2.0` (`STUN`, `ICE-Lite` + RFC 7675 consent, `DCEP` & `UDPDataChannelEndpoint`), `disruptor`/`stm`/`fountain`/`erasure` `v0.2.0`, `raft v0.3.0`, and deterministic `wasm`/`wasi` `v0.2.0`.
3. **[Part V (Sections 4–5): Automated `ACME` `v0.2.0`, Lexical `WAF` `v0.2.0`, SLSA PQ `Provenance` `v0.2.0`, OSCAL `Compliance` `v0.2.0`, `unified` `v0.11.0`, `quic` `v0.3.0` & `deploy` `v0.6.0`](PART_V_ZERO_TRUST_IDENTITY_TREASURY_AND_RAWX_OPS.md)** — Operate RFC 8737 `tls-alpn-01` / RFC 9773 `ARI` / `EAB` certificate automation, zero-ReDoS lexical SQLi/XSS `WAF` middleware, SLSA v1.1 hybrid PQ DSSE & W3C PROV taint gates, 4-framework OSCAL posture & Merkle+Ed25519 audit bundles, and Ed25519 fencing-token quorum rollouts.

### Track C — Security Architect, Cryptographer & Regulated FinTech Lead
1. **[Part V (Sections 1–2): Unlinkable `VOPRF` `PrivacyPass`, W3C `DBSC`, PQ-Composite RFC 9421 (`auth` `v0.15.0`), `ACME`/`WAF`/`Provenance`/`Compliance` (`v0.2.0`), Enclave `Vault`/`Policy`/`BDD`/`SBOM` & PQC/ORAM/DP/ZK](PART_V_ZERO_TRUST_IDENTITY_TREASURY_AND_RAWX_OPS.md)** — Deploy RFC 9380/9497/9577 unlinkable `PrivacyPass`, W3C `DBSC`, PQ-Composite `MLDSA65-Ed25519` RFC 9421 + RFC 9530 `Content-Digest` (`privacy_pass_dbsc.js` & `http_sig_content_digest.js`), WebAuthn L3 `PRF` DEK envelopes, RFC 9396 `RAR` PQ-`DPoP`, `SelectiveMerkleCredential`, SLSA v1.1 PQ DSSE, OSCAL compliance, Enclave `TransitEngine`, Cedar ROBDD diffs, FIPS 204/205 `PQC`, `RecursivePathORAM`, Rényi `DP`, and `FROST`/`SPDZ`/`BFV`/`IPA`/`GKR`.
2. **[Part V (Section 3): Basel III `CRE30–36` `F-IRB`/`A-IRB` Vasicek, `LEV30` & `LEX10–40`, ISO 20022 `sese.023/025` Securities `DvP`, Magnanti–Wong Stochastic `Benders`, `SA-CVA / SMA / IRRBB / LCR / NSFR / FRTB` & Cost-Scaling Netting (`ledger` `v0.13.0` + `benders`/`mincostflow`/`orderbook`/`auction` `v0.2.0`)](PART_V_ZERO_TRUST_IDENTITY_TREASURY_AND_RAWX_OPS.md)** — Execute Basel III `F-IRB`/`A-IRB` credit RWA, `LEV30` Leverage & `LEX10–40` Large Exposures, atomic 4-leg `sese.023.001.11`/`sese.025.001.11` Securities `DvP` & `pacs.010.001.05`, Magnanti–Wong Pareto-optimal two-stage stochastic collateral allocation (`20` iters $\to$ `7` iters), `SA-CVA`, `SMA` OpRisk, `camt.053.001.10`, `IRRBB`, `LCR`/`NSFR`, L3 CLOB, and Unified `FRTB` Pillar-1.
3. **[Part VI (Sections 3–5 & 12): HKM `SDP` Correlation Repair, Restarted `PDHG`, Inductive/$A^*$ Process Mining & Karp–Miller / Siphon-Trap Atomic PvP Certification](PART_VI_PHILOSOPHICAL_QUANTITATIVE_AND_SCICOMP_FRONTIERS.md)** — Repair broken correlation matrices via Higham–Qi `SDP`, solve large LPs to `1.82e-11` KKT via Restarted `PDHG`, audit settlement logs via $A^*$ trace alignment (`processmine v0.2.0`), and certify atomic PvP nets via Commoner's Siphon-Trap theorem (`petri v0.2.0`).

### Track D — Formal Methods, Applied Mathematics & AI Safety Researcher
1. **[Part VI (Sections 1–2 & 7–12): Freudenthal Suspension, $K(G,n)$ & Cup-Product Ring $H^*(\mathbb{C}P^2;\mathbb{Z})$ (`gentzen` `v0.10.0`), Knuth–Bendix Completion (`knuthbendix` `v0.2.0`), Inductive/$A^*$ `ProcessMine` (`v0.2.0`), `DRAT` `CDCL`, Faugère $F_4$ `Gröbner`, E-Graphs & Datalog](PART_VI_PHILOSOPHICAL_QUANTITATIVE_AND_SCICOMP_FRONTIERS.md)** — Explore `gentzen v0.10.0` (Freudenthal suspension $\pi_n(S^n)\cong\mathbb{Z}$ & $\pi_4(S^3)\cong\mathbb{Z}/2\mathbb{Z}$, $K(G,n)$, Alexander–Whitney cup-product ring separating $\mathbb{C}P^2$ [$x^2=y$] from $S^2\vee S^4$ [$x^2=0$], Synthetic Hopf/James/Serre spectral sequences, Pushouts/Torus & Directed/Real-Cohesive HoTT), `knuthbendix v0.2.0` (`LPO`/`KBO`, 10-rule group completion & unfailing abelian completion), `processmine v0.2.0`, `cdcl v0.2.0`, `grobner v0.2.0`, `egraph v0.3.0`, `datalog v0.2.0`, and `smt v0.3.0`.
2. **[Part VI (Sections 3–13): HKM `SDP` (`v0.2.0`), Restarted `PDHG` (`v0.2.0`), 2D MUSCL-HLLC Euler & Audusse Well-Balanced `SWE` (`fvm` `v0.2.0`), Ruge–Stüben `AMG`, Borges `WENO-Z`, 3D `FMM`, `ETDRK4` & 6D/10D `TT-ALS`](PART_VI_PHILOSOPHICAL_QUANTITATIVE_AND_SCICOMP_FRONTIERS.md)** — Dive into `sdp v0.2.0` (`SolveSDPPrimalDual`, `RepairCorrelationMatrixSDP`, `CertifyPolynomialSOS`), `pdhg v0.2.0` (`SolveLPRestartedPDHG` `30,070x` tighter KKT, `SolveBoxQPRestartedPDHG`, `Denoise2DTVPDHG`), `fvm v0.2.0` (`Solve2DEulerMUSCLHLLC` `< 1e-12` conservation & Audusse `Solve2DShallowWaterHLLC` `< 1e-14` Lake-at-Rest), `multigrid v0.2.0`, `weno v0.2.0`, `fmm v0.2.0`, `etdrk4 v0.2.0`, `tucker v0.2.0`, `dg v0.2.0`, and `parareal v0.2.0`.

---

## 4. Complete Manual Volumes & Section Directory

### [Part I — Architectural Laws, Zero-Dependency Boundary & Standalone Primitive Isolation](PART_I_FOUNDATIONS_AND_BOUNDARIES.md)
- **1.1** The Two Hard Project Boundaries (`go1.27.4` stdlib + vanilla HTML/CSS/ESM; zero sibling imports across 301 primitives)
- **1.2** Standalone Primitive Isolation & Provenance-Tracked Native Incorporation
- **1.3** The Inert-Import Law & Explicit Lifecycle Ownership (`Open` vs. `Start` vs. `Shutdown`)
- **1.4** Native Go Interoperability Contracts (`http.Handler`, `context.Context`, `database/sql/driver`, `io/fs.FS`, `net.Conn`)
- **1.5** Cross-Platform AST & Manifest Verification (`rawgo verify-deps`, `rawgo audit`, `scripts/verify_isolation.sh` across 775 Go modules)
- **1.6** Two-Phase Topological Multi-Module Release Engineering (`rawgo release-prepare --mvc-version v1.12.0` — `302` tags)

### [Part II — Composition Spectrum: Standalone Go, `mvc/core`, 8 Domain Packs & Full-Stack `mvc`](PART_II_CORE_MVC_AND_DOMAIN_PACKS.md)
- **2.1** Choosing Your Composition Tier (Standalone Primitives vs. `mvc/core` vs. 8 Domain Packs (`112` / `128` / `132` active primitives) vs. Root `mvc.App` `v1.13.0`)
- **2.2** Inside the 20-Primitive `mvc/core` Kernel & `core.Extension` Contract
- **2.3** Catalog of the 8 Opt-In Domain Packs (`admin` `v0.4.0`, `ai` `18`, `commerce` `23`, `data` `15`, `observability` `3`, `ops` `25`, `protocol` `9`, `scicomp` `22` / `+16` unique)
- **2.4** Expressive Radix Routing, `.Default()` Starter Overrides, Signed URLs & Admission Middleware
- **2.5** Reusable `OperationFunc` Architecture, Typed Changesets, Safe Markdown Mail & Durable Notifications
- **2.6** Crash-Durable `queue` WAL Workers, Incremental `LR(1)` `v0.2.0` & `LSP` `v0.2.0`, and the `rawgo` Inspector CLI (`40+` `--self-test` commands)

### [Part III — Zero-Dependency Browser Runtime (`@rawgo/frontend` `v1.14.0`), Isomorphic Blade, `PrivacyPass`/`DBSC` & PQ RFC 9421, Browser `PRF` Vault & `OPFS` WAL, Resumable `NexosJS` & Heliosphere Live UI](PART_III_ISOMORPHIC_BLADE_LIVE_AND_VANILLA_ESM.md)
- **3.1** Bundler-Free ESM Architecture (`@rawgo/frontend` `v1.14.0` — `51` entrypoints, `38` `#imports` including `privacy_pass_dbsc.js`, `http_sig_content_digest.js`, `admin/index.js`, `prf_stepup_rar.js`, `opfs_wal_sync.js`, `pqc_hybrid.js` & `resumable_transitions.js`; `@rawgo/reactive` `v2.2.0` & CSP-Hashed `<script type="importmap">`)
- **3.2** Unified Server/Browser `IsomorphicBladeEngine`, Server-Only Exclusions & Sanitized CommonMark `@markdown`
- **3.3** Lossless `PortableMoney` & `int64` ↔ `BigInt` Wire Serialization (`> Number.MAX_SAFE_INTEGER`)
- **3.4** The 5-Tier State Precedence Contract (Tiers A–E), Local-First `OPFS` RFC 9162 Merkle WAL (`opfs_wal_sync.js`) & Cross-Tab Profile Isolation
- **3.5** Coherent `rawgo-sdspa` Epoch-Keyed Navigation, Resumable `NexosJS` `v0.2.0` Islands (`nxrs1` HMAC-SHA256, Selective Hydration & W3C View Transitions) & Stream/Tunnel Bypass
- **3.6** Heliosphere `rawgo-live` Server-Authoritative Components, `ActionLedger` Replay, WCAG 2.2 AA `AuditComponentHTML` & Interactive 10-Panel Scientific SVG/Canvas Observatories

### [Part IV — Pure-Go SQLite `v0.16.0`, Minimal `FST` / `SA-IS` / `CSA` `v0.2.0`, Columnar `OLAP`/`Succinct`, Presumed-Abort `2PC`/`3PC`, `Maglev`/`Jump` `Sharding`, `(min,+)` `NetCalc`, `WebRTC`, Lock-Free `Disruptor`/`STM`/`Fountain`, Raft `v0.3.0` & Wasm/WASI Sandboxes](PART_IV_SQLITE_PERSISTENCE_AND_DISTRIBUTED_SYSTEMS.md)
- **4.1** Pure-Go `primitives/sqlite` `v0.16.0` Storage Architecture (`AQE` Adaptive Joins, $\mathbb{Z}$-Bag `IVM` `25.87 µs/op`, Native `PIVOT`/`UNPIVOT`, SQL:2016 `MERGE INTO` + `RETURNING`, Row-Value B-Tree Seeks, `STRICT` Tables, Expression Indexes, `R*-Tree` $k$-NN, `FTS5`, Binary `JSONB`)
- **4.2** Adaptive Query Execution (`AQE` Broadcast Switch & Skew Split), DBSP $\mathbb{Z}$-Bag `IncrementalMaterializedView`, Native `PIVOT`/`UNPIVOT`, Morsel Parallelism (`4.29x`), SQL/PGQ `MATCH`, `DPccp`, Bloom Hash-Joins & Temporal `ASOF JOIN` (`sqlite` `v0.16.0`)
- **4.3** Physical WAL-Frame Streaming (`RGW1`), Binary `Changeset`/`Patchset` (`RGC1`/`RGP1`), `AES-256-GCM` Encryption, Browser `OPFSWALJournal` & `/usr/bin/sqlite3` Interoperability
- **4.4** Minimal Acyclic `FST` (`88.12 ns/op` `0` allocs + Levenshtein), Induced-Sorting `SA-IS` (`70.72 ns/op` `0`-alloc `LCE`) & Elias–Fano `CSA` (`4.46 µs/op` `0`-alloc `Count`), Columnar `OLAP`, `FM-Index`/`Succinct`, `Parquet`/`Roaring`, Watermark `CDC` & `HybridOutboxManager`
- **4.5** Presumed-Abort WAL `2PC`/`3PC` & `WoundWaitLockManager` (`twopc v0.2.0`), `0`-Alloc `Maglev` (`20.67 ns/op`) & `Jump` `Sharding` (`v0.2.0`), `(min,+)` `NetCalc` & `STUN`/`ICE-Lite`/`DCEP` `WebRTC` (`v0.2.0`), Lock-Free `Disruptor`/`STM`/`Fountain`/`Erasure`, Dynamic Consensus (`raft` `v0.3.0`), `CRDT` (`v0.3.0`) & `Vector` (`v0.2.0`)
- **4.6** Deterministic Wasm 1.0 Bytecode Validation, Instant Snapshots & Capability-Quota `wasi_snapshot_preview1` Sandboxes (`wasm` `v0.2.0` & `wasi` `v0.2.0`)
- **4.7** Consistency Matrix, Single-Writer `LOCK` Fencing & Explicit `*UncertainProposalError` / `*UncertainDeliveryError` Semantics

### [Part V — Unlinkable `VOPRF` `PrivacyPass`, `DBSC` & PQ RFC 9421 (`auth` `v0.15.0`), Automated `ACME` / Lexical `WAF` / SLSA PQ `Provenance` / OSCAL `Compliance` (`v0.2.0`), Enclave `Vault`/`Cedar`/`SBOM`, Stochastic `Benders` & Basel III `IRB / LEV30 / LEX / DvP / SA-CVA / SMA / IRRBB / FRTB` Treasury (`ledger` `v0.13.0`)](PART_V_ZERO_TRUST_IDENTITY_TREASURY_AND_RAWX_OPS.md)
- **5.1** Unlinkable `VOPRF` `PrivacyPass`, W3C `DBSC`, PQ-Composite RFC 9421 + RFC 9530, WebAuthn `PRF` & `RAR` PQ-`DPoP` Identity (`primitives/auth` `v0.15.0` & `@rawgo/frontend` `v1.14.0`: `privacy_pass_dbsc.js`, `http_sig_content_digest.js`, `prf_stepup_rar.js`, `pqc_hybrid.js`, `SCIM 2.0`, `GNAP`, `X25519MLKEM768`, OpenID4VCI/VP & FAPI 2.0)
- **5.2** Automated `ACME` (`tls-alpn-01`/`ARI`/`EAB`), Zero-ReDoS Lexical `WAF`, SLSA v1.1 PQ `Provenance`, 4-Framework OSCAL `Compliance`, Enclave `Vault`, Cedar ROBDD Diff, `ZDD`/`CTL` `BDD`, RFC 9162 `SBOM`, FIPS 204/205 `PQC`, `Path-ORAM`, Rényi `DP` & `FROST`/`SPDZ`/`BFV`/`IPA`/`GKR` Custody
- **5.3** Magnanti–Wong Stochastic `Benders` (`v0.2.0`), Cost-Scaling Netting (`mincostflow` `v0.2.0`), L3 Microstructure (`orderbook`, `auction` `v0.2.0`) & Regulated Multi-Currency Treasury (`ledger` `v0.13.0`: Basel III `CRE30–36` `F-IRB`/`A-IRB` Vasicek, `LEV30` Leverage & `LEX10–40` Large Exposures, ISO 20022 `sese.023.001.11`/`sese.025.001.11` 4-Leg Securities `DvP` & `pacs.010.001.05`, `MAR50` `SA-CVA`, `OPE25` `SMA` OpRisk, `camt.053.001.10`, `SRP31` `IRRBB`, `LCR`/`NSFR`, Unified `FRTB` Pillar-1, CLS PvP & UMR SIMM)
- **5.4** Multiprotocol `primitives/unified` `v0.11.0`, `primitives/quic` `v0.3.0`, `(min,+)` `netcalc` `v0.2.0` & `webrtc` `v0.2.0`: Connection Migration, `0-RTT`, WebTransport, STUN/ICE-Lite/DCEP DataChannels, PBOO Tandem Bounds & Tail-Tolerant Hedging
- **5.5** Multi-Region Fleet Operations (`deploy` `v0.6.0`, `acme` `v0.2.0`, `provenance` `v0.2.0`, `compliance` `v0.2.0` & `sbom` `v0.2.0`): Failure-Domain Anti-Affinity, Ed25519 Fencing Leases, SLSA Hermetic Gates, OSCAL Drift Detection & OpenVEX Rollouts

### [Part VI — Freudenthal Suspension & Cup-Product Cohomology Rings, Knuth–Bendix Completion, Process Mining, HKM `SDP`, Restarted `PDHG`, 2D MUSCL-HLLC Euler & Audusse `SWE`, Hopf/Spectral HoTT, `AMG`, `WENO-Z` & Tensor-Train PDEs](PART_VI_PHILOSOPHICAL_QUANTITATIVE_AND_SCICOMP_FRONTIERS.md)
- **6.1** Constructive MLTT, Cubical Univalence, Cohesive/Directed/Pushout/Hopf HoTT & Freudenthal Suspension / $K(G,n)$ / Alexander–Whitney Cup-Product Ring $H^*(X;\mathbb{Z})$ (`gentzen` `v0.10.0`), Knuth–Bendix (`v0.2.0`), Lattice `E-Graphs` (`v0.3.0`), `ZDD`/`CTL` `BDD` & Heyting Lattices
- **6.2** Knuth–Bendix `LPO`/`KBO` & Unfailing Completion (`knuthbendix` `v0.2.0`), `2WL`+`DRAT` `CDCL` (`v0.2.0`), Faugère $F_4$ `Gröbner` (`v0.2.0`), Stratified Magic-Sets `Datalog` (`v0.2.0`), `PDEL` (`kripke` `v0.5.0`), Nelson–Oppen `QF_AUFLRA` (`smt` `v0.3.0`) & `MCP` `2025-06-18`
- **6.3** Continuous-Time & Rough-Path Quant (`sde` `v0.4.0`), HKM `SDP` & Correlation Repair (`sdp` `v0.2.0`), Restarted `PDHG` (`pdhg` `v0.2.0`), Moment–SOS (`mehrotra` `v0.4.0`), OT/Sheaves & 2D/3D Simplicial DEC Hodge (`fem` `v0.3.0`)
- **6.4** The Exact Monetary Boundary: Directional-Ceiling `math/big.Rat` $\to$ `int64` Minor-Unit Holds & Conservation-Exact Execution Slicing
- **6.5** Girard `ILL` Quarantine Sagas, Leemans Inductive Miner & $A^*$ Trace Alignment (`processmine` `v0.2.0`), Karp–Miller / Siphon-Trap Atomic PvP (`petri` `v0.2.0`), Timed Automata `ExtraLUPlus`, Octagons, Büchi Lassos, IC3/PDR & HotStuff Safety
- **6.6** 2D MUSCL–Hancock HLLC Euler & Audusse Well-Balanced Shallow-Water (`fvm` `v0.2.0`), Restarted `PDHG` (`v0.2.0`), HKM `SDP` (`v0.2.0`), Ruge–Stüben `AMG` (`multigrid` `v0.2.0`), Borges `WENO-Z` (`weno` `v0.2.0`), 3D `FMM`, `ETDRK4`, 6D/10D `TT-ALS`, Nodal `DG` & `MGRIT`
- **6.7–6.11** Frontier Waves IV–VIII (`mvc/v1.4.0` → `mvc/v1.9.0`)
- **6.12** Frontier Wave IX (`mvc/v1.13.0`): Freudenthal Suspension & Cup-Product Ring $H^*(\mathbb{C}P^2;\mathbb{Z})$, Knuth–Bendix Completion, Inductive/$A^*$ Process Mining, HKM `SDP`, Restarted `PDHG` (`30,070x` tighter KKT) & 2D MUSCL-HLLC Euler / Audusse Well-Balanced `SWE`
- **6.13** Flagship 10-Panel Observatory (`examples/epistemic-quant-lab` Panel X + `POST /api/lab/frontier-v1120`) & Honest Scope Disclosures

---

## 5. Cross-Links to Canonical Engineering Ledgers & Runbooks

| Document | Purpose |
| :--- | :--- |
| **[Engineering Progress Record & Capability Ledger](../PROGRESS_RECORD.md)** | Chronological engineering ledger, full **775-module** inventory, architectural decisions, matched benchmarks, and release provenance through `mvc/v1.13.0` & `@rawgo/frontend@1.14.0`. |
| **[System & MVC Upgrade Guide](../SYSTEM_AND_MVC_UPGRADE_GUIDE.md)** | Capability ownership matrix across Outcomes 1–54, quiescent `-count=3` benchmark medians, migration notes, and explicit scope boundaries. |
| **[Architecture & Module Boundaries](../ARCHITECTURE.md)** | Concise specification of layer separation, distributed consistency semantics, file-lock scope, and module resolution rules. |
| **[Verification & Qualification Guide](../VERIFICATION.md)** | Reproducible canonical pure-Go (`CGO_ENABLED=0`) vs. supplemental (`-race` CGo, `node` ESM, Linux `cgroupv2`) verification suites. |
| **[Multiprotocol Bridge & Runtime Report](../MULTIPROTOCOL_BRIDGE_AND_RUNTIME_REPORT.md)** | Polyglot FastCGI v1 / `RBG1` bridge (`primitives/bridge`), ACME TLS (`primitives/acme` `v0.2.0`), and `examples/rawgo-runtime`. |
| **[RawX Infrastructure Report](../RAWX_INFRASTRUCTURE_REPORT.md) & [Operator Runbook](../RAWX_OPERATOR_RUNBOOK.md)** | Non-web infrastructure supervision (`rawx-ops`, `rawx-forge`, `rawx-cloud`, `rawx-console`). |
