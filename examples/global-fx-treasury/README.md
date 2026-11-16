# Global FX Treasury & Atomic PvP Clearing Showcase (`examples/global-fx-treasury`)

Flagship 100% zero-third-party-dependency full-stack quantitative & distributed application built on `github.com/ericsonweah/rawgo/mvc` (`v1.8.0`) and RawGo's standalone primitives (`CGO_ENABLED=0`, Go `1.27.4` standard library + vanilla ES modules + WebCrypto + `@rawgo/frontend@1.13.0`).

## Capabilities Demonstrated End-to-End

1. **Grand Unification IV (`v1.8.0`) Institutional FX Treasury Engine ([standalone/v180_treasury_unification.go](standalone/v180_treasury_unification.go))**:
   - **Basel III `MAR50 SA-CVA` + `OPE25 SMA` + Goldberg-Tarjan Multilateral Netting + ISO 20022 `camt.053.001.10` (`primitives/ledger` `v0.12.0` + `primitives/mincostflow` `v0.2.0`)**: Computes multi-bucket FX + IR + Credit counterparty `ComputeBaselSACVA` (delta + vega + single-name/index CVA hedges) and `ComputeBaselSMAOpRisk` (`BI`, `BIC`, `LC`, `ILM`, `ORCMinor`); compresses multilateral G10 FX settlement obligations via `OptimizeMultilateralNettingFlow` & `SolveCostScalingCirculation` (`ComplementarySlacknessVerified == true`); and emits, parses, and three-way reconciles ISO 20022 `camt.053.001.10` end-of-day bank-to-customer statements (`Balanced == true`, `Unmatched == 0`) against double-entry ledger postings and CRC32C journal frames.
   - **SQLite `v0.15.0` `MERGE INTO` + Morsel Parallel Agg + SQL/PGQ `MATCH` + `OLAP` Cube/Sketches + `FM-Index`/`Succinct` Audit (`primitives/sqlite` `v0.15.0` + `primitives/olap` `v0.2.0` + `primitives/fmindex` `v0.2.0` + `primitives/succinct` `v0.2.0`)**: Executes native SQL:2016 `MERGE INTO` (`WHEN MATCHED`, `WHEN NOT MATCHED`, `WHEN NOT MATCHED BY SOURCE`) upserting/retiring intraday FX positions, `ExecuteMorselParallelScanAgg` (`ParityVerified == true`), and `ExecuteGraphPathMatch` finding lowest-fee (`6 bps`) / widest-capacity (`$105M`) correspondent settlement paths; builds `olap.BuildDataCube` (`CubeRollup` & `CubeFull`), `NewHLLSketch` + `NewDDSketch`, and `FilterVectorBatchLateMaterialized`; and indexes the serialized `camt.053.001.10` XML statement with `BuildWaveletFMIndex`, `BuildBidirectionalFMIndex`, `NewCompactRankSelect`, `BuildSuccinctRMQ`, and `BuildLOUDSNavigator`.
   - **HSM Transit Vault + Symbolic Cedar ABAC Diff + RFC 9162 Transparency Log + WebAuthn PRF / RAR-DPoP / CAEP / Selective Merkle (`primitives/vault` `v0.2.0` + `primitives/policy` `v0.2.0` + `primitives/sbom` `v0.2.0` + `primitives/auth` `v0.14.0`)**: Encrypts, rotates, and rewraps settlement instructions via `vault.NewTransitEngine` (`EncryptConvergent`, `RotateTransitKey`, `RewrapCiphertext`, `SignTransitDualPQ` `ML-DSA-65 + Ed25519`) + `NewLeaseTreeManager`; evaluates trader wire limits with `EvaluateCedar` and proves zero unintended privilege escalation via `DiffCedarPoliciesSymbolic`; records statement digests in RFC 9162 `sbom.NewTransparencyLog` (`ProveInclusion` / `ProveConsistency`) + `EvaluateVEXReleaseGate`; and executes WebAuthn Level 3 PRF DEK wrap/rotate/unwrap, `IssueRARBoundPQToken` + `CreateRARBoundPQDPoPProof` + `VerifyRARBoundPQTransaction`, `EvaluateRFC9470StepUpPolicy`, `CAEPStreamEngine`, and `IssueSelectiveMerkleCredential` / `VerifySelectiveMerklePresentation`.
   - **Mechanical-Sympathy `DiamondPipeline` + TL2 `STM` + Systematic Raptor Fountain Replication (`primitives/disruptor` `v0.2.0` + `primitives/stm` `v0.2.0` + `primitives/fountain` `v0.2.0`)**: Fans out settlement events through `disruptor.NewDiamondPipeline` (parallel journal + replication stages feeding business commit barrier with `0` ordering violations), guards multi-currency Nostro balances with `stm.NewTMap` + `stm.AlwaysInvariant`, and replicates settlement blocks across `fountain.NewSystematicRaptorCodec` over `GF(256)` recovering 100% of `K` source symbols under `50%` packet erasure.
2. **Isomorphic Unified Blade & Server-Driven Live Desk (`primitives/view` + `primitives/live` + `primitives/sdspa` + `@rawgo/frontend@1.13.0`)**:
   - Shared Blade templates ([blotter.blade.html](resources/views/treasury/blotter.blade.html) and [fx-ticket.blade.html](resources/views/components/fx-ticket.blade.html)) rendered identically in Go (`view.Engine`) and JavaScript (`IsomorphicBladeEngine`) with `@markdown`, null-safe chains, `<x-fx-ticket>` components, and lossless `int64` + `PortableMoney` (`USD`, `EUR`, `GBP`, `JPY` `0`-decimal minor units) hydration.
3. **Prior Flagship Increments Preserved (`v1.4.0`..`v1.7.0`)**:
   - Basel III `SRP31` `IRRBB`, `BCP40` `LCR`, `NSF30` `NSFR`, ISO 20022 `pacs.009.001.10` `COVE`, Unified Pillar-1 (`MAR21` `FRTB-SBM` + `MAR22` `DRC` + `MAR23` `RRAO`), `camt.054.001.08`, BCBS 248 Intraday Ladder, `pacs.004.001.09`, `SA-CCR`/`BA-CVA`, `camt.052` Sweeps, UMR SIMM, `camt.056`/`029` Recalls, ISDA CSA VM, and CLS Atomic PvP proving **zero Herstatt risk**.
   - Institutional L3 CLOB (`Iceberg`, `STP`, microprice/OFI, VWAP) + Frequent Batch / Sovereign Treasury / VCG Auctions; SQLite `DPccp` + `ASOF JOIN` + Columnar Parquet `SplitBlockBloomFilter` + `Roaring64` + `LRC` cold WAL; Composite PQ JWT/DPoP/HPKE + Recursive `PathORAM` + Rényi DP + `SCIM 2.0` + OpenID `SSF/RISC` + `GNAP` + `FAPI 2.0`; and `(3, 5)` `FROST` + `SPDZ`/`ECDH-PSI` + `ZKP` Proof-of-Solvency.
4. **Single-Port Multiprotocol Exposure & Bit-Exact `standalone ⇄ mvc` Parity**:
   - Exposes bit-exact `standalone ⇄ mvc` JSON reports across `GET` & `POST /api/treasury/v180-unification` (and `/api/treasury/v170-unification`, `/treasury/summary`), WebSocket `/ws/treasury` (`treasury.v180_unification`, `treasury.v170_unification`, `treasury.summary`, etc.), `"FXTK"` TCP (`FXTK QUOTES`, `FXTK NETTING`, `FXTK UMR`, `FXTK CAPITAL`, `FXTK FRTB`, `FXTK PIL1`, `FXTK V170`, `FXTK V180`), and `"FXUDP:"` UDP heartbeats.

## Commands

```sh
# Self-contained verification & quantitative blotter summary (exits 0):
CGO_ENABLED=0 go run . --demo

# Export an Ed25519-signed production deployment bundle (systemd + launchd + backup timer):
CGO_ENABLED=0 go run . --export-ops-bundle /tmp/fx-treasury-ops

# Run full interactive HTTP + Live WS (/ws/treasury) + TCP ("FXTK") + UDP unified server:
CGO_ENABLED=0 go run . --addr 127.0.0.1:8097

# Run canonical pure-Go & race-detector test suites:
CGO_ENABLED=0 go test -count=1 ./standalone/...
CGO_ENABLED=0 go test -count=1 ./...
CGO_ENABLED=1 go test -race -count=1 ./...
```
