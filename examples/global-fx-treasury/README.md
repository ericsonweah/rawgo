# Global FX Treasury & Atomic PvP Clearing Showcase (`examples/global-fx-treasury`)

Flagship 100% zero-third-party-dependency full-stack quantitative & distributed application built on `github.com/ericsonweah/rawgo/mvc` (`v1.5.0`) and RawGo's standalone primitives (`CGO_ENABLED=0`, Go `1.27.4` standard library + vanilla ES modules + WebCrypto).

## Capabilities Demonstrated End-to-End

1. **Isomorphic Unified Blade & Server-Driven Live Desk (`primitives/view` + `primitives/live` + `primitives/sdspa` + `@rawgo/frontend@1.9.0`)**:
   - Shared Blade templates (`resources/views/treasury/blotter.blade.html` and `resources/views/components/fx-ticket.blade.html`) rendered identically in Go (`view.Engine`) and JavaScript (`IsomorphicBladeEngine`) with `@markdown`, null-safe chains (`$desk->chiefDealer?->name ?? ...`), `<x-fx-ticket>` components, and lossless `int64` + `PortableMoney` (`USD`, `EUR`, `GBP`, `JPY` `0`-decimal minor units) hydration.
   - Server-authoritative `FXBlotterLiveComponent` (`rawgo-live`) + `rawgo-sdspa` epoch-scoped navigation.
2. **RFC 9635 `GNAP` + NIST FIPS 203 `X25519MLKEM768` Post-Quantum Hybrid Confidential Envelopes/Tokens + FAPI 2.0 + OpenID4VCI/VP + `mso_mdoc` + RFC 9470 Step-Up Auth (`primitives/auth` `v0.11.0`)**:
   - **RFC 9635 Grant Negotiation and Authorization Protocol (`GNAPServer`)** (`/gnap/tx`, `/gnap/continue/:id`, `/gnap/token/rotate`, `/gnap/token/revoke`, `/gnap/introspect`) enforcing key-bound `Detached-JWS` / `httpsig` client proofs and fine-grained `AccessRight` authorization on `GET /api/treasury/gnap/frtb-attestation`.
   - **Post-Quantum Hybrid Key Encapsulation (`X25519MLKEM768`)** (`GenerateX25519MLKEM768KeyPair`, `SealHybridPQEnvelope` / `OpenHybridPQEnvelope`, and `IssuePQHybridConfidentialToken` / `VerifyPQHybridConfidentialToken` combining Go `crypto/mlkem` ML-KEM-768 + `crypto/ecdh` X25519 + HKDF-SHA256 + AES-256-GCM in `pqh1...` compact wire tokens).
   - FX dealers authorize trades via `ES256`-signed `typ: "oauth-authz-req+jwt"` Request Objects encrypted with `ECDH-ES+A256KW` + `A256GCM` (`JWS-in-JWE` against `/.well-known/jwks.json`) carrying structured `authorization_details` (`type: "fx_pvp_settlement"`) pushed to `/oauth/par` and bound to a `DPoP` keypair (`cnf.jkt`).
   - High-value UMR margin releases enforce **RFC 9470 Step-Up Authentication** (`POST /api/treasury/umr/authorize-release`), **OpenID4VCI 1.0** (`/oauth/vci/*`), **RFC 8693 Token Exchange**, **OpenID SSF / CAEP 1.0** (`/oauth/ssf/*`), **ISO/IEC 18013-5 `mso_mdoc`** (`GET /api/treasury/dealer-mdoc`), **IETF `statuslist+jwt`** (`/oauth/statuslist/:id`), **RFC 9421 HTTP Message Signatures** (`POST /api/treasury/signed-order`), and `dc+sd-jwt` holder-bound `kb+jwt` disclosures (`GET /api/treasury/dealer-standing`).
3. **Basel III `MAR21` `FRTB-SBM` Capital, ISO 20022 `pacs.004.001.09` Payment Return, `SA-CCR`/`BA-CVA`, `camt.052` Sweeps, UMR SIMM, `camt.056`/`029` Recalls & Atomic PvP (`primitives/ledger` `v0.9.0`)**:
   - **Basel III `MAR21` `FRTB-SBM` Sensitivities-Based Market-Risk Capital** (`EvaluateDeskFRTBCapital` / `ComputeFRTBSBMCapital` across `FX`, `GIRR`, and `CSR` Delta, Vega, and nonlinear Curvature shocks evaluated under `LOW`/`MEDIUM`/`HIGH` correlation scenarios over exact 30-digit `math/big` square-root arithmetic) and **ISO 20022 `pacs.004.001.09` Correspondent Payment Return** (`ExecutePaymentReturnPacs004` with reversing double-entry postings, return fee accounting, and `ParseISO20022Pacs004` round-trip verification) exposed at `GET /treasury/frtb-and-returns`, WS `treasury.frtb_returns`, and TCP `FXTK FRTB`.
   - **Basel III `SA-CCR` (`CRE52`) & `BA-CVA` (`MAR50`) Counterparty Credit Capital** + **Automated Nostro Target-Band Intraday Liquidity Sweeps + ISO 20022 `camt.052.001.08`** (`/treasury/capital-and-sweep`, WS `treasury.capital_sweep`, TCP `FXTK CAPITAL`).
   - **BCBS-IOSCO UMR Segregated Initial Margin (ISDA SIMM)** (`/treasury/umr-simm`, WS `treasury.umr_simm`, TCP `FXTK UMR`), **Correspondent `pacs.009` & ISO 20022 `camt.056.001.08` / `camt.029.001.09` Payment Recalls** (`/treasury/recalls`), 4-bank / 4-currency **Multilateral FX Obligation Netting** (`/treasury/netting`), **ISDA/CSA Paragraph 3 Variation Margin** (`colr.003`/`colr.004` at `/treasury/csa-margin`), CLS-style atomic PvP (`ExecutePvPSettlement`), `camt.053` / `camt.054` reconciliation, and Basel III BCBS 248 stress proving **zero Herstatt risk**.
4. **Confidential Proof-of-Solvency (`primitives/zkp` `v0.2.0`)**:
   - **Zero-Knowledge Confidential Treasury Solvency (`ProveConfidentialSolvency` + `VerifyConfidentialSolvency` + `VerifyCustomerLiabilityInclusion`)**: Pedersen-committed USD-equivalent Nostro reserves (`USD`, `EUR`, `GBP`) proven solvent above Vostro correspondent liabilities plus the full Basel III `FRTB-SBM` regulatory capital buffer (`48`-bit bit-decomposition range circuit over `BN254` scalar field `Fr` with Sumcheck + GKR verification and per-liability Merkle-Pedersen inclusion openings), while exposing deterministic verification fields for bit-exact `standalone ⇄ mvc` JSON parity.
5. **Pure-Go SQLite `v0.12.0` `STRICT` Tables, Expression Indexes, Ordered-Set Percentiles, `RGW1` WAL Streaming, `R*-Tree` `k-NN` & `GROUP BY ROLLUP` (`primitives/sqlite` `v0.12.0`)**:
   - **`STRICT` Table Runtime Affinity Enforcement** (`CREATE TABLE strict_spread_quotes (...) STRICT`), **Covering Functional Expression Indexes** (`CREATE INDEX idx_strict_spread_corridor_expr ON strict_spread_quotes(LOWER(corridor), (latency_us / 10))` verified via `EXPLAIN QUERY PLAN` + zero base-table lookups), and **SQL:2003 Ordered-Set Inverse-Distribution Quantiles** (`PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY spread_bps ASC)`, `MEDIAN(spread_bps)`, `MODE() WITHIN GROUP (ORDER BY corridor ASC)`), preserving `/usr/bin/sqlite3` `PRAGMA integrity_check == "ok"`.
   - Online physical **WAL-Frame Streaming Replication (`RGW1`)**, **`R*-Tree` `+aux` + `k-NN`**, SQL:1999 **`GROUPING SETS` / `ROLLUP` / `CUBE`**, `UPDATE ... FROM ... RETURNING`, Session `changeset`/`patchset` (`RGC1`/`RGP1`), `OpenEncrypted` AES-256-GCM, `MERGE JOIN`, Bloom semi/anti-joins, `JSONB`, `VerifyPageChecksums`, `sqlite_stat4`, `AUTOMATIC COVERING INDEX`, `GROUPS` window frames, and `FTS5` search (`/treasury/search`).
6. **Single-Port Multiprotocol Unified Server `v0.11.0`, Tail-Tolerant Outbound Hedging & Adaptive Circuit Breaker (`primitives/unified` `v0.11.0` + `primitives/deploy` `v0.6.0`)**:
   - **Tail-Tolerant Outbound Request Hedging & Concurrency-Aware Adaptive Circuit Breaker** (`NewResilientOutboundTransport` composing `HedgedRoundTripper` + `HedgeBudgetBucket` 10% token-ratio amplification guard + `RollingLatencyTracker` dynamic P95 hedge delay + `AdaptiveCircuitBreaker` ignoring cancelled loser attempts).
   - Single TCP/UDP port multiplexing HTTP, WebSocket (`/ws`), `"FXTK"` TCP (`FXTK QUOTES`, `FXTK NETTING`, `FXTK UMR`, `FXTK CAPITAL`, `FXTK FRTB`), and UDP heartbeats with `TenantFairQueueScheduler`, `DeadlineBudgetController`, `DrainController`, `SCM_RIGHTS` hitless socket handoff, Vegas `AdaptiveConcurrencyLimiter`, and Ed25519-verified production deployment bundles.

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
