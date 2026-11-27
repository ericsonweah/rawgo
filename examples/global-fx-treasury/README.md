# Global FX Treasury & Atomic PvP/DvP Clearing Showcase (`examples/global-fx-treasury`)

Flagship 100% zero-third-party-dependency full-stack quantitative & distributed application built on `github.com/ericsonweah/rawgo/mvc` (`v1.15.0`) and RawGo's standalone primitives (`CGO_ENABLED=0`, Go standard library + vanilla ES modules + WebCrypto + `@rawgo/frontend`).

## Capabilities Demonstrated End-to-End

1. **Grand Unification VI (`v1.15.0` / Wave 10) Securitization Output Floor, Network Simplex Triparty Custody & Zero-Trust `CWT-PoP` / `MLS` Engine ([standalone/wave10_securitization_floor_cwt_mls.go](standalone/wave10_securitization_floor_cwt_mls.go))**:
   - **Basel III `CRE40–CRE44` Trade-Finance/CLO Tranche Securitization & `RBC25` `72.5%` Output Floor (`primitives/ledger` `v0.14.0`)**: Evaluates Senior (`STC`-compliant), Mezzanine, and First-Loss Equity tranches under `SEC-IRBA` & `SEC-SA` (`ComputeBaselSecuritizationRWA`), verifying strict monotone subordination (`Senior STC 10% < Mezzanine RW < Equity 1250%`) and `10%` `CRE40.66` STC floor vs. `15%` non-STC floor, then computes the consolidated G-SIB capital stack and `RBC30` Maximum Distributable Amount (`MDA`) headroom & stressed quartile payout factor under the **`72.5%` Output Floor (`ComputeBaselOutputFloorCapitalStack`)**.
   - **Cunningham Strongly-Feasible Primal Network Simplex & Triparty Custody Reconciliation + Succinct/Grammar Compression (`primitives/networksimplex` `v0.2.0` + `primitives/ledger` `v0.14.0` + `primitives/arithcode` `v0.2.0` + `primitives/repair` `v0.2.0` + `primitives/ukkonen` `v0.2.0` + `primitives/aho` `v0.2.0`)**: Routes G10 correspondent settlement liquidity across 6 regional nostro hubs via `SolveNetworkSimplex` + `VerifyComplementarySlackness` (`0` duality gap); generates, marshals, parses, and reconciles ISO 20022 **`colr.016.001.05` (`CollateralAndExposureReportV05`)** triparty collateral valuation & **`semt.002.001.11` (`CustodyStatementOfHoldingsV11`)** custody holdings (`ReconcileCustodyHoldings`); compresses the ISO 20022 XML blotter with **4-way interleaved `rANS` (`InterleavedRANSEncode`)** and **`Re-Pair` `SLPIndex` (`BuildSLPIndex`)** supporting $O(h)$ random-access ISIN extraction (`ExtractSubstring`) without full decompression; indexes streaming XML via `ukkonen` online/generalized suffix trees; and scans correspondent/OFAC watchlist BICs in zero heap allocations via `CompiledDoubleArrayAC`.
   - **SQLite `v0.17.0` Analytical Blotter (`QUALIFY` + `LEFT JOIN LATERAL` + `CompressedZoneMapColumn`) (`primitives/sqlite` `v0.17.0`)**: Executes native SQL `QUALIFY ROW_NUMBER() OVER (PARTITION BY currency_pair ORDER BY notional_minor DESC) <= 2` top-2 trade blotter analytics, PostgreSQL-style `LEFT JOIN LATERAL` latest-collateral-haircut schedule lookups per counterparty (preserving `NULL` on uncollateralized corporates), and `CompressedZoneMapColumn` block-pruned historical tick range filtering (`93.75% > 90%` cold blocks skipped, persisted via `PersistZoneMapShadowSegment` and verified compatible with `/usr/bin/sqlite3 PRAGMA integrity_check == "ok"`).
   - **Zero-Trust Dealer `CWT-PoP`, FAPI 2.0 `JARM`, Hardware-Bound Passkey Policy & 4-Dealer `MLS` `TreeKEM` Channel (`primitives/auth` `v0.16.0` + `primitives/jwt` `v0.2.0` + `primitives/crypto` `v0.2.0` + `primitives/schemareg` `v0.2.0` + `primitives/eventsource` `v0.2.0`)**: Issues & verifies RFC 8747 `CWT-PoP` dealer wire instructions (`IssuePoPCWT` + `CreateCWTPoPPresentation` + `VerifyCWTPoPPresentation`, cross-validated with `jwt.VerifyAndValidateCWT` & `EncryptCOSEEncrypt0`), FAPI 2.0 `JARM` signed authorization responses (`IssueJARMAuthorizationResponse` + `VerifyJARMAuthorizationResponse`), `EvaluatePasskeyAuthenticatorPolicy` (`TierHighAssuranceHardwareBound` rejecting synced `BE=1, BS=1` credentials for high-value wires while accepting hardware-bound `BE=0, BS=0` and rejecting cloned counters), 4-dealer `MLSGroup` `TreeKEM` `CommitUpdatePath` epoch rotation ($\log_2 4 = 2$ copath ciphertexts) carrying `CompatFullTransitive` schema-framed (`EncodeSchemaFramedPayload` / `ProjectRecordBetweenVersions`) wire instructions, and `SnapshotEventStore` + `ProjectionRunner` idempotent CQRS audit projection.
2. **Prior Flagship Increments Preserved (`v1.4.0`..`v1.12.0`)**:
   - Grand Unification V (`v1.12.0`, [standalone/v1120_treasury_unification.go](standalone/v1120_treasury_unification.go)): SQLite `v0.16.0` `AQE` + $\mathbb{Z}$-Bag `IVM` + `PIVOT`/`UNPIVOT`; `FST` + `SA-IS` `ESA` + `CSA` Self-Index; Magnanti–Wong `Benders` + Basel III `CRE30–36` `IRB` & `LEV30`/`LEX10–40` + ISO 20022 `sese.023`/`sese.025` DvP & `pacs.010`; and `VOPRF` `PrivacyPass` + `DBSC` + PQ RFC 9421 + `ACME` + `WAF` + `SLSA` v1.1 + `OSCAL` + `Maglev`/2PC/`NetCalc` `PBOO`.
   - Grand Unification IV (`v1.8.0`, [standalone/v180_treasury_unification.go](standalone/v180_treasury_unification.go)) & III (`v1.7.0`, [standalone/v170_treasury_unification.go](standalone/v170_treasury_unification.go)) & `v1.4.0`..`v1.6.0`: Basel III `SA-CVA`, `SMA`, `IRRBB`, `LCR`, `NSFR`, `FRTB-SBM` + `DRC` + `RRAO`, `SA-CCR`/`BA-CVA`, UMR SIMM, CLS Atomic PvP (**zero Herstatt risk**), L3 CLOB + FBA/UST/VCG Auctions, Parquet `SBBF` + `Roaring64` + `LRC` WAL, `PathORAM` + Rényi DP, `(3, 5)` `FROST`, `SPDZ`/`ECDH-PSI`, and `ZKP` Proof-of-Solvency.
   - Isomorphic Unified Blade & Server-Driven Live Desk ([blotter.blade.html](resources/views/treasury/blotter.blade.html) and [fx-ticket.blade.html](resources/views/components/fx-ticket.blade.html)).
3. **Single-Port Multiprotocol Exposure & Bit-Exact `standalone ⇄ mvc` Parity**:
   - Exposes bit-exact `standalone ⇄ mvc` JSON reports across **HTTP** `GET` & `POST /api/treasury/securitization-floor-cwt-mls` and `/api/treasury/v1150-unification` (plus `/api/treasury/v1120-unification`, `/api/treasury/v180-unification`, `/api/treasury/v170-unification`, `/treasury/summary`), **WebSocket** (`/ws/treasury` & `/ws`: `treasury.securitization_floor_cwt_mls`, `treasury.v1150_unification`, `treasury.v1120_unification`, etc.), **`"FXTK"` TCP** (`FXTK QUOTES`, `FXTK NETTING`, `FXTK UMR`, `FXTK CAPITAL`, `FXTK FRTB`, `FXTK PIL1`, `FXTK V170`, `FXTK V180`, `FXTK V1120`, **`FXTK V1150`** / **`FXTK WAVE10`**) in both standalone and `mvc.App` modes, and **`"FXUDP:"` UDP** heartbeats.

## Commands

```sh
# Self-contained verification & quantitative blotter summary (exits 0):
go run . --verify
CGO_ENABLED=0 go run . --demo

# Export an Ed25519-signed production deployment bundle (systemd + launchd + backup timer):
CGO_ENABLED=0 go run . --export-ops-bundle /tmp/fx-treasury-ops

# Run full interactive HTTP + Live WS (/ws/treasury & /ws) + TCP ("FXTK") unified server (mvc or standalone):
CGO_ENABLED=0 go run . --addr 127.0.0.1:8097
CGO_ENABLED=0 go run . --mode standalone --addr 127.0.0.1:8097

# Run canonical pure-Go & race-detector test suites:
CGO_ENABLED=0 go test -count=1 ./...
CGO_ENABLED=1 go test -race -count=1 ./...
```
