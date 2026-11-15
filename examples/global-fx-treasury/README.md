# Global FX Treasury & Atomic PvP Clearing Showcase (`examples/global-fx-treasury`)

Flagship 100% zero-third-party-dependency full-stack quantitative & distributed application built on `github.com/ericsonweah/rawgo/mvc` (`v1.1.0` / `v0.10.0`) and RawGo's standalone primitives (`CGO_ENABLED=0`, vanilla ES modules + WebCrypto).

## Capabilities Demonstrated End-to-End

1. **Isomorphic Unified Blade & Server-Driven Live Desk (`primitives/view` + `primitives/live` + `primitives/sdspa` + `@rawgo/frontend@1.8.0`)**:
   - Shared Blade templates (`resources/views/treasury/blotter.blade.html` and `resources/views/components/fx-ticket.blade.html`) rendered identically in Go (`view.Engine`) and JavaScript (`IsomorphicBladeEngine`) with `@markdown`, null-safe chains (`$desk->chiefDealer?->name ?? ...`), `<x-fx-ticket>` components, and lossless `int64` + `PortableMoney` (`USD`, `EUR`, `GBP`, `JPY` `0`-decimal minor units) hydration.
   - Server-authoritative `FXBlotterLiveComponent` (`rawgo-live`) + `rawgo-sdspa` epoch-scoped navigation.
2. **High-Assurance FAPI 2.0 + ISO/IEC 18013-5 `mso_mdoc` + IETF `statuslist+jwt` + RFC 9470 Step-Up Auth + OpenID4VP DCQL + RFC 9421 HTTP Signatures (`primitives/auth` `v0.9.0` + `frontend/auth/mdoc_statuslist_stepup.js`)**:
   - FX dealers authorize trades via `ES256`-signed `typ: "oauth-authz-req+jwt"` Request Objects encrypted with `ECDH-ES+A256KW` + `A256GCM` (`JWS-in-JWE` against `/.well-known/jwks.json`) carrying structured `authorization_details` (`type: "fx_pvp_settlement"`) pushed to `/oauth/par` and bound to a `DPoP` keypair (`cnf.jkt`).
   - High-value UMR margin releases enforce **RFC 9470 Step-Up Authentication** (`insufficient_user_authentication`, `acr_values`, `max_age` at `POST /api/treasury/umr/authorize-release`), while hardware-bound **ISO/IEC 18013-5 `mso_mdoc`** selective disclosures (`GET /api/treasury/dealer-mdoc`) and **IETF `statuslist+jwt`** revocation/suspension lists (`/oauth/statuslist/:id`) protect dealer credentials alongside RFC 9421 HTTP Message Signatures (`POST /api/treasury/signed-order`).
   - Dealers obtain Selective-Disclosure Verifiable Credentials (`dc+sd-jwt`) from `POST /oauth/nonce` + `POST /oauth/credential` and present holder-bound `kb+jwt` selective claim disclosures to `/api/treasury/dealer-standing`.
3. **BCBS-IOSCO UMR Segregated Initial Margin (ISDA SIMM), ISO 20022 `camt.056`/`camt.029` Payment Recalls, Multilateral FX Netting & Atomic PvP (`primitives/ledger` `v0.7.0`)**:
   - **BCBS-IOSCO UMR Segregated Initial Margin (ISDA SIMM)** (`EvaluateUMRInitialMargin`, `PostInitialMarginSIMM`, `/treasury/umr-simm`, WS `treasury.umr_simm`, TCP `FXTK UMR`) with exact `math/big` Delta/Vega/Curvature aggregation, bankruptcy-remote third-party custodian segregation, `RehypothecationProhibited: true`, and zero CSA Variation Margin offset (`VMOffsetAppliedMinor == 0`).
   - **Correspondent `pacs.009` & Stateful ISO 20022 `camt.056.001.08` / `camt.029.001.09` Payment Recalls** (`InitiatePaymentRecallCamt056` + `ResolvePaymentRecallCamt029` `PDCR` at `/treasury/recalls` and WS `treasury.recalls`).
   - 4-bank / 4-currency **Multilateral FX Obligation Netting** (`/treasury/netting`), **ISDA/CSA Paragraph 3 Variation Margin** (`colr.003`/`colr.004` at `/treasury/csa-margin`), CLS-style atomic PvP (`ExecutePvPSettlement`), `camt.053` / `camt.054` reconciliation, and Basel III BCBS 248 stress proving **zero Herstatt risk**.
4. **Pure-Go SQLite `v0.10.0` Analytics Store, Session Changesets, At-Rest Encryption & `UPDATE ... FROM` (`primitives/sqlite` `v0.10.0` + `primitives/deploy` `v0.5.0`)**:
   - PostgreSQL / SQLite 3.33+ **`UPDATE ... FROM` joins & single-pass `RETURNING`**, binary **Session `changeset` (`RGC1`) / `patchset` (`RGP1`) replication** (`StartSession`, `ApplyChangeset`), authenticated **AES-256-GCM + HKDF-SHA-256 at-rest page & WAL encryption** (`OpenEncrypted`, `PRAGMA rekey`), `MERGE JOIN`, Bloom semi/anti-joins, binary `JSONB`, `VerifyPageChecksums`, `sqlite_stat4`, `AUTOMATIC COVERING INDEX`, `GROUPS` window frames, and `FTS5` search (`/treasury/search`).
5. **Single-Port Multiprotocol Unified Server `v0.9.0` & Quorum-Aware Ops Bundle (`primitives/unified` `v0.9.0` + `primitives/deploy` `v0.5.0`)**:
   - Single TCP/UDP port multiplexing HTTP, WebSocket (`/ws`), `"FXTK"` TCP (`FXTK QUOTES`, `FXTK NETTING`, `FXTK UMR`), and UDP heartbeats with drain-aware load shedding (`DrainController` + `Connection: close` + `503 Retry-After`), authenticated `SCM_RIGHTS` hitless socket handoff, Vegas `AdaptiveConcurrencyLimiter`, and Ed25519-signed `QuorumRolloutCoordinator` deployment bundles.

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
