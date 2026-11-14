# Global FX Treasury & Atomic PvP Clearing Showcase (`examples/global-fx-treasury`)

Flagship 100% zero-third-party-dependency full-stack quantitative & distributed application built on `github.com/ericsonweah/rawgo/mvc` (`v0.9.0`) and RawGo's standalone primitives (`CGO_ENABLED=0`, vanilla ES modules + WebCrypto).

## Capabilities Demonstrated End-to-End

1. **Isomorphic Unified Blade & Server-Driven Live Desk (`primitives/view` + `primitives/live` + `primitives/sdspa` + `@rawgo/frontend@1.7.0`)**:
   - Shared Blade templates (`resources/views/treasury/blotter.blade.html` and `resources/views/components/fx-ticket.blade.html`) rendered identically in Go (`view.Engine`) and JavaScript (`IsomorphicBladeEngine`) with `@markdown`, null-safe chains (`$desk->chiefDealer?->name ?? ...`), `<x-fx-ticket>` components, and lossless `int64` + `PortableMoney` (`USD`, `EUR`, `GBP`, `JPY` `0`-decimal minor units) hydration.
   - Server-authoritative `FXBlotterLiveComponent` (`rawgo-live`) + `rawgo-sdspa` epoch-scoped navigation.
2. **High-Assurance FAPI 2.0 + OpenID4VP DCQL + RFC 9421 HTTP Message Signatures + Encrypted `JWS-in-JWE` JAR + RFC 9396 RAR + RFC 9449 DPoP + OpenID4VCI `dc+sd-jwt` (`primitives/auth` `v0.8.0` + `frontend/auth/openid4vp_httpsig_attestation.js`)**:
   - FX dealers authorize trades via `ES256`-signed `typ: "oauth-authz-req+jwt"` Request Objects encrypted with `ECDH-ES+A256KW` + `A256GCM` (`JWS-in-JWE` against `/.well-known/jwks.json`) carrying structured `authorization_details` (`type: "fx_pvp_settlement"`) pushed to `/oauth/par` and bound to a `DPoP` keypair (`cnf.jkt`).
   - Institutional counterparties submit non-repudiable orders to `POST /api/treasury/signed-order` authenticated via **RFC 9421 HTTP Message Signatures** (`ecdsa-p256-sha256` / `ed25519`) + **RFC 9530 `Content-Digest`** + bounded nonce replay defense (`RequireHTTPSignature`), and verify wallet presentations via **OpenID4VP 1.0 + DCQL** (`/oauth/vp/request`, `/oauth/vp/response`, `/oauth/vp/result`).
   - Dealers obtain Selective-Disclosure Verifiable Credentials (`dc+sd-jwt`) from `POST /oauth/nonce` + `POST /oauth/credential` and present holder-bound `kb+jwt` selective claim disclosures to `/api/treasury/dealer-standing`.
3. **Multilateral FX Netting, ISDA/CSA Variation Margin (`colr.003`/`colr.004`), Atomic PvP Finality & Basel III BCBS 248 Stress (`primitives/ledger` `v0.6.0`)**:
   - 4-bank / 4-currency **Multilateral FX Obligation Netting** (`ComputeMultilateralNetting` + `SettleMultilateralNettingBatch` at `/treasury/netting`, WS `treasury.netting`, and TCP `FXTK NETTING`) compressing gross bilateral legs with exact zero-sum conservation.
   - **ISDA/CSA Paragraph 3 Variation Margin** & collateral valuation/FX haircuts (`EvaluateCSAVariationMargin`, `PostCSACollateral`, and ISO 20022 `colr.003.001.04` / `colr.004.001.04` XML at `/treasury/csa-margin`).
   - Atomic CLS-style Payment-versus-Payment (`ExecutePvPSettlement`), `pacs.009.001.08` XML, `camt.053.001.08` Nostro statement reconciliation, `camt.054.001.08` intraday advice ingestion, and Basel III BCBS 248 intraday liquidity stress simulation proving **zero Herstatt risk** (`HerstattExposureMinor == 0`).
4. **Pure-Go SQLite `v0.9.0` Analytics Store & Hot-Backup Retention (`primitives/sqlite` `v0.9.0` + `primitives/deploy` `v0.4.0`)**:
   - Streaming two-pointer **Sort-Merge Equi-Join** (`MERGE JOIN`), 64-bit **Bloom-Filter Hash Semi/Anti-Joins**, SQLite 3.45+ binary **`JSONB`** audit metadata (`jsonb()`, `jsonb_extract()`, `json_valid(..., 8)`), `VerifyPageChecksums` (`CRC32C` + `SHA-256` Merkle root), `sqlite_stat4` histograms, `AUTOMATIC COVERING INDEX`, `GROUPS` window frames, and `FTS5` `UNINDEXED` + `NEAR(...)` + `^` search (`/treasury/search`).
5. **Single-Port Multiprotocol Unified Server `v0.8.0` & Canary-Aware Ops Bundle (`primitives/unified` `v0.8.0` + `primitives/deploy` `v0.4.0`)**:
   - Single TCP/UDP port multiplexing HTTP, WebSocket (`/ws`), `"FXTK"` TCP (`FXTK QUOTES` & `FXTK NETTING`), and UDP heartbeats with authenticated `SCM_RIGHTS` hitless socket handoff, Vegas `AdaptiveConcurrencyLimiter`, and Ed25519-signed `RollingCanarySupervisor` deployment bundles.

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
