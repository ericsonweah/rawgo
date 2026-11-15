# Global FX Treasury & Atomic PvP Clearing Showcase (`examples/global-fx-treasury`)

Flagship 100% zero-third-party-dependency full-stack quantitative & distributed application built on `github.com/ericsonweah/rawgo/mvc` (`v1.3.0` / `v0.11.0`) and RawGo's standalone primitives (`CGO_ENABLED=0`, vanilla ES modules + WebCrypto).

## Capabilities Demonstrated End-to-End

1. **Isomorphic Unified Blade & Server-Driven Live Desk (`primitives/view` + `primitives/live` + `primitives/sdspa` + `@rawgo/frontend@1.9.0`)**:
   - Shared Blade templates (`resources/views/treasury/blotter.blade.html` and `resources/views/components/fx-ticket.blade.html`) rendered identically in Go (`view.Engine`) and JavaScript (`IsomorphicBladeEngine`) with `@markdown`, null-safe chains (`$desk->chiefDealer?->name ?? ...`), `<x-fx-ticket>` components, and lossless `int64` + `PortableMoney` (`USD`, `EUR`, `GBP`, `JPY` `0`-decimal minor units) hydration.
   - Server-authoritative `FXBlotterLiveComponent` (`rawgo-live`) + `rawgo-sdspa` epoch-scoped navigation.
2. **High-Assurance FAPI 2.0 + OpenID4VCI 1.0 + RFC 8693 Token Exchange + OpenID SSF/CAEP 1.0 + ISO/IEC 18013-5 `mso_mdoc` + IETF `statuslist+jwt` + RFC 9470 Step-Up Auth (`primitives/auth` `v0.10.0` + `frontend/auth/openid4vci_tokenexchange_caep.js`)**:
   - FX dealers authorize trades via `ES256`-signed `typ: "oauth-authz-req+jwt"` Request Objects encrypted with `ECDH-ES+A256KW` + `A256GCM` (`JWS-in-JWE` against `/.well-known/jwks.json`) carrying structured `authorization_details` (`type: "fx_pvp_settlement"`) pushed to `/oauth/par` and bound to a `DPoP` keypair (`cnf.jkt`).
   - High-value UMR margin releases enforce **RFC 9470 Step-Up Authentication** (`insufficient_user_authentication`, `acr_values`, `max_age` at `POST /api/treasury/umr/authorize-release`), **OpenID4VCI 1.0** credential issuance (`/oauth/vci/*`), **RFC 8693 Token Exchange** (`may_act` + `act` delegation chains), **OpenID SSF / CAEP 1.0** real-time session revocation & assurance evaluation (`/oauth/ssf/*`), **ISO/IEC 18013-5 `mso_mdoc`** selective disclosures (`GET /api/treasury/dealer-mdoc`), and **IETF `statuslist+jwt`** (`/oauth/statuslist/:id`) alongside RFC 9421 HTTP Message Signatures (`POST /api/treasury/signed-order`).
   - Dealers obtain Selective-Disclosure Verifiable Credentials (`dc+sd-jwt`) from `POST /oauth/nonce` + `POST /oauth/credential` and present holder-bound `kb+jwt` selective claim disclosures to `/api/treasury/dealer-standing`.
3. **Basel III `SA-CCR` (`CRE52`) & `BA-CVA` (`MAR50`) Capital, `camt.052` Automated Nostro Liquidity Sweeps, BCBS-IOSCO UMR SIMM, `camt.056`/`camt.029` Recalls & Atomic PvP (`primitives/ledger` `v0.8.0`)**:
   - **Basel III `SA-CCR` (`CRE52`) & `BA-CVA` (`MAR50`) Counterparty Credit Capital** (`EvaluateDeskCounterpartyCapital` binding live post-haircut CSA VM & segregated UMR SIMM `NICA` collateral + single-name/index CDS hedges) and **Automated Nostro Target-Band Intraday Liquidity Sweeps + ISO 20022 `camt.052.001.08`** (`ConfigureLiquiditySweepPolicy`, `ExecuteIntradayLiquiditySweep` at `/treasury/capital-and-sweep`, WS `treasury.capital_sweep`, TCP `FXTK CAPITAL`).
   - **BCBS-IOSCO UMR Segregated Initial Margin (ISDA SIMM)** (`EvaluateUMRInitialMargin`, `PostInitialMarginSIMM`, `/treasury/umr-simm`, WS `treasury.umr_simm`, TCP `FXTK UMR`) with exact `math/big` Delta/Vega/Curvature aggregation, bankruptcy-remote third-party custodian segregation, `RehypothecationProhibited: true`, and zero CSA Variation Margin offset (`VMOffsetAppliedMinor == 0`).
   - **Correspondent `pacs.009` & Stateful ISO 20022 `camt.056.001.08` / `camt.029.001.09` Payment Recalls** (`InitiatePaymentRecallCamt056` + `ResolvePaymentRecallCamt029` `PDCR` at `/treasury/recalls` and WS `treasury.recalls`).
   - 4-bank / 4-currency **Multilateral FX Obligation Netting** (`/treasury/netting`), **ISDA/CSA Paragraph 3 Variation Margin** (`colr.003`/`colr.004` at `/treasury/csa-margin`), CLS-style atomic PvP (`ExecutePvPSettlement`), `camt.053` / `camt.054` reconciliation, and Basel III BCBS 248 stress proving **zero Herstatt risk**.
4. **Pure-Go SQLite `v0.11.0` Analytics Store, `RGW1` Physical WAL Streaming, `R*-Tree` `+aux`/`k-NN` & `GROUP BY ROLLUP` (`primitives/sqlite` `v0.11.0` + `primitives/deploy` `v0.6.0`)**:
   - Online physical **WAL-Frame Streaming Replication (`RGW1`)** (`SnapshotWithPosition`, `ExportWALFramesSince`, `ApplyWALStreamBatch`), **`R*-Tree` `+aux` payload columns + best-first priority-queue `k-NN` (`QueryRTreeKNN` / `rtree_knn`) + custom geometry (`rtree_circle`, `rtree_polygon`)**, SQL:1999 **`GROUPING SETS` / `ROLLUP` / `CUBE` + `GROUPING(...)`**, `UPDATE ... FROM ... RETURNING`, Session `changeset`/`patchset` (`RGC1`/`RGP1`), `OpenEncrypted` AES-256-GCM + `PRAGMA rekey`, `MERGE JOIN`, Bloom semi/anti-joins, `JSONB`, `VerifyPageChecksums`, `sqlite_stat4`, `AUTOMATIC COVERING INDEX`, `GROUPS` window frames, and `FTS5` search (`/treasury/search`).
5. **Single-Port Multiprotocol Unified Server `v0.10.0`, Tenant WFQ, Deadline-Budget Admission & Multi-Region Fencing (`primitives/unified` `v0.10.0` + `primitives/deploy` `v0.6.0`)**:
   - Single TCP/UDP port multiplexing HTTP, WebSocket (`/ws`), `"FXTK"` TCP (`FXTK QUOTES`, `FXTK NETTING`, `FXTK UMR`, `FXTK CAPITAL`), and UDP heartbeats with Virtual-Finish-Time **Multi-Tenant Weighted Fair-Queue (`TenantFairQueueScheduler`)**, cross-transport **`DeadlineBudgetController`**, drain-aware load shedding (`DrainController`), `SCM_RIGHTS` hitless socket handoff, Vegas `AdaptiveConcurrencyLimiter`, **Multi-Region Failure-Domain Anti-Affinity Placement (`PlanFailureDomainPlacement`)**, and monotonic Ed25519 **`FencingLeaseCoordinator` + `QuorumRolloutCoordinator`** deployment bundles.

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
