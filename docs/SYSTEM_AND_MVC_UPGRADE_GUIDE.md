# RawGo — System and MVC Upgrade Guide, Supported Contracts & Benchmark Evidence

This guide documents the public APIs, capability ownership, standalone vs. MVC usage patterns, migration guidance, live server↔browser conformance proofs, `-count=3` benchmark medians, and explicit scope boundaries delivered by the **RawGo System and MVC Upgrade Program** (`13–14 November 2026`).

---

## 1. Capability Ownership Matrix (Standalone Primitives vs. Browser ESM vs. MVC)

Every RawGo primitive under `primitives/*` remains an independent, zero-third-party-dependency Go module (`CGO_ENABLED=0`, standard library only, zero sibling imports). `mvc` and consuming applications compose them exclusively through their public contracts.

| Outcome | Standalone Go Primitive Owner(s) | Browser Vanilla ESM Owner(s) | MVC Composition & Pack Owner(s) |
| :--- | :--- | :--- | :--- |
| **1. System-Wide Observability, Events & Realtime** | [`primitives/event`](../primitives/event) (`EventKind`, `AuditSink`, `TopicMetricsLimiter`, `SanitizeEnvelopeForRealtime`), [`primitives/telemetry`](../primitives/telemetry) | [`frontend/live`](../frontend/live), [`frontend/sdspa`](../frontend/sdspa) | [`mvc/observability_and_realtime_mvc.go`](../mvc/observability_and_realtime_mvc.go), [`mvc/telemetry_mvc.go`](../mvc/telemetry_mvc.go) |
| **2. Native Go Routing + Expressive MVC Routing** | [`primitives/router`](../primitives/router) (`.Default()`, `.Name()`, `.Where()`, `.Middleware()`, zero-map-alloc radix match) | — | [`mvc/routing_fluent_mvc.go`](../mvc/routing_fluent_mvc.go) (`app.Routes()`), [`mvc/cmd/rawgo/main.go`](../mvc/cmd/rawgo/main.go) (`rawgo route:list`) |
| **3. Server-Authoritative `rawgo-live`** | [`primitives/live`](../primitives/live) (versioned ACKs, `ActionLedger`, replay window + snapshot resync, session-epoch revalidation) | [`frontend/live/reactive/LiveReactiveAdapter.js`](../frontend/live/reactive/LiveReactiveAdapter.js), [`frontend/live/tabs/LiveTabCoordinator.js`](../frontend/live/tabs/LiveTabCoordinator.js) | [`mvc/live_mvc.go`](../mvc/live_mvc.go) (`MVCLiveStore`, `AuthorizeLiveRoom`, `ValidateLivePrincipal`) |
| **4 & 14. Unified Isomorphic Blade, Markdown & 5-Tier State Authority** | [`primitives/view`](../primitives/view) (`Engine`, `BuildViewManifest`, `BrowserArtifactHandler`, `RenderMarkdownHTML`, `EncodePortableState`) | [`frontend/reactive/isomorphic/IsomorphicBladeEngine.js`](../frontend/reactive/isomorphic/IsomorphicBladeEngine.js), [`MarkdownRenderer.js`](../frontend/reactive/isomorphic/MarkdownRenderer.js), [`PortableValues.js`](../frontend/reactive/isomorphic/PortableValues.js), [`StatePrecedence.js`](../frontend/reactive/isomorphic/StatePrecedence.js), [`hydrateBladeView.js`](../frontend/reactive/isomorphic/hydrateBladeView.js) | [`mvc/mvc.go`](../mvc/mvc.go) (`/_view/manifest`, `/_view/artifacts`), [`mvc/isomorphic_events_and_data_mvc.go`](../mvc/isomorphic_events_and_data_mvc.go) |
| **5. Coherent `rawgo-sdspa` Navigation** | [`primitives/sdspa`](../primitives/sdspa) (`SessionEpochProvider`, `Wrap` stream/tunnel bypass, `NotifyVersion`, outlet responses) | [`frontend/sdspa/index.js`](../frontend/sdspa/index.js) (`SdspaRuntime`, `${epoch}\|${layout}\|${url}` cache, sequence teardown) | [`mvc/mvc.go`](../mvc/mvc.go) (`RegisterSDSPAPageRoute`, `/_sdspa`) |
| **6. Explicit SQL/NoSQL ORM, Changesets, `sqlite v0.8.0` & Hybrid Outbox** | [`primitives/sql`](../primitives/sql), [`primitives/sqlite`](../primitives/sqlite) (`v0.8.0`: `sqlite_stat4` multi-column sample histograms, `AUTOMATIC COVERING INDEX` transient equi-join hash indexes, `FTS5` `UNINDEXED` / `NEAR(...)` / `^` / `'rebuild'` / `'integrity-check'` / `'optimize'`, cost-based DP/greedy multi-table join reordering, `INDEXED BY` / `NOT INDEXED`, SQL:2011 `GROUPS` window frames, partial/expression/covering indexes, `ANALYZE` / `sqlite_stat1`, `GENERATED ALWAYS AS`, `BackupTo` / `VACUUM INTO`, `EXPLAIN QUERY PLAN`), [`primitives/store`](../primitives/store) (`Changeset[T]`, `Tx.AfterCommit`), [`primitives/rawmongo`](../primitives/rawmongo) (`ModelQuery[T]`, `Changeset[T]`) | — | [`mvc/eloquent_mvc.go`](../mvc/eloquent_mvc.go), [`mvc/sqlite_mvc.go`](../mvc/sqlite_mvc.go) (`StartScheduledHotBackup`), [`mvc/hybrid_data_outbox_mvc.go`](../mvc/hybrid_data_outbox_mvc.go) (`HybridOutboxManager`), [`mvc/packs/data`](../mvc/packs/data) |
| **7. Starter Auth, Sanctum SPA/PAT, FAPI 2.0 OAuth2/OIDC (`DPoP`/PAR/`mTLS`/`CIBA`/`JAR`/Encrypted `JWE`/`RAR`), `SD-JWT` / OpenID4VCI, WebAuthn `prf` & Admin** | [`primitives/auth`](../primitives/auth) (`v0.7.0`: RFC 9101 `JWS-in-JWE` encrypted request objects `RSA-OAEP-256`/`ECDH-ES`/`ECDH-ES+A256KW` `P-256`/`X25519` + `A256GCM`, RFC 9901 `SD-JWT` `dc+sd-jwt`/`vc+sd-jwt` + `kb+jwt` & OpenID4VCI `/oauth/nonce` + `/oauth/credential`, WebAuthn Level 3 `prf` extension & Passkey Conditional UI, RFC 9396 `RAR`, RFC 8705 `mTLS` `x5t#S256`, OpenID `CIBA`, RFC 9449 `DPoP` `cnf.jkt` + `DPoP-Nonce`, RFC 9126 PAR, RFC 8628 Device Grant, RFC 7591 DCR) | [`frontend/auth/dpop.js`](../frontend/auth/dpop.js), [`frontend/auth/ciba.js`](../frontend/auth/ciba.js), [`frontend/auth/rar_jar.js`](../frontend/auth/rar_jar.js), [`frontend/auth/jwe_sdjwt_passkey.js`](../frontend/auth/jwe_sdjwt_passkey.js) (`encryptJARRequestObject`, `createSDJWTPresentation`, `buildOpenID4VCIProofJWT`, `deriveWebAuthnPRFKey`, Conditional UI in `@rawgo/frontend@1.6.0`) | [`mvc/auth_sanctum_oauth_admin_mvc.go`](../mvc/auth_sanctum_oauth_admin_mvc.go) (`RequireDPoP`, `RequireMTLS`, `RequireRAR`, `RequireRARMatch`, `RequireSDJWTClaims`, `AdminResourceRegistry`), [`mvc/auth_mvc.go`](../mvc/auth_mvc.go) (`BeginConditionalPasskeyLogin`, `/auth/passkeys/login/conditional`) |
| **8 & 9. Safe Markdown Mail & Durable Realtime Notifications** | [`primitives/mail`](../primitives/mail) (`MarkdownTemplate`, `SuppressionList`, DSN bounce parser), [`primitives/notify`](../primitives/notify) (`InboxStore`, channel prefs, dedup keys) | — | [`mvc/mail_mvc.go`](../mvc/mail_mvc.go), [`mvc/notify_mvc.go`](../mvc/notify_mvc.go) |
| **10 & 11. Scientific Computing & Simulation / Calibration** | [`primitives/tensor`](../primitives/tensor) (LU, Cholesky, QR, Jacobi eigen, SVD, special functions), [`primitives/gaussquad`](../primitives/gaussquad) (Brent, adaptive Simpson, cubic spline), [`primitives/sim`](../primitives/sim) (SI units, LHS/Sobol sweeps, Nelder-Mead / Gauss-Newton calibration) | — | [`mvc/scicomp_mvc.go`](../mvc/scicomp_mvc.go), [`mvc/sim_mvc.go`](../mvc/sim_mvc.go) |
| **12. Double-Entry Accounting, Loan Servicing, NACHA/ISO 20022 Instant Rails, Multi-Currency FX PvP, Nostro `camt.053`/`camt.054` Reconciliation & Basel III BCBS 248 Intraday Stress** | [`primitives/ledger`](../primitives/ledger) (`v0.5.0`: COA, Reg Z APR, CFPB ADB/CARD Act, NACHA ACH, ISO 20022 `pain.001`/`camt.053.001.08`/`camt.054.001.08` + FedNow/RTP `pacs.008`/`pacs.002`/`pacs.004`, multi-currency Nostro/Vostro FX Treasury, ISO 20022 `pacs.009.001.08`, atomic CLS PvP, Nostro statement reconciliation & intraday advice ingestion, Basel III BCBS 248 intraday liquidity stress simulator, MTM revaluation, SCRA 6% cap) | — | [`mvc/ledger_mvc.go`](../mvc/ledger_mvc.go) (`/api/ledger/fx-treasury/*`, `/api/ledger/fx-treasury/nostro/reconcile`, `/api/ledger/fx-treasury/nostro/camt054`, `/api/ledger/fx-treasury/liquidity/simulate`), [`mvc/packs/commerce/commerce.go`](../mvc/packs/commerce/commerce.go) |
| **13. `rawgo-unified` Multi-Protocol Server, CPU/RTT Adaptive Concurrency & OS / Delegated Linux `cgroup v2` Subprocess Supervision** | [`primitives/unified`](../primitives/unified) (`v0.7.0`: single-port HTTP/WS/TCP/UDP mux, `CPUExecutionBudget`, `AdaptiveConcurrencyLimiter` Vegas/Gradient2, `SubprocessExecutionPool` `-pgid` + `0700` `TMPDIR` + OS `RLimit`s + top-down `cgroup.subtree_control` delegation, `memory.high`/`memory.max`/`cpu.max`/`pids.max`, `memory.events`/`cpu.stat`/`pids.events` telemetry, Linux 5.14+ `cgroup.kill`, `ProbeLinuxCgroupV2Hierarchy`) | — | [`mvc/unified_mvc.go`](../mvc/unified_mvc.go) (`AdaptiveConcurrencyMiddleware`, `NewSubprocessPool`, `ProbeCgroupV2Hierarchy`, `/_rawgo/unified/subprocess-pools`), [`mvc/packs/protocol/protocol.go`](../mvc/packs/protocol/protocol.go) |
| **15. Production Deployment Bundles, Zero-Downtime TLS/mTLS Rotation & Scheduled Backups** | [`primitives/deploy`](../primitives/deploy) (`v0.3.0`: lock-free `DynamicCertRotator`, `PruneSnapshotFiles`, Ed25519-signed `SynthesizeProductionBundle` / `VerifyProductionBundle` for `systemd` + `launchd` + OTLP) | — | [`mvc/deploy_mvc.go`](../mvc/deploy_mvc.go), [`mvc/packs/ops/ops.go`](../mvc/packs/ops/ops.go), [`mvc/cmd/rawgo/deploy_bundle.go`](../mvc/cmd/rawgo/deploy_bundle.go) (`rawgo deploy-bundle`) |

---

## 2. Public Usage Patterns (Standalone Go vs. Composed MVC)

### 2.1 Shared Isomorphic Blade Views, Lossless `int64` / `PortableMoney` & 5-Tier State Authority

Authoritative templates live once under `resources/views/` (e.g., `resources/views/account/overview.blade.html`). Private templates (`*.server.blade.html`, `admin/*`, `emails/*`, `_private/*`, or `views.MarkServerOnly(name, true)`) render on the Go server and are automatically excluded from `/_view/manifest` and rejected with `403 Forbidden` on `/_view/artifacts`.

```go
// Standalone Go usage (zero mvc import)
views := view.NewEngine(nil, nil)
_ = views.SetRoot("resources/views")
views.SetDevReload(false) // true in development for live SHA-256 revision reload

state := map[string]any{
    "user":      map[string]any{"name": "Ada", "profile": map[string]any{"bio": "Systems Engineer"}},
    "ledgerSeq": int64(9007199254740993), // > Number.MAX_SAFE_INTEGER; preserved as BigInt in JS
    "balance":   view.NewPortableMoney(125099, "USD", 2),
}
htmlOut, err := views.RenderBladeFragment("account/overview", state)
wireJSON, err := view.EncodePortableState(state) // emits {"$rawgo_type":"int64",...} & {"$rawgo_type":"money",...}
```

```js
// Vanilla Browser ESM hydration (zero eval / new Function)
import {
  hydrateIsomorphicView,
  revivePortableState,
  StatePrecedenceCoordinator,
} from '/reactive/isomorphic/hydrateBladeView.js';

const revived = revivePortableState(rawWireJson); // ledgerSeq -> 9007199254740993n, balance -> PortableMoney
const handle = hydrateIsomorphicView({
  root: document.getElementById('account-root'),
  artifact,
  initialState: revived,
  expectedRevision: manifest.views['account/overview'].revision,
});
```

**5-Tier State Precedence Contract** ([`StatePrecedence.js`](../frontend/reactive/isomorphic/StatePrecedence.js) & [`LiveReactiveAdapter.js`](../frontend/live/reactive/LiveReactiveAdapter.js)):
1. **Tier A (Authoritative Server State)**: Monotonic `serverRevision`; stale out-of-order pushes (`rev <= serverRevision`) are rejected without clobbering active drafts.
2. **Tier B (Ephemeral Browser UI State)**: Local tabs/drawers/focus (`ui.*`) stay isolated on the tab and never shadow Tier A business fields.
3. **Tier C (Uncommitted User Drafts)**: Active form edits (`draft.*`) survive stale server pushes and `409 VERSION_CONFLICT` responses so users can reconcile without losing keystrokes; `BroadcastChannel` (`CrossTabBus` / `LiveTabCoordinator`) syncs within the same browser profile only.
4. **Tier D (Persisted Browser Cache / SDSPA NavCache)**: Keyed by `${sessionEpoch}|${layout}|${url}` and `source_revision`; invalidated automatically on template revision drift or logout/revocation.
5. **Tier E (Derived / Optimistic Overlay)**: Rolled back cleanly on `409 Conflict` or transport rejection while promoting authoritative conflict metadata into Tier A.

### 2.2 Expressive Routing & Overridable Starter Routes

```go
// Standalone router: register framework/pack defaults with .Default() so consumer routes win cleanly
rt := router.New(router.Options{})
rt.Post("/auth/login", defaultLoginHandler).Name("auth.login").Default()
rt.Post("/auth/login", customAppLoginHandler).Name("auth.login") // replaces default cleanly without conflict

// Composed MVC fluent routing + signed URLs + model binding
api := app.Routes().Prefix("/api/v1").Middleware("auth")
api.Get("/loans/:id", showLoanHandler).Where("id", `^[a-zA-Z0-9_-]+$`).Name("loans.show")
signedURL, _ := app.TemporarySignedRouteURL("loans.show", 15*time.Minute, map[string]string{"id": "ln_1"}, nil)
```

Inspect all registered routes, names, parameter constraints, middleware chains, and `.Default()` flags via CLI:
```sh
cd mvc && go run ./cmd/rawgo route:list --json
```

### 2.3 Typed Changesets, `AfterCommit`, `EXPLAIN QUERY PLAN` & Hybrid Outbox

```go
// Typed Changeset validation + transactional AfterCommit hook (never fires on Rollback)
cs := store.CastChangeset(inputMap, []string{"title", "amount_minor", "status"}).
    ValidateRequired("title", "status").
    ValidateNumberMin("amount_minor", 1)
if !cs.Valid() {
    return cs.Errors()
}

err := db.WithTx(ctx, func(tx *store.Tx) error {
    rec, err := tx.Insert("deals", cs.Changes())
    if err != nil {
        return err
    }
    tx.AfterCommit(func() {
        _ = app.PublishCommittedDomainEvent(ctx, "deal.created", rec)
    })
    return nil
})

// Pure-Go SQLite query plan inspection
planRows, err := sqliteEngine.ExplainQueryPlan("SELECT id, title FROM deals WHERE tenant_id = ? AND status = ?", "t1", "open")
// -> SEARCH deals USING INDEX idx_deals_tenant_status (tenant_id=? AND status=?)
```

### 2.4 Single-Port `rawgo-unified` with `CPUExecutionBudget` Fairness

```go
budget := unified.NewCPUExecutionBudget(unified.CPUBudgetOptions{
    MaxWorkers:  4,
    MaxQueue:    16,
    TaskTimeout: 2 * time.Second,
})
defer budget.Close()

// Heavy numerical / Monte-Carlo endpoint sheds overload with 429 Too Many Requests
// while /healthz, auth, and WebSocket heartbeats remain sub-millisecond on the same port.
mux.Handle("/api/calibrate", budget.Middleware(http.HandlerFunc(runHeavyCalibration)))
```

### 2.5 FAPI 2.0 Sender-Constrained `DPoP` (RFC 9449), `PAR` (RFC 9126), Device Flow (RFC 8628) & Vanilla WebCrypto

```go
// Protect an API route with sender-constrained RFC 9449 DPoP proof + cnf.jkt + DPoP-Nonce enforcement.
// Tokens with cnf.jkt presented via Authorization: Bearer are rejected with 401 invalid_token.
app.Router.Get("/api/portfolio", app.RequireDPoP(auth.DPoPResourceOptions{
    RequiredScopes: []string{"portfolio:read"},
    RequireNonce:   true,
})(portfolioHandler))
```

```js
// Browser ESM (@rawgo/frontend/auth/dpop): WebCrypto ECDSA P-256 keypair + automatic DPoP-Nonce retry
import { DPoPClient } from '/_frontend/auth/dpop.js';

const dpop = new DPoPClient({ accessToken });
const res = await dpop.fetch('/api/portfolio');
```

### 2.6 Regulated Settlement Rails (`NACHA ACH` + `ISO 20022`) & `SCRA` `6.00%` / Usury Guardrails

```go
// Encode 94-byte fixed-width NACHA ACH & ISO 20022 pain.001.001.09, then reconcile camt.053.001.08 + R01 returns
rawACH, err := ledger.EncodeNACHA(achFile)
painXML, err := ledger.EncodeISO20022Pain001(creditInit)
stmt, err := ledger.ParseISO20022Camt053(camtXMLBytes)
reconReport, err := ledger.ReconcileSettlementRun(gl, ledger.SettlementReconciliationRequest{
    RunID:                "run-2026-11-14",
    OperatingCashAccount: "asset:operating_cash",
    CashInTransitAccount: "asset:cash_in_transit",
    Servicer:             servicer,
    PendingItems:         pending,
    Statement:            stmt,
    ACHReturns:           returns,
})

// Apply SCRA (50 U.S.C. § 3937) 6.00% active-duty cap with retroactive excess interest forgiveness (never deferred)
scraRes, err := servicer.ApplySCRAProtection(gl, "LN-1001", ledger.SCRAApplicationRequest{
    ActiveDutyStartDate: ordersStart,
    ActiveDutyEndDate:   ordersEnd,
    OrdersReceivedDate:  noticeDate,
    IsMortgage:          false,
})
```

### 2.7 Pure-Go SQLite `v0.5.0`: `ANALYZE` (`sqlite_stat1`), `GENERATED ALWAYS AS` & Online `BackupTo` / `VACUUM INTO`

```sql
CREATE TABLE settlements (
    id INTEGER PRIMARY KEY,
    status TEXT NOT NULL,
    customer_code TEXT NOT NULL,
    gross_cents INTEGER NOT NULL,
    fee_cents INTEGER GENERATED ALWAYS AS ((gross_cents * 1) / 100) STORED,
    net_cents INTEGER GENERATED ALWAYS AS (gross_cents - fee_cents) VIRTUAL
);
CREATE INDEX idx_status_low ON settlements(status);
CREATE INDEX idx_customer_high ON settlements(customer_code);
CREATE INDEX idx_net_virtual ON settlements(net_cents);

ANALYZE; -- populates sqlite_stat1 so planner selects idx_customer_high over idx_status_low
VACUUM INTO 'backups/settlements_snapshot.sqlite'; -- consistent single-file snapshot with zero freelist pages
```

### 2.8 Preemptive Out-of-Process Worker Supervision (`SubprocessExecutionPool`)

```go
// Explicit lifecycle: NewSubprocessExecutionPool spawns 0 OS processes until Start(ctx).
// Non-cooperative infinite CPU loops are preemptively terminated (SIGINT -> SIGKILL -> 504) and respawned.
cfg := unified.DefaultSubprocessPoolConfig(workerBin, "--worker")
cfg.MaxWorkers = 4
cfg.TaskTimeout = 500 * time.Millisecond
pool, err := app.NewSubprocessPool(cfg)
_ = pool.Start(ctx)
app.Router.Post("/api/sandbox/eval", pool.Handler("eval"))
```

---

## 3. Migration Guide (Material Contract Updates)

1. **Starter Auth Routes Use `.Default()` Overridable Registration**:
   - `mvc.New` mounts starter auth endpoints (`/auth/register`, `/auth/login`, `/auth/logout`, `/auth/mfa`, `/auth/email/verify`, `/auth/forgot-password`, `/auth/reset-password`) with `.Default()`. Applications that register their own `app.Router.Post("/auth/login", ...)` replace the starter handler cleanly instead of panicking or requiring opt-out flags.
2. **Immutable Copy-On-Write `ModelQuery` Chaining (`mvc/eloquent_mvc.go`, `primitives/rawmongo`)**:
   - Chaining `base := app.Query("orders").Where("tenant_id", "=", tID)` into `open := base.Where("status", "=", "open")` and `closed := base.Where("status", "=", "closed")` now clones filter/sort/preload slices on write so derived queries never mutate shared base builders.
3. **Lossless Portable Values (`$rawgo_type`) Across Server↔Browser JSON**:
   - `view.EncodePortableState` encodes `int64`/`uint64` outside `±(2^53 - 1)` as `{"$rawgo_type":"int64","value":"..."}` and `view.PortableMoney` as `{"$rawgo_type":"money","amount_minor":"...","currency":"...","scale":2}`. Browser consumers should pass hydration payloads through `revivePortableState(raw)` (automatic inside `hydrateIsomorphicView`) to receive native `BigInt` and `PortableMoney` instances.
4. **OAuth2 Authorization Code Requires PKCE `S256` (RFC 9700)**:
   - `auth.OAuth2Server` rejects `plain` or missing `code_challenge` on Authorization Code requests by default and revokes the entire token family if a rotated refresh token is replayed. Update OAuth2 clients to send `code_challenge_method=S256`.
5. **Canonical View Namespace Separation in `BuildViewManifest()`**:
   - File-backed components (`resources/views/components/stat-card.blade.html`), layouts (`layouts/*`), and partials (`partials/*`) are published in `manifest.views` under their canonical prefixed paths (`"components/stat-card"`, `"layouts/app"`), while `ViewManifestEntry.Components` and `BrowserViewArtifact.Components` list short `<x-...>` names (`["stat-card"]`).
6. **`sdspa.Engine.Wrap` Tunnel & Stream Passthrough**:
   - `sdspa.Engine.Wrap` automatically bypasses response buffering for `CONNECT` (RFC 9297 WebTransport), `Upgrade` handshakes (WebSocket), `text/event-stream` SSE, and explicit `http.Flusher.Flush()` calls, while injecting `<meta name="sdspa-epoch">` into buffered `text/html` documents.

---

## 4. Runnable Showcase Applications & Live Conformance Suite

### 4.1 `examples/isomorphic-studio` (Workflows 1 & 2 — Full-Stack Authenticated Studio + Hybrid Data Outbox)
Exercises shared Blade views (`$user->name`, `$user?->profile?->bio`, `@markdown`, `/_view/manifest`), lossless `int64`/`PortableMoney`, `rawgo-live`, `rawgo-sdspa`, starter/Sanctum/PKCE OAuth2/OIDC auth, permission-scoped `AdminResourceRegistry`, Markdown mail + notification inbox, and SQLite→`rawmongo` transactional outbox + drift `Reconcile` + durable queue recovery.
```sh
cd examples/isomorphic-studio
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```

### 4.2 `examples/enterprise-credit-desk` (Workflows 3 & 4 — Standalone Go + Composed MVC Parity)
Exercises both [`standalone/desk.go`](../examples/enterprise-credit-desk/standalone/desk.go) (zero `mvc` import) and [`main.go`](../examples/enterprise-credit-desk/main.go) (`mvc.App`) over a single `rawgo-unified` port (HTTP + WebSocket + framed TCP + UDP) with Fixed Mortgage + Reg Z APR, CFPB Average Daily Balance & CARD Act 12 CFR 1026.53 revolving credit, ARM + IO + Balloon schedules, NACHA ACH + ISO 20022 `pain.001`/`camt.053` 3-way reconciliation + `R01` NSF reversal (`GET /desk/settlement`), SCRA `50 U.S.C. § 3937` `6.00%` active-duty cap + usury guardrails, GAAP Trial Balance / Balance Sheet / Income Statement, `gaussquad` spline + Brent Z-spread, `tensor` SVD, and `sim` calibration + LHS sweeps under `CPUExecutionBudget`.
```sh
cd examples/enterprise-credit-desk
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run . --demo
```

### 4.3 Live Server↔Browser Conformance & Failure Evidence
[`mvc/isomorphic_live_conformance_test.go`](../mvc/isomorphic_live_conformance_test.go) + [`frontend/tools/test-live-server-conformance.mjs`](../frontend/tools/test-live-server-conformance.mjs) start a real `mvc.App` HTTP + WebSocket server backed by pure-Go SQLite and `MVCLiveStore` and prove:
1. Initial SSR ↔ browser `IsomorphicBladeEngine` normalized DOM equivalence + lossless `9007199254740993` (`int64` / `BigInt`) + `PortableMoney` (`USD 1250.99`) + `@markdown` XSS/URL sanitization + `403` exclusion of `*.server.blade.html` and `admin/*`.
2. Editing `account/overview.blade.html` once on disk advances SHA-256 `source_revision` simultaneously in Go SSR, `/_view/manifest`, and browser `hydrateIsomorphicView` (`409 RAWGO_VIEW_REVISION_MISMATCH` on stale `?rev=`).
3. Corrupted SSR markup recovery, preserved DOM node identity on keyed morph, preserved `<input>` focus + `selectionStart`/`selectionEnd` cursor + pre-hydration user typing, and one-time listener attachment + unmount cleanup.
4. Tiers A–E state precedence (`409 VERSION_CONFLICT` preserves Tier C user draft while updating Tier A to rev 2), same-profile cross-tab sync vs. separate browser profile (`Bob` vs. `Ericson`) isolation, `all_devices` logout session-epoch revocation, and **full server shutdown + restart** proving durable SQLite + `MVCLiveStore` pre-ACK disconnect action retry deduplication (`duplicate_ignored`, `replayed: true`, zero double-apply).

```sh
node frontend/tools/test-live-server-conformance.mjs --selftest
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v -run "^TestIsomorphicLiveServerBrowserConformance$" .
cd mvc && RAWGO_SKIP_NODE=1 CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v -run "^TestIsomorphicLiveServerBrowserConformance$" .
```

### 4.4 `examples/global-fx-treasury` (Flagship Dual-Mode Multi-Currency FX Treasury, CLS Atomic PvP & FAPI 2.0 JAR/RAR/DPoP)
Exercises both [`standalone/treasury.go`](../examples/global-fx-treasury/standalone/treasury.go) (`0` `mvc` imports) and [`main.go`](../examples/global-fx-treasury/main.go) (`mvc.App`) over a single `rawgo-unified` port (`HTTP` + `WebSocket` + `"FXTK "` framed `TCP` + `"FXUDP:"` `UDP`) with 4-currency G10 Nostro books (`USD`, `EUR`, `GBP`, `0`-decimal `JPY`), atomic CLS-style Payment-versus-Payment (`ExecutePvPSettlement`) with zero Herstatt settlement exposure, ISO 20022 `pacs.009.001.08` XML generation/parsing, USD mark-to-market revaluation, SQLite `v0.7.0` cost-based multi-table join reordering + `INDEXED BY` + SQL:2011 `GROUPS` window analytics, isomorphic Go↔JS Blade rendering (`<x-fx-ticket>`, `@markdown`, `$desk->chiefDealer?->name`, lossless `PortableMoney` + `int64`), FAPI 2.0 RFC 9101 JAR + RFC 9126 PAR + RFC 9396 RAR + RFC 9449 DPoP trade authorization (`RequireRARMatch`), Vegas `AdaptiveConcurrencyLimiter`, and `--export-ops-bundle`.
```sh
cd examples/global-fx-treasury
CGO_ENABLED=0 go test -v ./...
CGO_ENABLED=0 go run . --demo
CGO_ENABLED=0 go run . --export-ops-bundle /tmp/fx-treasury-ops
```

### 4.5 Signed Multi-OS Production Ops Bundles (`rawgo deploy-bundle` & `--export-ops-bundle`)
Synthesizes and Ed25519-verifies hardened Linux `systemd` units (`.service` + scheduled hot-backup `.timer`/`.service` with `NoNewPrivileges=yes`, `ProtectSystem=strict`, `MemoryMax`, `CPUQuota`, `LimitNOFILE`), macOS `launchd` `.plist` plists, `0600` `.env.example` templates (`DynamicCertRotator` TLS/mTLS + OTLP telemetry wiring), and `BUNDLE_MANIFEST.json` + `BUNDLE_MANIFEST.json.sig`:
```sh
cd mvc
CGO_ENABLED=0 go run ./cmd/rawgo deploy-bundle --self-test
```

---

## 5. Quiescent `-count=3` Matched Benchmarks & Accuracy Bounds

**Environment**: `Darwin 25.6.0 x86_64`, `Intel(R) Core(TM) i9-9980HK CPU @ 2.40GHz` (8 cores / 16 threads), `go1.27.4 darwin/amd64`, canonical `CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local`, supplemental `node v26.13.0`. All suites executed sequentially one at a time on quiescent hardware (`-benchtime=100ms -count=3`); values below report the **3-run median**.

### 5.1 Frontend Browser ESM Bundle Sizes (`gzipSync` level 9) & JS Runtime Medians ([`bench-isomorphic-hydration.mjs`](../frontend/tools/bench-isomorphic-hydration.mjs))

| Browser ESM Module | Raw Size | Gzipped (`level=9`) |
| :--- | ---: | ---: |
| `IsomorphicBladeEngine.js` | `138,586 B` (`135.34 KiB`) | `26,605 B` (`25.98 KiB`) |
| `frontend/sdspa/index.js` | `56,479 B` (`55.16 KiB`) | `13,044 B` (`12.74 KiB`) |
| `MarkdownRenderer.js` | `25,131 B` (`24.54 KiB`) | `6,027 B` (`5.89 KiB`) |
| `hydrateBladeView.js` | `18,358 B` (`17.93 KiB`) | `4,927 B` (`4.81 KiB`) |
| `StatePrecedence.js` | `5,586 B` (`5.46 KiB`) | `1,978 B` (`1.93 KiB`) |
| `PortableValues.js` | `6,853 B` (`6.69 KiB`) | `1,877 B` (`1.83 KiB`) |
| **Total (All 6 Modules)** | **`250,993 B` (`245.11 KiB`)** | **`54,458 B` (`53.18 KiB`)** |

| JS Isomorphic Benchmark (`n=400..2000` / run, 3-run median) | Throughput (`ops/sec`) | `p50` | `p95` | `p99` |
| :--- | ---: | ---: | ---: | ---: |
| `cold_blade_compile_and_render` | `3,240 ops/s` | `284.60 µs` | `499.46 µs` | `630.97 µs` |
| `warm_blade_cached_render` | `5,843 ops/s` | `163.87 µs` | `262.25 µs` | `368.04 µs` |
| `markdown_commonmark_sanitized_render` | `11,314 ops/s` | `77.95 µs` | `122.34 µs` | `222.61 µs` |
| `portable_values_and_state_precedence` | `171,881 ops/s` | `4.23 µs` | `7.52 µs` | `23.61 µs` |
| `isomorphic_dom_hydration` | `2,034 ops/s` | `439.67 µs` | `735.54 µs` | `893.32 µs` |
| `reactive_signal_morph_rerender` | `3,458 ops/s` | `262.17 µs` | `439.70 µs` | `553.83 µs` |

### 5.2 Go Server View Compilation, Markdown & Cache Footprint ([`primitives/view/upgrade4_bench_test.go`](../primitives/view/upgrade4_bench_test.go))

| Benchmark (`-count=3` median) | Latency (`ns/op`) | Throughput / Custom Metric | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | ---: | ---: | ---: |
| `BenchmarkBladeColdCompileAndRender-16` | `99,431 ns/op` | `10.23 MB/s` | `53,990 B/op` | `402` |
| `BenchmarkBladeWarmCachedRender-16` | `55,738 ns/op` | `18.25 MB/s` | `39,675 B/op` | `259` |
| `BenchmarkBladeWarmPreparsedASTRender-16` | `43,000 ns/op` | `23.65 MB/s` (**2.31x** vs. cold) | `26,912 B/op` | `218` |
| `BenchmarkMarkdownRenderSanitizedUntrusted-16` | `23,822 ns/op` | `36.31 MB/s` | `20,148 B/op` | `211` |
| `BenchmarkMarkdownRenderSanitizedTrusted-16` | `24,409 ns/op` | `35.44 MB/s` | `17,874 B/op` | `211` |
| `BenchmarkPortableStateEncodeLossless-16` | `34,876 ns/op` | `22.34 MB/s` | `25,898 B/op` | `445` |
| `BenchmarkPortableStateRoundTripLossless-16` | `22,645 ns/op` | `12.23 MB/s` | `13,470 B/op` | `226` |
| `BenchmarkTemplateCacheFootprint100-16` | `74,318 ns/op` | **`14,038 B/tpl` (`1,371 KiB` / 100 tpls)** | `44,708 B/op` | `270` |

### 5.3 ORM vs. Lower-Level SQL/Driver Baselines on Matched 500-Row Dataset (`20`-Row Page)

| Suite & Benchmark (`-count=3` median) | Latency (`ns/op`) | Memory (`B/op`) | Allocs (`allocs/op`) | Engineering Comparison |
| :--- | ---: | ---: | ---: | :--- |
| `sqlite`: `IndexedSearchPage20` (`database/sql`) | `201,186 ns/op` | `361,192 B/op` | `3,617` | **2.88x faster**, **2.67x less RAM** than unindexed scan |
| `sqlite`: `PreparedIndexedSearchPage20` | `213,822 ns/op` | `361,232 B/op` | `3,619` | Prepared B-Tree index range search |
| `sqlite`: `EngineDirectIndexedPage20` | `205,178 ns/op` | `365,424 B/op` | `3,769` | Direct `sqlite.Engine` parity with `database/sql` |
| `sqlite`: `UnindexedScanPage20` | `578,657 ns/op` | `964,274 B/op` | `7,413` | Full table `SCAN` baseline |
| `store`: `LowLevelReadTxPage20` | `35,081 ns/op` | `26,272 B/op` | `170` | Raw `WithReadTx` baseline |
| `store`: `ORMModelQueryPage20` | `115,203 ns/op` | `73,343 B/op` | `747` | Typed `ModelQuery` hydration (`+80.1 µs` vs. raw map scan) |
| `store`: `ORMModelQueryWithPreloadPage20` | `222,962 ns/op` | `128,521 B/op` | `1,770` | Batch `IN` eager preload (`2` queries total, zero N+1) |
| `store`: `ChangesetValidationOnly` | `1,069 ns/op` | `760 B/op` | `8` | Sub-2µs typed casting + constraint validation |
| `store`: `StagedTxLowLevelUpdate` | `3,220 ns/op` | `1,767 B/op` | `20` | In-tx staged update |
| `store`: `StagedTxORMChangesetPatch` | `41,111 ns/op` | `25,457 B/op` | `322` | Full `Changeset` + lifecycle hooks + staged write |
| `store`: `DurableCommitWithAfterCommit` | `78,245,176 ns/op` | `4,353,080 B/op` | `78,187` | Dominated by real macOS APFS `F_FULLFSYNC` WAL flush |
| `rawmongo`: `DriverFindRawBSONPage20` | `183,760 ns/op` | `70,696 B/op` | `1,007` | Loopback wire TCP `OP_MSG` raw `bson.D` baseline |
| `rawmongo`: `DriverFindStructDecodePage20` | `220,727 ns/op` | `78,931 B/op` | `1,114` | Loopback wire TCP typed struct decode |
| `rawmongo`: `ORMModelQueryPage20` | `252,468 ns/op` | `91,241 B/op` | `1,255` | Only **`+14.4%`** over raw struct decode |
| `rawmongo`: `ORMModelQueryWithEagerRelationsPage20` | `2,666,323 ns/op` | `153,543 B/op` | `2,191` | Batch `$in` relation preload over loopback TCP |

### 5.4 Scientific Computing Factorizations, Accuracy (`err_mach_eps`) & Parallel Scaling ([`primitives/tensor/upgrade10_scicomp_bench_test.go`](../primitives/tensor/upgrade10_scicomp_bench_test.go))

| Benchmark (`-count=3` median) | Latency (`ns/op`) | Relative Residual (`err_mach_eps`) | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | ---: | ---: | ---: |
| `PivotedLU_64x64` | `151,378 ns/op` | `24.00 ε` (`~5.3e-15`) | `76,912 B/op` | `146` |
| `PivotedLU_128x128` | `1,072,793 ns/op` | `56.00 ε` (`~1.2e-14`) | `284,016 B/op` | `274` |
| `Cholesky_64x64` | `127,640 ns/op` | `16.27 ε` (`~3.6e-15`) | `73,296 B/op` | `139` |
| `Cholesky_128x128` | `683,224 ns/op` | `28.98 ε` (`~6.4e-15`) | `276,817 B/op` | `267` |
| `HouseholderQR_64x64` | `770,372 ns/op` | `48.55 ε` (`~1.1e-14`) | `123,424 B/op` | `261` |
| `HouseholderQR_128x128` | `6,120,432 ns/op` | `86.30 ε` (`~1.9e-14`) | `477,344 B/op` | `517` |
| `GolubKahanSVD_64x64` | `2,228,345 ns/op` | `803.1 ε` (`~1.8e-13`) | `242,112 B/op` | `512` |
| `GolubKahanSVD_128x128` | `19,954,364 ns/op` | `2,819 ε` (`~6.3e-13`) | `945,344 B/op` | `1,024` |
| `BatchLinearSolve_64x64_Sequential` | `161,326 ns/op` | `0.0 max_abs_err` (`< 1e-12`) | `77,103 B/op` | `146` |
| `BatchLinearSolve_64x64_Parallel` | `47,945 ns/op` | **3.36x speedup** | `77,114 B/op` | `146` |
| `PrefactoredBatchSolve_128x128_Sequential` | `79,939 ns/op` | `0.0 max_abs_err` (`< 1e-12`) | `6,144 B/op` | `6` |
| `PrefactoredBatchSolve_128x128_Parallel` | `9,008 ns/op` | **8.87x speedup** | `6,144 B/op` | `6` |

### 5.5 `rawgo-unified` Shared-Port Multiplexing & Saturated `CPUExecutionBudget` Fairness ([`primitives/unified/upgrade13_load_bench_test.go`](../primitives/unified/upgrade13_load_bench_test.go))

| Benchmark (`-count=3` median) | Latency (`ns/op`) | Control-Plane / Tail Metrics | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | ---: | ---: | ---: |
| `DirectHTTPServer` (`net/http.Server` baseline) | `80,945 ns/op` | `1.57 MB/s` | `6,935 B/op` | `78` |
| `UnifiedSharedPortHTTP` (sniffed + routed) | `85,948 ns/op` | `+6.2%` (`+5.0 µs`) vs. direct `net/http` | `8,045 B/op` | `88` |
| `UnifiedSharedPortWebSocket` | `83,173 ns/op` | `3.05 MB/s` | `5,048 B/op` | `47` |
| `UnifiedSharedPortCustomFramedTCP` | `19,816 ns/op` | `12.92 MB/s` (**zero-alloc hot path**) | **`0 B/op`** | **`0`** |
| `UnifiedSharedPortUDP` | `616,984 ns/op` | `0.41 MB/s` | `2,610 B/op` | `42` |
| `UnifiedCPUBudgetFairness` (`/healthz` while CPU pool saturated) | `106,004 ns/op` | **`p50=88.72 µs`, `p95=225.8 µs`, `p99=360.7 µs`**, `2,658` `429` sheds | `25,186 B/op` | `266` |

### 5.6 Increment 3 Capability Benchmarks: FAPI 2.0 `DPoP`, NACHA / ISO 20022 Rails, `sqlite v0.5.0` `ANALYZE` & `SubprocessExecutionPool`

| Suite & Benchmark (`-count=3` median) | Latency (`ns/op`) | Throughput / Engineering Comparison | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | :--- | ---: | ---: |
| `auth`: `ComputeJWKThumbprintSHA256-16` | `1,665 ns/op` | RFC 7638 canonical JWK SHA-256 thumbprint (`cnf.jkt`); `frontend/auth/dpop.js`: `12.36 KiB` raw / **`3.70 KiB` gzipped** | `416 B/op` | `7` |
| `auth`: `VerifyDPoPProofES256-16` | `83,982 ns/op` | Full RFC 9449 P-256 ECDSA + JWK `jkt` + `htm`/`htu`/`iat`/`ath` + HMAC `DPoP-Nonce` | `5,683 B/op` | `81` |
| `ledger`: `EncodeParseNACHA100Entries-16` | `66,075 ns/op` | 100-entry 94-byte fixed-width NACHA ACH encode + ABA mod-10 + EntryHash parse | `61,469 B/op` | `329` |
| `ledger`: `ReconcileCamt053Statement100-16` | `7,474,486 ns/op` | 100-entry ledger seed + ISO 20022 `camt.053.001.08` XML parse + 3-way reconciliation | `2,678,374 B/op` | `45,742` |
| `sqlite v0.5.0`: `V050QueryBeforeAnalyze-16` | `5,192,245 ns/op` | Uninformed planner chooses first low-selectivity `idx_status_low` (`500` rows/val) | `9,430,249 B/op` | `58,383` |
| `sqlite v0.5.0`: `V050QueryAfterAnalyze-16` | `93,403 ns/op` | `sqlite_stat1` chooses `idx_customer_high`: **`55.59x` faster, `122.0x` less RAM, `57.86x` fewer allocs** | `77,312 B/op` | `1,009` |
| `unified`: `SubprocessWarmWorkerRoundTrip-16` | `18,284 ns/op` | `14.00 MB/s` warm `"RWKP"` `stdio` OS process round-trip (**`1` alloc = `128 B` response slice**) | `128 B/op` | `1` |

### 5.7 Increment 4 (`mvc/v0.6.0`) Capability Benchmarks: RFC 8705 `mTLS` & OpenID `CIBA`, ISO 20022 `pacs.008`/`pacs.002`/`pacs.004` Instant Clearing, `sqlite v0.6.0` Partial/Covering Indexes & `SubprocessResourceProfile`

| Suite & Benchmark (`-count=3` median) | Latency (`ns/op`) | Throughput / Engineering Comparison | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | :--- | ---: | ---: |
| `auth v0.5.0`: `ComputeCertThumbprintSHA256-16` | `1,243 ns/op` | RFC 8705 DER X.509 SHA-256 `cnf["x5t#S256"]`; `frontend/auth/ciba.js`: `11.38 KiB` raw / **`3.59 KiB` gzipped** | `96 B/op` | `2` |
| `auth v0.5.0`: `VerifyMTLSCertBoundToken-16` | `8,695 ns/op` | RFC 8705 X.509 thumbprint + RFC 9068 `at+jwt` + constant-time `x5t#S256` PoP check | `2,644 B/op` | `27` |
| `auth v0.5.0`: `CIBABackchannelPollLifecycle-16` | `35,947 ns/op` | OpenID CIBA Core 1.0 `bc-authorize` + consumption approval + `/oauth/token` exchange | `18,022 B/op` | `135` |
| `ledger v0.3.0`: `EncodeParsePacs008-16` | `101,179 ns/op` | ISO 20022 `pacs.008.001.08` FedNow/RTP XML encode + ABA mod-10 / UETR / minor-unit parse | `29,750 B/op` | `638` |
| `ledger v0.3.0`: `InstantPaymentRailFinalityLifecycle-16` | `88,895 ns/op` | Prefunded reserve hold -> `pacs.008` -> `pacs.002` `ACSC` finality -> double-entry GL clearing | `35,052 B/op` | `406` |
| `sqlite v0.6.0`: `V060NonCoveringIndexScan-16` | `5,161,238 ns/op` | Non-covering secondary index scan requiring per-row Table B-Tree lookups | `8,600,345 B/op` | `106,604` |
| `sqlite v0.6.0`: `V060CoveringIndexOnlyScan-16` | `437,675 ns/op` | `USING COVERING INDEX` (`0` Table B-Tree lookups): **`11.79x` faster, `14.22x` less RAM, `26.89x` fewer allocs** | `604,964 B/op` | `3,965` |
| `sqlite v0.6.0`: `V060FullIndexInsert-16` | `17,276,079 ns/op` | Full secondary index maintenance across all inserted rows | `37,734,400 B/op` | `284,591` |
| `sqlite v0.6.0`: `V060PartialIndexSparseInsert-16` | `5,109,337 ns/op` | `WHERE` partial index (`5%` sparse match): **`3.38x` faster, `2.79x` less RAM, `3.91x` fewer allocs** | `13,522,161 B/op` | `72,733` |
| `unified v0.5.0`: `SubprocessIsolatedProfileRoundTrip-16` | `17,482 ns/op` | `18.31 MB/s` warm worker with `-pgid` group + `0700` isolated `TMPDIR` + child OS `RLimit`s | `160 B/op` | `1` |

### 5.8 Increment 5 (`mvc/v0.7.0`), Production Ops Bundle (`deploy v0.3.0`) & Flagship Global FX Treasury Benchmarks

| Suite & Benchmark (`-count=3` median) | Latency (`ns/op`) | Throughput / Engineering Comparison | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | :--- | ---: | ---: |
| `auth v0.6.0`: `VerifyJARRequestObject-16` | `115,803 ns/op` | RFC 9101 `oauth-authz-req+jwt` ECDSA P-256 JWKS verification + `iss`/`aud`/`exp`/`jti` checks; `frontend/auth/rar_jar.js`: `24.31 KiB` raw / **`6.44 KiB` gzipped** | `12,993 B/op` | `222` |
| `auth v0.6.0`: `ParseAndNarrowRAR-16` | `7,046 ns/op` | RFC 9396 `authorization_details` strict JSON parse + depth/size bounds + subset narrowing | `3,904 B/op` | `79` |
| `auth v0.6.0`: `JARPARRARDPoPLifecycle-16` | `784,452 ns/op` | Full FAPI 2.0 `ES256` JAR + `/oauth/par` + consent RAR narrowing + DPoP `/oauth/token` + RAR resource guard | `160,092 B/op` | `1,640` |
| `ledger v0.4.0`: `EncodeParsePacs009-16` | `73,852 ns/op` | ISO 20022 `pacs.009.001.08` Financial Institution Credit Transfer XML encode + BIC/UETR/minor-unit parse | `25,211 B/op` | `518` |
| `ledger v0.4.0`: `AtomicPvPFXSettlement-16` | `193,659 ns/op` | Quote issue + `math/big` IEEE-754 banker's rounding + Nostro hold + atomic CLS PvP + outbound `pacs.009` | `73,461 B/op` | `975` |
| `sqlite v0.7.0`: `V070PinnedCrossJoinBaseline-16` | `78,723,970 ns/op` | Lexical `CROSS JOIN` (`2,000 × 500 × 250` schema, identical 8-row output) | `100,158,616 B/op` | `1,151,839` |
| `sqlite v0.7.0`: `V070CostBasedJoinReordering-16` | `409,462 ns/op` | `sqlite_stat1` DP join reordering: **`192.26x` faster, `170.27x` less RAM, `149.49x` fewer allocs** | `588,243 B/op` | `7,705` |
| `sqlite v0.7.0`: `V070GroupsWindowFrame-16` | `1,028,820 ns/op` | SQL:2011 `GROUPS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE TIES` across 240 peer-grouped rows | `1,347,113 B/op` | `6,138` |
| `unified v0.6.0`: `AdaptiveConcurrencyVegasAcquireRelease-16` | `258.7 ns/op` | RTT-driven TCP Vegas concurrency control fast-path acquire + EWMA sample release | `32 B/op` | `2` |
| `unified v0.6.0`: `AdaptiveConcurrencyGradient2AcquireRelease-16` | `264.1 ns/op` | Short/long EWMA RTT `Gradient2` concurrency control acquire + release | `32 B/op` | `2` |
| `deploy v0.3.0`: `DynamicCertRotatorGetCertificate-16` | `0.7189 ns/op` | Lock-free `atomic.Pointer` zero-downtime TLS 1.3 / mTLS certificate lookup (**zero allocations**) | **`0 B/op`** | **`0`** |
| `global-fx-treasury`: `PvPAndBlotterRender-16` | `817,487 ns/op` | 4-currency `PortableMoney` + `int64` wire state + `<x-fx-ticket>` Blade component + `@markdown` render | `201,662 B/op` | `1,703` |

### 5.9 Increment 6 (`mvc/v0.8.0`): `sqlite v0.8.0` (`sqlite_stat4`, `AUTOMATIC COVERING INDEX`, `FTS5`), `auth v0.7.0` (`JWS-in-JWE`, `SD-JWT` / OpenID4VCI, WebAuthn `prf`), `ledger v0.5.0` (`camt.053`/`camt.054` & BCBS 248 Intraday Stress) & `unified v0.7.0` (`cgroup v2` Telemetry)

| Suite & Benchmark (`-count=3` median) | Latency (`ns/op`) | Throughput / Engineering Comparison | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | :--- | ---: | ---: |
| `sqlite v0.8.0`: `V080Stat1BlindSkewBaseline-16` | `288,243,088 ns/op` | `sqlite_stat1`-only average cardinality (`avgEq=167 < 250`) scans `9,941` skewed `'ARCHIVED'` rows | `344,486,312 B/op` | `3,549,927` |
| `sqlite v0.8.0`: `V080Stat4SkewAwareSelectivity-16` | `7,088,921 ns/op` | `sqlite_stat4` histogram switches to `idx_skew_region` (`250` lookups): **`40.66x` faster, `38.00x` less RAM, `38.51x` fewer allocs** | `9,064,565 B/op` | `92,186` |
| `sqlite v0.8.0`: `V080UnindexedNestedLoopBaseline-16` | `185,045,841 ns/op` | `400 × 800` unindexed join (`NOT INDEXED` suppressing automatic index: `320,000` evaluations) | `40,092,208 B/op` | `651,403` |
| `sqlite v0.8.0`: `V080AutomaticCoveringIndexJoin-16` | `2,100,951 ns/op` | Transient `AUTOMATIC COVERING INDEX` hash lookup: **`88.08x` faster, `21.73x` less RAM, `46.89x` fewer allocs** | `1,844,814 B/op` | `13,892` |
| `sqlite v0.8.0`: `V080FTS5NearProximitySearch-16` | `3,912,340 ns/op` | `FTS5` `NEAR(distributed consensus, 3)` + `bm25()` + `UNINDEXED` payload across `600` docs | `5,004,965 B/op` | `57,001` |
| `auth v0.7.0`: `EncryptDecryptJAREcdhESA256GCM-16` | `153,639 ns/op` | RFC 9101 `JWS-in-JWE` (`ECDH-ES` P-256 + `A256GCM`) encrypt + decrypt; `frontend/auth/jwe_sdjwt_passkey.js`: `35,815 B` raw / **`8,749 B` gzipped** | `16,826 B/op` | `148` |
| `auth v0.7.0`: `IssueAndVerifySDJWTWithKeyBinding-16` | `329,908 ns/op` | RFC 9901 `dc+sd-jwt` issuance + decoy + selective disclosure + `kb+jwt` `sd_hash` verification | `63,276 B/op` | `788` |
| `auth v0.7.0`: `WebAuthnPRFSaltAndHKDF-16` | `2,603 ns/op` | WebAuthn Level 3 `ComputeWebAuthnPRFSalt` + RFC 5869 `DeriveWebAuthnPRFKey` (`HKDF-SHA-256`) | `1,401 B/op` | `19` |
| `ledger v0.5.0`: `EncodeParseCamt054-16` | `1,035,939 ns/op` | 25-entry ISO 20022 `camt.054.001.08` intraday debit/credit XML encode + UETR/minor-unit parse | `156,997 B/op` | `3,101` |
| `ledger v0.5.0`: `ReconcileNostroCamt053-16` | `423,341 ns/op` | 100-entry booked Nostro `camt.053.001.08` UETR + reference reconciliation | `224,416 B/op` | `1,263` |
| `ledger v0.5.0`: `SimulateIntradayLiquidityBCBS248-16` | `75,089 ns/op` | Basel III BCBS 248 intraday liquidity stress simulation (`240` events, `600` 1-min buckets) | `44,712 B/op` | `753` |
| `unified v0.7.0`: `ProbeAndParseCgroupV2Telemetry-16` | `125,825 ns/op` | `memory.peak` + `memory.events` + `cpu.stat` + `pids.events` leaf cgroup v2 telemetry parse | `4,888 B/op` | `39` |
| `global-fx-treasury`: `PvPAndBlotterRender-16` (`v0.8.0`) | `1,633,795 ns/op` | 4-currency Nostro + `camt.053`/`camt.054` + BCBS 248 + `sqlite v0.8.0` + Blade `<x-fx-ticket>` render | `201,857 B/op` | `1,703` |

---

## 6. Supported Contracts, Explicit Scope Disclosures & Remaining Boundaries

1. **Pure-Go SQLite (`primitives/sqlite` `v0.8.0`)**:
   - Implements SQLite file format v3 (`readVersion=1/2, writeVersion=1/2`), B-Tree tables/indexes, `WITHOUT ROWID`, `ANALYZE` (`sqlite_stat1` average cardinality + `sqlite_stat4` multi-column sample histograms stored as authentic SQLite3 Serial-Type Record `BLOB`s for skew-aware equality and range selectivity + multi-table DP join reordering for `<= 8` tables and greedy ordering for `> 8` tables while pinning explicit `CROSS JOIN` and `OUTER JOIN` boundaries), `AUTOMATIC COVERING INDEX` transient per-query equi-join hash lookup indexes (`SEARCH <tbl> USING AUTOMATIC COVERING INDEX (<cols>)`), `INDEXED BY <idx>` / `NOT INDEXED` query hints across `SELECT`/`UPDATE`/`DELETE`, SQL:2011 `GROUPS` window frames alongside `ROWS`/`RANGE` + `PERCENT_RANK()` / `CUME_DIST()` / `EXCLUDE` (`NO OTHERS`, `CURRENT ROW`, `GROUP`, `TIES`), Partial Indexes (`CREATE [UNIQUE] INDEX ... WHERE <expr>` with sound predicate subsumption), Expression Indexes (`CREATE INDEX ... ON tbl(<expr>)`), Covering Index-Only Scans (`USING COVERING INDEX` with `0` Table B-Tree lookups), `GENERATED ALWAYS AS (<expr>) [VIRTUAL | STORED]`, online hot snapshots (`Engine.BackupTo`, `VACUUM INTO 'path'`, and `mvc` `StartScheduledHotBackup`), JSON scalar/aggregate/TVF functions (`json_each`, `json_tree`), `FTS5` (including `UNINDEXED` columns, `NEAR(q1 q2 ..., N)` proximity search, `^` initial-token column anchor, and `'rebuild'` / `'integrity-check'` / `'optimize'` control commands), Guttman `R-Tree` shadow tables, `EXPLAIN QUERY PLAN`, nested `SAVEPOINT` DDL/DML rollback, rollback journals, and `<db>-wal` Write-Ahead Logging (verified bidirectionally against `/usr/bin/sqlite3` `v3.51.0` `PRAGMA integrity_check == "ok"`). Does not implement sort-merge joins, C-SQLite cross-process `-shm` `mmap` wal-index shared memory, or multi-node distributed consensus over external SQLite files.
2. **Hybrid SQL + Document Consistency (`mvc/hybrid_data_outbox_mvc.go`)**:
   - Uses single-primary transactional durability in SQLite (`HybridOutboxManager`) paired with idempotent `rawmongo` projection workers and deterministic drift `Reconcile()`, rather than cross-engine two-phase commit (2PC) across independent SQL and MongoDB servers.
3. **OAuth2 / OIDC, FAPI 2.0, RFC 8705 `mTLS`, OpenID `CIBA`, RFC 9101 Signed & JWE-Encrypted `JAR`, RFC 9396 `RAR`, RFC 9901 `SD-JWT` / OpenID4VCI & WebAuthn Level 3 `prf` (`primitives/auth` `v0.7.0`, `@rawgo/frontend@1.6.0`)**:
   - Implements RFC 6749 / RFC 9700 Authorization Code + mandatory PKCE (`S256`), RFC 9101 Signed & JWE-Encrypted Authorization Requests (`JAR` `ES256`/`RS256`/`EdDSA` + nested `JWS-in-JWE` Compact JWE `RSA-OAEP-256`, `ECDH-ES`, `ECDH-ES+A256KW` over `P-256` & `X25519` with `A256GCM` across `/oauth/authorize`, `/oauth/par`, and `/oauth/bc-authorize`, opt-in `RequireEncryptedRequestObject`, JWKS `use: "enc"`, and browser WebCrypto `encryptJARRequestObject`), RFC 9901 Selective-Disclosure JWT (`dc+sd-jwt` / `vc+sd-jwt`, salted disclosures, decoy `_sd` digests, `kb+jwt` holder Key-Binding `sd_hash` verification, `RequireSDJWTClaims`, and browser `createSDJWTPresentation`) + OpenID4VCI Credential Issuer (`/.well-known/openid-credential-issuer`, `POST /oauth/nonce`, `POST /oauth/credential`, `openid4vci-proof+jwt`), WebAuthn Level 3 `prf` extension (`ComputeWebAuthnPRFSalt`, `DeriveWebAuthnPRFKey`, `extensions.prf`) & Passkey Conditional UI (`BeginConditionalPasskeyLogin`, `mediation: "conditional"`), RFC 9396 `RAR`, RFC 9449 `DPoP` (`cnf.jkt` + `DPoP-Nonce`), RFC 8705 `mTLS` (`cnf["x5t#S256"]`), OpenID Connect CIBA Core 1.0, RFC 9126 `PAR`, RFC 8628 Device Grant, RFC 7591 `DCR`, Refresh Token rotation, Client Credentials, RFC 7009 Revocation, RFC 7662 Introspection, and unified Discovery / JWKS. External remote HTTP `request_uri` dereferencing (prohibited to prevent SSRF; only server-issued `urn:ietf:params:oauth:request_uri:*` PAR URIs are accepted), OpenID4VP cross-device QR transport, hardware HSM / PKCS#11 key custody, and external FIDO2 enterprise attestation roots remain outside in-repo scope.
4. **Financial Accounting, Batch/Instant Clearing, Multi-Currency FX PvP, Nostro `camt.053`/`camt.054` Reconciliation & Basel III BCBS 248 Intraday Stress (`primitives/ledger` `v0.5.0`)**:
   - Implements deterministic minor-unit (`int64`) double-entry accounting, GAAP Trial Balance / Balance Sheet / Income Statement, Appendix J Regulation Z actuarial APR solver, CFPB Average Daily Balance & CARD Act `12 CFR § 1026.53` revolving credit, 94-byte NACHA ACH (`PPD`/`CCD`/`WEB` + `R01`..`R29` returns), ISO 20022 `pain.001.001.09`, `camt.053.001.08` Nostro statement encoder/parser + multi-currency `FXTreasuryDesk.ReconcileNostroStatement` (UETR/reference matching, in-transit tracking, fee/interest/break suspense posting, Day-1 → Day-2 clearing), `camt.054.001.08` intraday debit/credit advice ingestion (`IngestIntradayCamt054`), Basel III BCBS 248 intraday liquidity stress simulation (`SimulateIntradayLiquidity` & `SimulateNostroIntradayStress`: daily max/min net cumulative position, time-specific obligation breaches, credit-line haircuts, inbound funding delays, counterparty default shocks, and survival horizon), FedNow (`"FDW"`) & TCH RTP (`"RTP"`) `pacs.008`/`pacs.002`/`pacs.004` instant rails, ISO 20022 `pacs.009.001.08` + atomic CLS-style `ExecutePvPSettlement`, MTM `RevaluePositions`, and SCRA `6.00%` / usury guardrails. Live SWIFT Alliance / CLS / FedLine / FedNow / TCH network connectivity and jurisdiction-specific legal counsel sign-off remain operational responsibilities of the deploying institution.
5. **In-Process `CPUExecutionBudget`, RTT `AdaptiveConcurrencyLimiter` & OS / Delegated Linux `cgroup v2` `SubprocessExecutionPool` (`primitives/unified` `v0.7.0`)**:
   - `CPUExecutionBudget` bounds cooperative goroutine pools in-process; `AdaptiveConcurrencyLimiter` (`AlgorithmVegas` & `AlgorithmGradient2`) dynamically adjusts in-flight concurrency from smoothed queueing RTT samples (`429` + `Retry-After` on overload); and `SubprocessExecutionPool` supervises isolated OS child processes over bounded `"RWKP"` `stdio` frames with `SubprocessResourceProfile` (`-pgid` whole-tree preemption, `0700` `TMPDIR` cleanup, `CleanEnv` + `AllowedEnvKeys`, portable OS `RLimit`s, and opt-in Linux `cgroup v2` top-down `cgroup.subtree_control` delegation, `memory.high` / `memory.max` / `memory.swap.max` / `cpu.max` / `pids.max` limits, `memory.peak` / `memory.events` / `cpu.stat` / `pids.events` pressure & throttle telemetry, Linux 5.14+ `cgroup.kill` atomic termination, and `ProbeLinuxCgroupV2Hierarchy`). On macOS/Darwin (`Darwin 25.6.0 x86_64` verification host), synthetic multi-level `cgroup v2` sysfs hierarchies and `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go test -c` cross-compilation are verified locally while live kernel `cgroup2` controller enforcement executes on Linux (`subprocess_cgroup_linux_test.go`, `scripts/qualify_linux_host.sh`, and `.github/workflows/qualification.yml`). Kernel `seccomp-bpf` syscall filters and user/mount namespaces remain outside stdlib supervision.
6. **Production Deployment Bundles & Zero-Downtime TLS/mTLS Rotation (`primitives/deploy` `v0.3.0`)**:
   - Provides lock-free `DynamicCertRotator` (`tls.Config.GetCertificate` / `GetClientCertificate` + optional fsnotify-free file polling), `PruneSnapshotFiles` retention enforcement, and Ed25519-signed `SynthesizeProductionBundle` / `VerifyProductionBundle` (`systemd` `.service` + hot-backup `.timer`/`.service`, `launchd` `.plist`, `0600` `.env.example`, OTLP env wiring). `primitives/deploy` intentionally remains offline-deterministic and does not embed a network ACME client (certificate issuance stays external or in `primitives/acme`, feeding rotated PEM files into `DynamicCertRotator`).
7. **Measurement Uncertainty**:
   - Loopback benchmarks exclude WAN RTT and TLS handshake setup; durable `store` commits reflect macOS APFS `fsync` latency on the host NVMe controller (`~76–81 ms`), which varies across Linux `ext4`/`xfs` and enterprise battery-backed NVMe drives.
