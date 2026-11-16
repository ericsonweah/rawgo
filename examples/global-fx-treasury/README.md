# Global FX Treasury & Atomic PvP/DvP Clearing Showcase (`examples/global-fx-treasury`)

Flagship 100% zero-third-party-dependency full-stack quantitative & distributed application built on `github.com/ericsonweah/rawgo/mvc` (`v1.12.0`) and RawGo's standalone primitives (`CGO_ENABLED=0`, Go standard library + vanilla ES modules + WebCrypto + `@rawgo/frontend`).

## Capabilities Demonstrated End-to-End

1. **Grand Unification V (`v1.12.0`) Multi-Transport Sovereign Treasury Engine ([standalone/v1120_treasury_unification.go](standalone/v1120_treasury_unification.go))**:
   - **SQLite `v0.16.0` Adaptive Query Execution (`AQE`) + $\mathbb{Z}$-Bag Incremental View Maintenance (`IVM`) + SQL `PIVOT` / `UNPIVOT` (`primitives/sqlite` `v0.16.0`)**: Executes `ExecuteAdaptiveJoinPlan` verifying runtime `SortMergeJoin -> BroadcastHashJoin` conversion on selective institutional quotes and `PartitionedHashJoin -> SkewSplitPartitionedHashJoin` heavy-hitter mitigation on Zipf-skewed `EUR/USD` trade streams; maintains `CreateIncrementalView` + `ApplyIVMDelta` (`+1` trade arrival & `-1` extremum retraction with automatic `MAX` fallback) with exact SQL parity; runs native SQL `PIVOT` / `UNPIVOT` across a 5-currency $\times$ 4-quarter sovereign exposure matrix; and verifies B-Tree `IntegrityCheck() == ["ok"]`.
   - **Compiled Fuzzy Lexicon + Enhanced Suffix Array + Compressed Self-Index (`primitives/fst` `v0.2.0` + `primitives/sais` `v0.2.0` + `primitives/csa` `v0.2.0`)**: Compiles sovereign counterparty BIC/LEI directories via `BuildCompiledFST` / `LoadCompiledFST` and `SearchFuzzyFST` ($k=1$ Levenshtein & Damerau-OSA transposition lookup); analyzes ISO 20022 `sese.023`/`sese.025`/`pacs.010` XML corpora with `BuildEnhancedSuffixArray` ($O(1)$ `LCE`, supermaximal XML motifs, and `InvertBWT`); and indexes audit logs with `BuildSelfIndexCSA` (`Count`/`Locate`/`Extract` without storing uncompressed text).
   - **Magnanti–Wong Stochastic Collateral + Basel III `CRE30–36` IRB & `LEV30`/`LEX10–40` + ISO 20022 `sese.023`/`sese.025` DvP & `pacs.010` (`primitives/benders` `v0.2.0` + `primitives/ledger` `v0.13.0`)**: Pre-positions 5-currency G10 HQLA cash and committed liquidity lines via `OptimizeStochasticCollateralAllocation` (`UseMagnantiWong: true`, `ExtensiveFormVerified == true`); evaluates `ComputeBaselIRBCreditRWA` (`F-IRB` & `A-IRB` Vasicek ASRF credit RWA, CET1 EL shortfall deduction, and Tier-2 `0.6%` RWA excess cap) and `ComputeBaselLeverageAndLargeExposures` (`LEV30` G-SIB Leverage Ratio + `LEX10–40` connected-counterparty `25%`/`15%` G-SIB concentration limits with CRM guarantee substitution); and settles atomic ISO 20022 `sese.023.001.11` $\to$ `sese.025.001.11` Delivery-versus-Payment (`SettleSecuritiesDvPSese023`, rolling back securities shortfall with zero principal leak) alongside `EncodeISO20022Pacs010` / `ParseISO20022Pacs010` CCP direct debit margin collection.
   - **Zero-Trust PQ Auth, PKI, WAF, SLSA v1.1 Provenance, OSCAL Compliance & Sharded 2PC + PBOO SLA (`primitives/auth` `v0.15.0` + `primitives/acme` `v0.2.0` + `primitives/waf` `v0.2.0` + `primitives/provenance` `v0.2.0` + `primitives/compliance` `v0.2.0` + `primitives/sharding` `v0.2.0` + `primitives/twopc` `v0.2.0` + `primitives/netcalc` `v0.2.0`)**: Exercises RFC 9497 `VOPRF` unlinkable `PrivacyPass` tokens (blocking double-spend), W3C `DBSC` hardware-bound session refresh, and PQ-Composite `MLDSA65-Ed25519` RFC 9421 HTTP Message Signatures with RFC 9530 `Content-Digest`; validates `acme` `tls-alpn-01` + RFC 8738 IPv6 SAN + `ARI` renewal windows; blocks lexical SQLi/XSS attacks via zero-ReDoS `waf`; verifies hybrid `ML-DSA-65 + Ed25519` SLSA v1.1 DSSE provenance & `LineageDAG` L3 policy; seals a 4-framework (`SOC2`, `ISO27001`, `PCI-DSS v4.0`, `NIST 800-53r5`) OSCAL Merkle evidence bundle; and routes cross-shard settlement across weighted `Maglev` + live `ShardSplitOrchestrator` + Presumed-Abort `DurableCoordinator` 2PC (`1` forced WAL write + `1PC` fast path + crash recovery) within `AnalyzeTandemNetworkPBOO` deterministic min-plus wire-latency SLA bounds.
2. **Prior Flagship Increments Preserved (`v1.4.0`..`v1.8.0`)**:
   - Grand Unification IV (`v1.8.0`, [standalone/v180_treasury_unification.go](standalone/v180_treasury_unification.go)): Basel III `MAR50 SA-CVA` + `OPE25 SMA` + Goldberg-Tarjan Multilateral Netting + `camt.053.001.10`; SQLite `v0.15.0` `MERGE INTO` + Morsel Parallel Agg + SQL/PGQ `MATCH` + `OLAP` Cube/Sketches + `FM-Index`/`Succinct`; HSM Transit Vault + Symbolic Cedar ABAC Diff + RFC 9162 Transparency Log + WebAuthn PRF / RAR-DPoP / CAEP / Selective Merkle; and `DiamondPipeline` + TL2 `STM` + Systematic Raptor Fountain Replication.
   - Grand Unification III (`v1.7.0`, [standalone/v170_treasury_unification.go](standalone/v170_treasury_unification.go)) & `v1.4.0`..`v1.6.0`: Basel III `SRP31` `IRRBB`, `BCP40` `LCR`, `NSF30` `NSFR`, `pacs.009.001.10` `COVE`, Unified Pillar-1 (`FRTB-SBM` + `DRC` + `RRAO`), `camt.054.001.08`, BCBS 248 Intraday Ladder, `pacs.004.001.09`, `SA-CCR`/`BA-CVA`, `camt.052` Sweeps, UMR SIMM, `camt.056`/`029` Recalls, ISDA CSA VM, CLS Atomic PvP (**zero Herstatt risk**), L3 CLOB + FBA/UST/VCG Auctions, Parquet `SBBF` + `Roaring64` + `LRC` WAL, Recursive `PathORAM` + Rényi DP, `(3, 5)` `FROST`, `SPDZ`/`ECDH-PSI`, and `ZKP` Proof-of-Solvency.
   - Isomorphic Unified Blade & Server-Driven Live Desk ([blotter.blade.html](resources/views/treasury/blotter.blade.html) and [fx-ticket.blade.html](resources/views/components/fx-ticket.blade.html)).
3. **Single-Port Multiprotocol Exposure & Bit-Exact `standalone ⇄ mvc` Parity**:
   - Exposes bit-exact `standalone ⇄ mvc` JSON reports across **HTTP** `GET` & `POST /api/treasury/v1120-unification` (plus `/api/treasury/v180-unification`, `/api/treasury/v170-unification`, `/treasury/summary`), **WebSocket** (`/ws/treasury` & `/ws`: `treasury.v1120_unification`, `treasury.v180_unification`, `treasury.v170_unification`, `treasury.summary`, etc.), **`"FXTK"` TCP** (`FXTK QUOTES`, `FXTK NETTING`, `FXTK UMR`, `FXTK CAPITAL`, `FXTK FRTB`, `FXTK PIL1`, `FXTK V170`, `FXTK V180`, **`FXTK V1120`**) in both standalone and `mvc.App` modes, and **`"FXUDP:"` UDP** heartbeats.

## Commands

```sh
# Self-contained verification & quantitative blotter summary (exits 0):
CGO_ENABLED=0 go run . --demo

# Export an Ed25519-signed production deployment bundle (systemd + launchd + backup timer):
CGO_ENABLED=0 go run . --export-ops-bundle /tmp/fx-treasury-ops

# Run full interactive HTTP + Live WS (/ws/treasury & /ws) + TCP ("FXTK") unified server (mvc or standalone):
CGO_ENABLED=0 go run . --addr 127.0.0.1:8097
CGO_ENABLED=0 go run . --mode standalone --addr 127.0.0.1:8097

# Run canonical pure-Go & race-detector test suites:
CGO_ENABLED=0 go test -count=1 ./standalone/...
CGO_ENABLED=0 go test -count=1 ./...
CGO_ENABLED=1 go test -race -count=1 ./...
```
