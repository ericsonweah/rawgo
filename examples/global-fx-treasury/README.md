# Global FX Treasury & Atomic PvP Clearing Showcase (`examples/global-fx-treasury`)

Flagship 100% zero-third-party-dependency full-stack quantitative & distributed application built on `github.com/ericsonweah/rawgo/mvc` (`v0.8.0`) and RawGo's standalone primitives (`CGO_ENABLED=0`, vanilla ES modules + WebCrypto).

## Capabilities Demonstrated End-to-End

1. **Isomorphic Unified Blade & Server-Driven Live Desk (`primitives/view` + `primitives/live` + `primitives/sdspa` + `@rawgo/frontend@1.6.0`)**:
   - Shared Blade templates (`resources/views/treasury/blotter.blade.html` and `resources/views/components/fx-ticket.blade.html`) rendered identically in Go (`view.Engine`) and JavaScript (`IsomorphicBladeEngine`) with `@markdown`, null-safe chains (`$desk->chiefDealer?->name ?? ...`), `<x-fx-ticket>` components, and lossless `int64` + `PortableMoney` (`USD`, `EUR`, `GBP`, `JPY` `0`-decimal minor units) hydration.
   - Server-authoritative `FXBlotterLiveComponent` (`rawgo-live`) + `rawgo-sdspa` epoch-scoped navigation.
2. **High-Assurance FAPI 2.0 + Encrypted `JWS-in-JWE` JAR + RFC 9396 RAR + RFC 9449 DPoP + OpenID4VCI `dc+sd-jwt` (`primitives/auth` `v0.7.0` + `frontend/auth/jwe_sdjwt_passkey.js`)**:
   - FX dealers authorize trades via `ES256`-signed `typ: "oauth-authz-req+jwt"` Request Objects encrypted with `ECDH-ES+A256KW` + `A256GCM` (`JWS-in-JWE` against `/.well-known/jwks.json`) carrying structured `authorization_details` (`type: "fx_pvp_settlement"`) pushed to `/oauth/par` and bound to a `DPoP` keypair (`cnf.jkt`).
   - Dealers obtain Selective-Disclosure Verifiable Credentials (`dc+sd-jwt`) from `POST /oauth/nonce` + `POST /oauth/credential` (`/.well-known/openid-credential-issuer`) and present holder-bound `kb+jwt` selective claim disclosures to `/api/treasury/dealer-standing`.
   - Protected `/api/treasury/pvp/execute` enforces both `RequireDPoP` proof-of-possession and `RequireRARMatch("fx_pvp_settlement", "settle")` plus deal-level `maxSellAmountMinor` / currency-pair checks.
3. **Multi-Currency Nostro Book, Atomic PvP Finality, ISO 20022 `pacs.009` / `camt.053` / `camt.054` & Basel III BCBS 248 Intraday Stress (`primitives/ledger` `v0.5.0`)**:
   - 4-currency (`USD`, `EUR`, `GBP`, `JPY`) double-entry Nostro/Vostro & FX Position accounting with `math/big` banker's rounding (`FXRateScale = 100_000_000`).
   - Atomic CLS-style Payment-versus-Payment (`ExecutePvPSettlement`) clearing `EUR/USD`, `GBP/USD`, and `USD/JPY` deals with valid ISO 20022 `pacs.009.001.08` XML, `camt.053.001.08` Nostro statement reconciliation (`ReconcileNostroStatement`), `camt.054.001.08` intraday debit/credit advice ingestion (`IngestIntradayCamt054`), and Basel III BCBS 248 intraday liquidity stress simulation (`SimulateNostroIntradayStress`) proving **zero Herstatt risk** (`HerstattExposureMinor == 0`, `PvPProtectedOutflowsSavedMinor == 400_000_000`).
4. **Pure-Go SQLite `v0.8.0` Analytics Store & Hot-Backup Retention (`primitives/sqlite` `v0.8.0` + `primitives/deploy` `v0.3.0`)**:
   - Multi-column `ANALYZE` / `sqlite_stat4` histogram samples, transient `AUTOMATIC COVERING INDEX` equi-join lookups on unindexed correspondent directories, explicit `INDEXED BY` verification, SQL:2011 `GROUPS BETWEEN 0 PRECEDING AND 1 FOLLOWING EXCLUDE TIES` window peer-band PnL analytics, and `FTS5` `UNINDEXED` + `NEAR(...)` + `^` commentary search (`/treasury/search`).
   - Online zero-freelist SQLite hot backup (`Backup`) paired with deterministic retention pruning (`deploy.PruneSnapshotFiles`).
5. **Single-Port Multiprotocol Unified Server `v0.7.0` & Turnkey Ops Bundle (`primitives/unified` `v0.7.0` + `primitives/deploy` `v0.3.0`)**:
   - Single TCP/UDP port multiplexing HTTP, WebSocket (`/ws`), `"FXTK"` TCP Envelope v1 streaming FX quotes, and UDP Envelope v1 desk heartbeats protected by RTT-driven `AdaptiveConcurrencyLimiter` (`AlgorithmVegas`) plus Linux `cgroup v2` hierarchy diagnostics.
   - Lock-free zero-downtime TLS/mTLS hot-rotation (`DynamicCertRotator`) and `--export-ops-bundle <dir>` generating Ed25519-signed `systemd`, `launchd`, `.env.example`, and backup timer manifests.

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
