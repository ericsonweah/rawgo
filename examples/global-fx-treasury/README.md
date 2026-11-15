# Global FX Treasury & Atomic PvP Clearing Showcase (`examples/global-fx-treasury`)

Flagship 100% zero-third-party-dependency full-stack quantitative & distributed application built on `github.com/ericsonweah/rawgo/mvc` (`v1.7.0`) and RawGo's standalone primitives (`CGO_ENABLED=0`, Go `1.27.4` standard library + vanilla ES modules + WebCrypto + `@rawgo/frontend@1.11.0`).

## Capabilities Demonstrated End-to-End

1. **Isomorphic Unified Blade & Server-Driven Live Desk (`primitives/view` + `primitives/live` + `primitives/sdspa` + `@rawgo/frontend@1.11.0`)**:
   - Shared Blade templates ([blotter.blade.html](resources/views/treasury/blotter.blade.html) and [fx-ticket.blade.html](resources/views/components/fx-ticket.blade.html)) rendered identically in Go (`view.Engine`) and JavaScript (`IsomorphicBladeEngine`) with `@markdown`, null-safe chains (`$desk->chiefDealer?->name ?? ...`), `<x-fx-ticket>` components, and lossless `int64` + `PortableMoney` (`USD`, `EUR`, `GBP`, `JPY` `0`-decimal minor units) hydration.
   - Server-authoritative `FXBlotterLiveComponent` (`rawgo-live`) + `rawgo-sdspa` epoch-scoped navigation.
2. **Post-Quantum Composite Zero-Trust Identity, Recursive Path-ORAM, Rényi DP + `SCIM 2.0` / OpenID `SSF / RISC` / `GNAP` / `FAPI 2.0` (`primitives/auth` `v0.13.0` + `primitives/pqc` `v0.2.0` + `primitives/oram` `v0.2.0` + `primitives/privacy` `v0.2.0`)**:
   - **Composite Hybrid Post-Quantum JWT (`MLDSA65-Ed25519`), `PQ-DPoP` & RFC 9180 X-Wing `MLKEM768X25519` HPKE Envelopes (`auth v0.13.0` + `pqc v0.2.0`)**: Deterministically derives `DeriveCompositePQKeyPair` (`FIPS 204 ML-DSA-65 || Ed25519`), signs and verifies `SignCompositePQJWT` / `VerifyCompositePQJWT` bound via `cnf.jkt` to a `CreatePQDPoPProof` / `VerifyPQDPoPProof` (`pq-dpop+jwt`), seals/opens the token inside an RFC 9180 `MLKEM768X25519` HPKE envelope (`SealHPKETokenEnvelope` / `OpenHPKETokenEnvelope`), and verifies `ML-DSA-65` risk-committee attestations while rejecting classical-only and PQ-only signature forgeries.
   - **Recursive `PathORAM` Confidential Counterparty Limit Vault & Rényi Differential Privacy (`oram v0.2.0` + `privacy v0.2.0`)**: Stores G10 counterparty exposure limits in a 3-level `RecursivePathORAM` (`O(1)` client position map, `0` server-side plaintext leaks, active AEAD tamper rejection) and tracks dealer blotter privacy budget across Gaussian compositions via `RDPAccountant` (`(ε, δ)`-DP).
   - **RFC 7643/7644 `SCIM 2.0` + OpenID `SSF / RISC` Continuous Access Evaluation + RFC 9635 `GNAP` + `X25519MLKEM768` + `FAPI 2.0`**: `/scim/v2/Users` & `/scim/v2/Groups` (`If-Match` `ETag`, `PatchOp` -> RFC 8417 `secevent+jwt` `session-revoked` via `/ssf/poll` & `/ssf/events` -> immediate `401` on `GET /api/treasury/dealer/session`), `/gnap/*`, `pqh1...` tokens, `JWS-in-JWE` `/oauth/par` (`JAR`/`RAR`/`DPoP`), RFC 9470 Step-Up, ISO 18013-5 `mso_mdoc`, RFC 9421 HTTP Signatures, and `dc+sd-jwt`.
3. **Basel III `SRP31` `IRRBB`, `BCP40` `LCR`, `NSF30` `NSFR`, ISO 20022 `pacs.009.001.10` `COVE`, Unified Pillar-1 (`FRTB SBM + DRC + RRAO`) & CLS Atomic PvP (`primitives/ledger` `v0.11.0`)**:
   - **Basel III `SRP31` `IRRBB`, `BCP40` `LCR`, `NSF30` `NSFR` & ISO 20022 `pacs.009.001.10` Cover Settlement (`v1.7.0`)**: Evaluates `ComputeIRRBBStandardized` across multi-bucket `USD`/`EUR` repricing cashflows and all 6 BCBS rate shocks (`ΔEVE`, `ΔNII`, binding scenario, and 15% Tier-1 supervisory outlier check), `ComputeBaselLCR` (`>= 100%` HQLA coverage with Level 2A/2B caps and 75% inflow cap), `ComputeBaselNSFR` (`>= 100%` ASF/RSF ratio), and idempotent double-entry `pacs.009.001.10` `COVE` FI cover transfer settlement (`BuildPacs009V10FITransfer` -> `MarshalPacs009V10XML` -> `ParsePacs009V10XML` -> `SettlePacs009V10FITransfer`).
   - **Unified Pillar-1 (`MAR21` `FRTB-SBM` + `MAR22` `DRC` + `MAR23` `RRAO`), `camt.054.001.08`, BCBS 248 Intraday Ladder, `pacs.004.001.09`, `SA-CCR`/`BA-CVA`, `camt.052` Sweeps, UMR SIMM, `camt.056`/`029` Recalls, Multilateral Netting, ISDA CSA VM & CLS Atomic PvP** proving **zero Herstatt risk**.
4. **Institutional L3 Limit Order Book & Frequent Batch / Sovereign Treasury / VCG Auctions (`primitives/orderbook` `v0.2.0` + `primitives/auction` `v0.2.0`)**:
   - **L3 CLOB (`NewL3OrderBook("EUR/USD")`)**: Exercises FIFO `Iceberg` peak replenishment (`visible=250k`, `hidden=750k`), `STPCancelOldest` self-trade prevention, queue-priority-preserving `ModifyOrder` downsizings, `ComputeL3Microstructure` (size-weighted microprice + multi-level Cont-Kukanov-Stoikov OFI), and `VWAPExecutionSweep`.
   - **Batch & Sovereign Auctions (`auction v0.2.0`)**: Executes `ClearFrequentBatchAuction` (uniform clearing price + deterministic pro-rata tie-breaking), `ClearMultiUnitTreasuryAuction` (Uniform/Dutch single-price vs Discriminatory multiple-price with 35% per-dealer cap trimming), and `VerifyVCGProperties` dominant-strategy truthfulness verification.
5. **Columnar Lakehouse, `DPccp` Optimizer, Vectorized Temporal `ASOF JOIN`, `Roaring64` & `LRC` Cold WAL (`primitives/sqlite` `v0.14.0` + `primitives/parquet` `v0.2.0` + `primitives/roaring` `v0.2.0` + `primitives/erasure` `v0.2.0`)**:
   - **Pure-Go SQLite `v0.14.0`**: Executes `PlanJoinOrderDP` (`DPccp` connected-subgraph enumeration), `ExecuteVectorizedBloomHashJoin` (cache-line blocked Bloom pre-filter), and SQL `ASOF JOIN` aligning FX spot trades to latest pre-trade L1 quotes (cross-checked against `ExecuteVectorizedAsofJoin`), alongside vectorized group-by/hash-join, window `EXCLUDE`, composite row-value seeks, `STRICT` tables, expression indexes, `RGW1` WAL streaming, `R*-Tree` `k-NN`, `JSONB`, and `FTS5` while maintaining `/usr/bin/sqlite3` `PRAGMA integrity_check == "ok"`.
   - **Columnar Parquet `v0.2.0`, `Roaring64` `v0.2.0` & `LRC` Erasure `v0.2.0`**: Archives FX tick row groups via `ColumnarTableWriter` / `ColumnarTableScanner` with `SplitBlockBloomFilter` + zone-map pruning and column projection; indexes 64-bit settlement IDs in `Roaring64Bitmap` (`AndCardinality`, `OrCardinality`, `JaccardIndex`); and seals cold WAL stripes in `NewLRCCodec(6, 2, 2)` with `RepairSingleShardLocal` (`3`-peer local repair) and `ScrubAndLocateCorruptedShard` silent bit-rot recovery.
6. **RFC 9591 `(3, 5)` `FROST` Threshold Custody, Maliciously-Secure `SPDZ` + `ECDH-PSI` & `ZKP` Solvency (`primitives/dkg` `v0.2.0` + `primitives/mpc` `v0.2.0` + `primitives/zkp` `v0.2.0`)**:
   - Certifies 3-of-5 `FROST` Schnorr custodian quorums with proactive share refresh, `SPDZ` MAC-verified 4-desk net exposure + `ECDH-PSI` UETR matching, and `48`-bit `BN254` Pedersen + Sumcheck/GKR Proof-of-Solvency.
7. **Single-Port Multiprotocol Unified Server `v0.11.0`, `POST /api/treasury/v170-unification` Parity & Outbound Hedging (`primitives/unified` `v0.11.0` + `primitives/deploy` `v0.6.0`)**:
   - Exposes bit-exact `standalone ⇄ mvc` JSON reports on `POST /api/treasury/v170-unification` (`GET /treasury/v170-unification`, `/treasury/summary`), WebSocket (`treasury.v170_unification`), `"FXTK"` TCP (`FXTK QUOTES`, `FXTK NETTING`, `FXTK UMR`, `FXTK CAPITAL`, `FXTK FRTB`, `FXTK PIL1`, `FXTK V170`), and `"FXUDP:"` UDP heartbeats.

## Commands

```sh
# Self-contained verification & quantitative blotter summary (exits 0):
CGO_ENABLED=0 go run . --demo

# Export an Ed25519-signed production deployment bundle (systemd + launchd + backup timer):
CGO_ENABLED=0 go run . --export-ops-bundle /tmp/fx-treasury-ops

# Run full interactive HTTP + Live WS + TCP ("FXTK") + UDP unified server:
CGO_ENABLED=0 go run . --addr 127.0.0.1:8097

# Run canonical pure-Go & race-detector test suites:
CGO_ENABLED=0 go test -count=1 ./...
CGO_ENABLED=1 go test -race -count=1 ./...
```
