# Global FX Treasury & Atomic PvP Clearing Showcase (`examples/global-fx-treasury`)

Flagship 100% zero-third-party-dependency full-stack quantitative & distributed application built on `github.com/ericsonweah/rawgo/mvc` (`v1.6.0`) and RawGo's standalone primitives (`CGO_ENABLED=0`, Go `1.27.4` standard library + vanilla ES modules + WebCrypto + `@rawgo/frontend@1.11.0`).

## Capabilities Demonstrated End-to-End

1. **Isomorphic Unified Blade & Server-Driven Live Desk (`primitives/view` + `primitives/live` + `primitives/sdspa` + `@rawgo/frontend@1.11.0`)**:
   - Shared Blade templates (`resources/views/treasury/blotter.blade.html` and `resources/views/components/fx-ticket.blade.html`) rendered identically in Go (`view.Engine`) and JavaScript (`IsomorphicBladeEngine`) with `@markdown`, null-safe chains (`$desk->chiefDealer?->name ?? ...`), `<x-fx-ticket>` components, and lossless `int64` + `PortableMoney` (`USD`, `EUR`, `GBP`, `JPY` `0`-decimal minor units) hydration.
   - Server-authoritative `FXBlotterLiveComponent` (`rawgo-live`) + `rawgo-sdspa` epoch-scoped navigation.
2. **RFC 7643/7644 `SCIM 2.0` + OpenID `SSF / RISC` Continuous Access Evaluation + RFC 9635 `GNAP` + NIST FIPS 203 `X25519MLKEM768` Post-Quantum Hybrid + FAPI 2.0 (`primitives/auth` `v0.12.0`)**:
   - **RFC 7643/7644 `SCIM 2.0` Enterprise Provisioning & OpenID `SSF / RISC` Continuous Access Evaluation (`SCIMServer` + `SSFStreamServer`)**: Treasury dealers (`elena.vance`, `G10-FX-Treasury-Dealers`) are provisioned via `/scim/v2/Users` and `/scim/v2/Groups` with weak SHA-256 `ETag` (`If-Match` -> `412 Precondition Failed`) concurrency and recursive-descent RFC 7644 filter evaluation. Applying an atomic RFC 7644 `PatchOp` (`replace` `active: false`) automatically emits a signed RFC 8417 `secevent+jwt` (`session-revoked` + `account-disabled`, zero `exp` claim) via `/ssf/poll` & `/ssf/events`, updating `CAEPStateCache` and immediately denying active dealer sessions on `GET /api/treasury/dealer/session` with `401 Unauthorized` (`caep_session_revoked`).
   - **RFC 9635 Grant Negotiation and Authorization Protocol (`GNAPServer`)** (`/gnap/tx`, `/gnap/continue/:id`, `/gnap/token/rotate`, `/gnap/token/revoke`, `/gnap/introspect`) enforcing key-bound `Detached-JWS` / `httpsig` client proofs and fine-grained `AccessRight` authorization on `GET /api/treasury/gnap/frtb-attestation`.
   - **Post-Quantum Hybrid Key Encapsulation (`X25519MLKEM768`)** (`GenerateX25519MLKEM768KeyPair`, `SealHybridPQEnvelope` / `OpenHybridPQEnvelope`, and `IssuePQHybridConfidentialToken` / `VerifyPQHybridConfidentialToken` combining Go `crypto/mlkem` ML-KEM-768 + `crypto/ecdh` X25519 + HKDF-SHA256 + AES-256-GCM in `pqh1...` compact wire tokens).
   - **FAPI 2.0 + OpenID4VCI/VP + `mso_mdoc` + RFC 9470 Step-Up + RFC 9421**: `ES256` `JWS-in-JWE` Request Objects pushed to `/oauth/par` with `DPoP` (`cnf.jkt`) and `fx_pvp_settlement` `RAR`, RFC 9470 Step-Up (`POST /api/treasury/umr/authorize-release`), ISO/IEC 18013-5 `mso_mdoc` (`GET /api/treasury/dealer-mdoc`), RFC 9421 HTTP Message Signatures (`POST /api/treasury/signed-order`), and `dc+sd-jwt` (`GET /api/treasury/dealer-standing`).
3. **Unified Basel III Pillar-1 Capital (`FRTB SBM + DRC + RRAO`), ISO 20022 `camt.054.001.08` & BCBS 248 Intraday Liquidity Ladder, `pacs.004.001.09`, `SA-CCR`/`BA-CVA`, UMR SIMM & Atomic PvP (`primitives/ledger` `v0.10.0`)**:
   - **Unified Basel III Pillar-1 Market-Risk Capital (`ComputeFRTBPillar1Capital`)**: Combines `MAR21` `FRTB-SBM` (`FX`, `GIRR`, `CSR` Delta/Vega/Curvature over 30-digit `math/big` arithmetic) with `MAR22` Default Risk Charge (`ComputeFRTBDefaultRiskCharge` across Sovereign & Bank jump-to-default exposures with maturity-weighted hedge benefit ratios `WtS`) and `MAR23` Residual Risk Add-On (`ComputeFRTBResidualRiskAddOn` over exotic barrier/digital FX options with back-to-back hedge exemptions), exposed at `GET /treasury/pillar1-and-intraday`, WS `treasury.pillar1_intraday`, and TCP `FXTK PIL1`.
   - **ISO 20022 `camt.054.001.08` Intraday Notifications & BCBS 248 Intraday Liquidity Ladder**: Generates and parses deterministic `camt.054.001.08` CLS intraday credit/debit notifications (`MarshalCamt054V08XML` / `ParseCamt054V08XML`) and computes the BCBS 248 intraday liquidity ladder (`ClosingAvailableMinor`, `PeakIntradayUsageMinor`, `MaxNetNegativeCumulativeMinor`, time-specific CLS pay-in obligations).
   - **ISO 20022 `pacs.004.001.09` Returns, `SA-CCR`/`BA-CVA`, `camt.052` Sweeps, UMR SIMM, `camt.056`/`029` Recalls, Multilateral Netting, ISDA CSA VM & CLS Atomic PvP**: Full lifecycle across `/treasury/frtb-and-returns`, `/treasury/capital-and-sweep`, `/treasury/umr-simm`, `/treasury/recalls`, `/treasury/netting`, `/treasury/csa-margin`, `/treasury/reconcile`, and `/treasury/liquidity-stress` proving **zero Herstatt risk**.
4. **RFC 9591 `(3, 5)` `FROST` Threshold Custody, Maliciously-Secure `SPDZ` + `ECDH-PSI` Bilateral Netting & `ZKP` Confidential Solvency (`primitives/dkg` `v0.2.0` + `primitives/mpc` `v0.2.0` + `primitives/zkp` `v0.2.0`)**:
   - **RFC 9591 `(3, 5)` `FROST` Threshold Schnorr Custody (`dkg v0.2.0`)**: Certifies a 3-of-5 custodian quorum Schnorr signature over the deterministic Pillar-1 + CLS settlement digest (`FROSTKeyGen` -> `FROSTSign` -> `FROSTVerify`), executes zero-sum proactive share refresh (`FROSTRefreshShares`), and re-certifies under the preserved group public key while keeping JSON telemetry 100% deterministic.
   - **Maliciously-Secure `SPDZ` Netting & `ECDH-PSI` UETR Reconciliation (`mpc v0.2.0`)**: Evaluates 4-desk confidential net exposures, gross exposure, and HHI concentration (`ComputeConfidentialNetExposureSPDZ` with information-theoretic global MAC verification) plus `RunECDHPrivateSetIntersection` over Curve25519/Ristretto255 to discover matched bilateral CLS UETRs without leaking unmatched deal identifiers.
   - **Zero-Knowledge Confidential Proof-of-Solvency (`zkp v0.2.0`)**: Pedersen + Sumcheck/GKR proof (`48`-bit `BN254` range circuit) proving Nostro reserves exceed Vostro liabilities plus the Basel III `FRTB-SBM` capital buffer.
5. **Pure-Go SQLite `v0.13.0` Vectorized Execution, SQL:2011 Window `EXCLUDE`, Multi-Column Row-Value Seeks, `STRICT` Tables & `RGW1` WAL Streaming (`primitives/sqlite` `v0.13.0`)**:
   - **Columnar Vectorized Engine (`ScanTableVectorized`, `ExecuteVectorizedGroupBy`, `ExecuteVectorizedHashJoin`)**: Exercises batch-columnar group-by and hash-join execution over the FX deal and correspondent audit tables with verified bit-exact parity against SQL aggregation.
   - **SQL:2011 Window Frame `EXCLUDE` & Multi-Column Row-Value Composite B-Tree Seeks**: Executes `SUM(spread_bps) OVER (... EXCLUDE CURRENT ROW)` / `EXCLUDE GROUP` peer spread analytics and composite row-value keyset cursor `(status, corridor) > ('ARCHIVED_BATCH_159', 'EUR/USD')` + `(status, corridor) IN (...)` verified via `EXPLAIN QUERY PLAN` (`idx_fx_deals_status_corridor`).
   - **`STRICT` Tables, Expression Indexes, Ordered-Set Quantiles (`PERCENTILE_CONT`/`MEDIAN`/`MODE`), `RGW1` WAL Streaming, `R*-Tree` `k-NN`, `GROUP BY ROLLUP`, `MERGE`/Bloom Joins, `JSONB` & `FTS5`**, preserving `/usr/bin/sqlite3` `PRAGMA integrity_check == "ok"`.
6. **Single-Port Multiprotocol Unified Server `v0.11.0`, Tail-Tolerant Outbound Hedging & Adaptive Circuit Breaker (`primitives/unified` `v0.11.0` + `primitives/deploy` `v0.6.0`)**:
   - Single TCP/UDP port multiplexing HTTP, WebSocket (`/ws`), `"FXTK"` TCP (`FXTK QUOTES`, `FXTK NETTING`, `FXTK UMR`, `FXTK CAPITAL`, `FXTK FRTB`, `FXTK PIL1`), and UDP heartbeats with `NewResilientOutboundTransport` (`HedgedRoundTripper` + `AdaptiveCircuitBreaker`), `SCM_RIGHTS` hitless socket handoff, Vegas `AdaptiveConcurrencyLimiter`, and Ed25519-verified production deployment bundles.

## Commands

```sh
# Self-contained verification & quantitative blotter summary (exits 0):
CGO_ENABLED=0 go run . --demo

# Export an Ed25519-signed production deployment bundle (systemd + launchd + backup timer):
CGO_ENABLED=0 go run . --export-ops-bundle /tmp/fx-treasury-ops

# Run full interactive HTTP + Live WS + TCP ("FXTK") + UDP unified server:
CGO_ENABLED=0 go run . --addr 127.0.0.1:8097

# Run canonical pure-Go test suite:
CGO_ENABLED=0 go test -v -count=1 ./...
```
