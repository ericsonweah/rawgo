# Part II — Composition Spectrum: Standalone Go, `mvc/core`, 8 Domain Packs & Full-Stack `mvc`

[← Part I: Foundations & Boundaries](PART_I_FOUNDATIONS_AND_BOUNDARIES.md) | [Portal (`INDEX.md`)](INDEX.md) | [Next: Part III — Isomorphic Blade, Live & Vanilla ESM →](PART_III_ISOMORPHIC_BLADE_LIVE_AND_VANILLA_ESM.md)

RawGo treats **standalone ordinary-Go composition** and **opinionated MVC composition** as first-class citizens. Because `mvc` (`v1.13.0`), `mvc/core`, and `mvc/packs/*` compose standalone primitives exclusively through their supported public APIs—never via private forks or hidden internal packages—engineering teams can pick the exact weight class a service requires and move along the spectrum without rewriting domain logic.

---

## 2.1 Choosing Your Composition Tier

| Dimension | Tier 1: Standalone Primitives | Tier 2: `mvc/core` Kernel | Tier 3: `mvc/core` + Domain Packs | Tier 4: Root `mvc.App` (`v1.13.0`) |
| :--- | :--- | :--- | :--- | :--- |
| **Go Import Path** | `github.com/ericsonweah/rawgo/primitives/<name>` | `github.com/ericsonweah/rawgo/mvc/core` | `mvc/core` + `mvc/packs/{admin,ai,commerce,data,...}` | `github.com/ericsonweah/rawgo/mvc` |
| **Primitives Compiled** | `1..N` chosen explicitly | **20** essential web/app primitives | `20` + pack-selected (**`112`** across core+6 packs; **`128`** across core+7 packs; **`132`** across all 8 packs) | All **301** primitives (`IntegratedPrimitives()`) |
| **Go 1.27 Module Pruning** | Minimal (`0` `require` per primitive) | Fast cold compile via lazy pruning | Pay only for attached domain packs | Kitchen-sink sovereign monolith |
| **Lifecycle Contract** | Direct `Open` / `Start` / `Close` | `core.New` → `Start(ctx)` → `Shutdown(ctx)` | Automatic `Extension.Attach/Start/Shutdown` | Full `mvc.New` → `Start(ctx)` → `Shutdown(ctx)` |
| **Ideal Workload** | CLI daemons (`rawx-ops`), sidecars (`admin-showcase`), embedded libraries | SaaS web apps, REST/HTML APIs, portals | Multilingual publishing (`sovereign-press`), AI/MCP agents, FinTech desks, SQLite+OLAP+FST/CSA apps | Flagship multi-protocol platforms (`opsboard`, `global-fx-treasury`, `epistemic-quant-lab`) |

```mermaid
flowchart LR
    T1["Tier 1: Standalone Primitives (1..N modules, 0 MVC)"]
    T2["Tier 2: mvc/core (20-Primitive Web/App Kernel)"]
    T3["Tier 3: mvc/core + 1..8 Domain Packs (112 across 6 packs / 128 across 7 / 129 Active Primitives with admin)"]
    T4["Tier 4: Full-Stack mvc.App v1.13.0 (All 301 Primitives)"]

    T1 -->|"Add opinionated HTTP/Auth/Session/Queue wiring"| T2
    T2 -->|"Attach core.Extension packs on demand"| T3
    T3 -->|"Pre-wire full 301-primitive sovereign runtime"| T4
```

---

## 2.2 Inside the 20-Primitive `mvc/core` Kernel

`github.com/ericsonweah/rawgo/mvc/core` (`mvc/core/core.go`) wires the **20 foundational web and application primitives** (kept strictly untouched at `20` across all `v1.x` releases) with HKDF key derivation (`APP_SECRET` + rotation ring `APP_PREVIOUS_SECRET`), `/livez` and `/readyz` probes, session management, CSRF/rate-limit middleware, Blade view rendering, and durable background workers:

| Category | Primitives in `core.CorePrimitives()` (`20` Total) | Wired `core.App` Fields |
| :--- | :--- | :--- |
| **Configuration & CLI** | `dotenv`, `config`, `console` | `DotEnv`, `Config`, `Console` |
| **Observability** | `observe` (`v0.2.0`) | `Logger` (redacting JSON ring), `Metrics` (`MaxSeries: 4096`), `Health` (`/livez`, `/readyz`) |
| **Security & Identity** | `hash`, `jwt`, `security` (`v0.2.0`), `auth` (`v0.15.0`), `access` (`v0.3.0`), `session` | `Passwords` (Argon2id/PBKDF2), `TokenSigner`, `JWTService`, `CSRF`, `RateLimiter`, `Auth`, `AuthGate`, `Access`, `AccessGuard`, `Sessions` |
| **HTTP, Routing & Validation** | `router` (`v0.3.0`), `http` (`v0.2.0`), `validation` (`v0.2.0`) | `Router`, `HTTPServer`, `Validator` |
| **Persistence & Caching** | `store` (`v0.2.0`), `cache` | `DB` (AES-256 encrypted document/table store), `Migrator`, `Cache` |
| **Views & Static Assets** | `view` (`v0.2.0`), `assets` | `Views`, `Assets`, `AssetServer` |
| **Events, Jobs & Cron** | `event` (`v0.2.0`), `queue` (`v0.3.0`), `scheduler` | `Events`, `Queue` (WAL-backed worker pool), `Scheduler` |

### The `core.Extension` Contract

Domain packs plug into `core.App` cleanly without circular dependencies via `core.Extension`:

```go
type Extension interface {
	Name() string
	Primitives() []PrimitiveRef
	Attach(app *App) error
	Start(ctx context.Context) error
	Shutdown(ctx context.Context) error
}
```

When `core.New(core.Options{Extensions: [...]})` runs, each pack's `Attach(app)` registers health checks, routes, and domain services without opening network sockets. Calling `app.Start(ctx)` starts `Queue`, `Scheduler`, and every registered `Extension.Start(ctx)`; calling `app.Shutdown(ctx)` marks `app.Health.SetDraining(true)` and shuts down extensions in reverse attachment order.

---

## 2.3 Catalog of the 8 Opt-In Domain Packs (`mvc/packs/*`)

Across `mvc/v1.13.0`, `mvc/core` (`20` primitives) plus the 6 core domain packs (`ai`, `commerce`, `data`, `observability`, `ops`, `protocol`) compose **`112` unique active primitives** (powering `mvc-core-showcase` and `rawcloud`), attaching the 7th `scicomp` pack (`22` total / `+16` unique) yields **`128` unique active primitives**, and attaching the 8th `admin` pack (`admin v0.4.0`, `+1` unique) yields **`129` unique active primitives** across `mvc/core` + all 8 domain packs (while root `mvc.App` `v1.13.0` integrates all **`301` standalone primitives**):

| Pack Import Path | Active Count | Composed Primitives (`mvc/v1.13.0`) | Key Mounted Capabilities & Endpoints |
| :--- | ---: | :--- | :--- |
| **`mvc/packs/admin`** | **`14`** (`+1` unique `admin v0.4.0`) | `admin` (`v0.4.0`), `sqlite` (`v0.16.0`), `search`, `editor`, `image`, `storage` (`v0.4.0`), `crdt` (`v0.3.0`), `raft` (`v0.3.0`), `wasm` (`v0.2.0`), `wasi` (`v0.2.0`), `ai`, `mcp` (`v0.2.0`), `vector` (`v0.2.0`), `i18n` | Multilingual `LocaleSpec` / `ContentTranslation` + `hreflang` SEO, zero-cookie SHA-256 Privacy Analytics (`/admin/analytics` + `/admin/beacon`), `AIVectorEditorialAssistant` co-pilot (`/admin/api/ai/assist`) + `NewAdminMCPServer` (`/_packs/admin/mcp`), relational `BelongsTo`/`HasMany` + `SavedViews` + `Workflows`, `FormSpec` Form Builder, ETag Headless Delivery API + RSS/Atom/JSON Feeds + XML Sitemap + JSON-LD SEO, Static `.tar.gz` Exporter (`admin.cms.export_static`), `SQLCMSBackend`, `RaftAdminReplicator`, `CRDTCollabEngine` (`Peritext`+`MoveTree`), and `NewWASISandboxedBlockRenderer` (powering `examples/sovereign-press`). |
| **`mvc/packs/ai`** | **`18`** | `ai`, `mcp` (`v0.2.0`), `vector` (`v0.2.0`), `smt` (`v0.3.0`), `kripke` (`v0.5.0`), `belief` (`v0.2.0`), `causal` (`v0.2.0`), `gentzen` (`v0.10.0`), `lattice` (`v0.2.0`), `egraph` (`v0.3.0`), `absinterp` (`v0.2.0`), `buchi` (`v0.2.0`), `datalog` (`v0.2.0`), `cdcl` (`v0.2.0`), `grobner` (`v0.2.0`), `lsp` (`v0.2.0`), `knuthbendix` (`v0.2.0`), `lr1` (`v0.2.0`) | Freudenthal suspension ($\pi_n(S^n)\cong\mathbb{Z}$, $\pi_4(S^3)\cong\mathbb{Z}/2\mathbb{Z}$), $K(G,n)$ & Alexander–Whitney cellular cup-product ring $H^*(X;\mathbb{Z})$ separating $\mathbb{C}P^2$ ($x^2=y$) vs. $S^2\vee S^4$ ($x^2=0$) (`gentzen v0.10.0`); `CompareLPO`/`CompareKBO`, Huet–Lévy `CompleteEquationalTheory` (`5.00 ms/op`) & unfailing abelian completion (`knuthbendix v0.2.0`); Pager minimal-state `CompileLALR1`, Menhir `SynthesizeConflictCounterexamples` & Wagner–Graham `ParseIncremental` (`158.7 µs/op`, `lr1 v0.2.0`); MCP `2025-06-18`, `IVF-PQ`/`RaBitQ`, `DRAT` `CDCL`, Faugère $F_4$ `Gröbner`, AVL-rope `LSP`, Magic-Sets `Datalog`, `EClassAnalysis`, and Nelson–Oppen `QF_AUFLRA`. |
| **`mvc/packs/commerce`** | **`23`** | `payment`, `ledger` (`v0.13.0`), `benders` (`v0.2.0`), `mincostflow` (`v0.2.0`), `sde` (`v0.4.0`), `mehrotra` (`v0.4.0`), `fem` (`v0.3.0`), `zkp` (`v0.2.0`), `evt` (`v0.2.0`), `copula` (`v0.2.0`), `ot` (`v0.2.0`), `sinkhorn` (`v0.3.0`), `tda` (`v0.3.0`), `pdf`, `i18n`, `feature`, `dkg` (`v0.2.0`), `mpc` (`v0.2.0`), `fhe` (`v0.2.0`), `ipa` (`v0.2.0`), `orderbook` (`v0.2.0`), `auction` (`v0.2.0`), `privacy` (`v0.2.0`) | Basel III `CRE30–36` `F-IRB`/`A-IRB` Vasicek `ComputeBaselIRBCreditRWA` (`232.6 µs/op`), `LEV30`+`LEX10–40` `ComputeBaselLeverageAndLargeExposures` (`34.86 µs/op`), ISO 20022 `sese.023.001.11`/`sese.025.001.11` atomic 4-leg Securities `DvP` (`270.8 µs/op`) & `pacs.010.001.05` (`91.1 µs/op`), `MAR50` `SA-CVA`, `OPE25` `SMA` OpRisk, `camt.053.001.10`, `SRP31` `IRRBB`, `LCR`/`NSFR`, Unified `FRTB` Pillar-1, CLS PvP & UMR SIMM (`ledger v0.13.0`); Two-Stage Stochastic `SolveTwoStageStochasticBenders` + `GenerateMagnantiWongCut` (`20` iters/`57` cuts $\to$ `7` iters/`18` cuts) & `OptimizeStochasticCollateralAllocation` (`benders v0.2.0`); cost-scaling netting, L3 CLOB, auctions, Rényi `DP` & `FROST`/`SPDZ`/`BFV`/`IPA`/`GKR`. |
| **`mvc/packs/data`** | **`15`** | `sqlite` (`v0.16.0`), `fst` (`v0.2.0`), `sais` (`v0.2.0`), `csa` (`v0.2.0`), `sharding` (`v0.2.0`), `olap` (`v0.2.0`), `fmindex` (`v0.2.0`), `succinct` (`v0.2.0`), `sql` (`v0.3.0`), `cdc` (`v0.2.0`), `crdt` (`v0.3.0`), `search`, `parquet` (`v0.2.0`), `roaring` (`v0.2.0`), `erasure` (`v0.2.0`) | Pure-Go SQLite 3 (`v0.16.0`: `AQE` `ExecuteAdaptiveJoinPlan` broadcast switch & skew split, DBSP $\mathbb{Z}$-bag `IncrementalMaterializedView` `ApplyIVMDelta` `25.87 µs/op`, native `PIVOT` & `UNPIVOT`, `MERGE INTO`, `4.29x` morsel parallel scan/agg, SQL/PGQ `MATCH`, `DPccp`, Bloom hash-joins, `ASOF JOIN`, `STRICT`, Expression Indexes, `RGW1` WAL streaming, `R*-Tree`, `JSONB`, `FTS5`, `AES-256-GCM`); `0`-alloc `CompiledFST.Get` (`88.12 ns/op`) + `LevenshteinAutomaton` (`fst v0.2.0`); $O(n)$ `BuildSAIS` + `BuildLCPPhi` + `0`-alloc `EnhancedSuffixArray.LCE` (`70.72 ns/op`, `sais v0.2.0`); Elias–Fano `CompressedSuffixArray` (`4.46 µs/op` `0`-alloc `Count`, `csa v0.2.0`); `0`-alloc `MaglevTable` (`20.67 ns/op`), `JumpConsistentHashBuckets` (`43.61 ns/op`) & live dual-write `ShardSplitOrchestrator` (`sharding v0.2.0`); `olap`/`fmindex`/`succinct`/`parquet`/`roaring`/`erasure`/`cdc`/`crdt`. |
| **`mvc/packs/observability`** | **`3`** | `telemetry` (`v0.2.0`), `monitor` (`v0.2.0`), `waf` (`v0.2.0`) | W3C TraceContext `telemetry.Tracer` with key redaction, `monitor.Monitor` readiness/liveness SLO probes, zero-ReDoS linear-time `AnalyzeSQLiLexical` (`5.22 µs/op`) + `AnalyzeXSSLexical` (`1.75 µs/op`) + OWASP CRS `PL1–PL4` `NewAnomalyWAFMiddleware` (`14.75 µs/op`, `/_packs/observability/*`). |
| **`mvc/packs/ops`** | **`25`** | `deploy` (`v0.6.0`), `raft` (`v0.3.0`), `wasm` (`v0.2.0`), `wasi` (`v0.2.0`), `pm` (`v0.2.0`), `vault` (`v0.2.0`), `policy` (`v0.2.0`), `bdd` (`v0.2.0`), `sbom` (`v0.2.0`), `petri` (`v0.2.0`), `acme` (`v0.2.0`), `provenance` (`v0.2.0`), `compliance` (`v0.2.0`), `twopc` (`v0.2.0`), `processmine` (`v0.2.0`), `sessiontype` (`v0.2.0`), `workflow` (`v0.2.0`), `mtl` (`v0.2.0`), `pdr` (`v0.2.0`), `bft` (`v0.2.0`), `control` (`v0.3.0`), `mehrotra` (`v0.4.0`), `pqc` (`v0.2.0`), `oram` (`v0.2.0`), `timedauto` (`v0.2.0`) | RFC 8737 `tls-alpn-01` (`1.54 µs/op`), RFC 8738 IP SANs, RFC 9773 `ARI` (`1.37 µs/op`) & `EAB` (`acme v0.2.0`); SLSA v1.1 hybrid PQ `ML-DSA-65 + Ed25519` `VerifyProvenanceDSSE`, W3C PROV `PropagateCompromiseTaint` & `VerifyHermeticBuildChain` (`provenance v0.2.0`); 4-framework OSCAL `EvaluateCompliancePosture`, `DetectConfigurationDrift` & `SealAuditEvidenceBundle` (`compliance v0.2.0`); Presumed-Abort WAL `2PC` (`854.8 ns/op`), `3PC` & `WoundWaitLockManager` (`twopc v0.2.0`); Leemans `DiscoverProcessTreeInductive` & $A^*$ `AlignTraceAStar` (`processmine v0.2.0`); plus Enclave `vault`, Cedar `policy`, `bdd`, RFC 9162 `sbom`, `petri`, `pqc`, `oram`, `timedauto`, `raft`, Wasm/WASI, and `deploy` fencing leases. |
| **`mvc/packs/protocol`** | **`9`** | `quic` (`v0.3.0`), `ws` (`v0.2.0`), `rpc` (`v0.2.0`), `unified` (`v0.11.0`), `disruptor` (`v0.2.0`), `stm` (`v0.2.0`), `fountain` (`v0.2.0`), `netcalc` (`v0.2.0`), `webrtc` (`v0.2.0`) | Le Boudec–Thiran `(min, +)` `MinPlusConvolve` (`6.64 µs/op`) & 5-hop Pay-Burst-Only-Once `AnalyzeTandemNetworkPBOO` (`31.93 µs/op`, `netcalc v0.2.0`); RFC 8489 STUN (`3.44 µs/op`), ICE-Lite + RFC 7675 consent freshness, RFC 8832 `DCEP` (`79.65 ns/op`) & `UDPDataChannelEndpoint` (`webrtc v0.2.0`); lock-free `disruptor` (`72 ns/op` `0` allocs), `TL2` `stm`, `SystematicRaptorCodec` `fountain`, QUIC migration/`0-RTT`/WebTransport, and tail-tolerant hedged `unified.Server`. |
| **`mvc/packs/scicomp`** | **`22`** (`+16` unique) | `tensor` (`v0.3.0`), `sim` (`v0.3.0`), `symplectic` (`v0.2.0`), `ode`, `sde` (`v0.4.0`), `infogeo` (`v0.2.0`), `eikonal` (`v0.2.0`), `fem` (`v0.3.0`), `tda` (`v0.3.0`), `sinkhorn` (`v0.3.0`), `control` (`v0.3.0`), `dg` (`v0.2.0`), `parareal` (`v0.2.0`), `unified` (`v0.11.0`), `fmm` (`v0.2.0`), `etdrk4` (`v0.2.0`), `tucker` (`v0.2.0`), `multigrid` (`v0.2.0`), `weno` (`v0.2.0`), `sdp` (`v0.2.0`), `pdhg` (`v0.2.0`), `fvm` (`v0.2.0`) | CPU-budgeted (`429` overload shedding) scientific endpoints: HKM primal-dual `SolveSDPPrimalDual` (`1.79 ms/op`), Higham–Qi `RepairCorrelationMatrixSDP` (`3.57 ms/op`) & `CertifyPolynomialSOS` (`sdp v0.2.0`); adaptive Restarted PDHG `SolveLPRestartedPDHG` (`1.31 ms/op`, `1.82e-11` KKT — `30,070x` tighter), `SolveBoxQPRestartedPDHG` & ROF `Denoise2DTVPDHG` (`pdhg v0.2.0`); 2D MUSCL–Hancock Toro HLLC Euler `Solve2DEulerMUSCLHLLC` (`16.38 ms/op`, `< 1e-12` conservation) & Audusse well-balanced 2D SWE `Solve2DShallowWaterHLLC` (`17.78 ms/op`, `< 1e-14` Lake-at-Rest, `fvm v0.2.0`); Ruge–Stüben `AMG`, Borges `WENO-Z`, 3D `FMM`, Merton `ETDRK4`, 6D/10D `TT-ALS`, Nodal `DG` (`0 allocs/op`), `Parareal`/`MGRIT`, 3D DEC Hodge, Log-ODE RDEs & NUTS/Control. |

### Composing `mvc/core` with Selected Packs

```go
package main

import (
	"context"
	"log"
	"net/http"

	"github.com/ericsonweah/rawgo/mvc/core"
	aipack "github.com/ericsonweah/rawgo/mvc/packs/ai"
	datapack "github.com/ericsonweah/rawgo/mvc/packs/data"
	scicomppack "github.com/ericsonweah/rawgo/mvc/packs/scicomp"
	"github.com/ericsonweah/rawgo/primitives/config"
)

func main() {
	cfg := config.New()
	cfg.Set("APP_NAME", "quant-research-api")
	cfg.Set("APP_ENV", "production")
	cfg.Set("APP_SECRET", "replace-with-32-byte-prod-secret!")

	dataExt := datapack.New(datapack.Options{DatabaseFile: "var/data/research.sqlite"})
	aiExt := aipack.New()
	sciExt := scicomppack.New()

	app, err := core.New(core.Options{
		Config:          cfg,
		DataDir:         "var/data",
		EnableRateLimit: true,
		RateLimitPerMin: 600,
		Extensions:      []core.Extension{dataExt, aiExt, sciExt},
	})
	if err != nil {
		log.Fatal(err)
	}

	ctx := context.Background()
	if err := app.Start(ctx); err != nil {
		log.Fatal(err)
	}
	defer app.Shutdown(ctx)

	log.Fatal(http.ListenAndServe("127.0.0.1:8080", app.Handler()))
}
```

---

## 2.4 Expressive Radix Routing, `.Default()` Overrides & Admission Middleware

Both `primitives/router` (`v0.3.0`) and `mvc`'s fluent `app.Routes()` builder execute zero-map-allocation radix path matching compatible with Go `1.22+` `*http.Request.PathValue("param")` while adding named routes, regex parameter constraints, route groups, HMAC-signed URLs, and **overridable starter defaults**:

```go
// 1. Overridable Starter Routes (.Default()):
// mvc.New registers starter auth routes (/auth/login, /auth/register, etc.) with .Default().
// Registering your own route on the same method + pattern replaces the starter cleanly without panic:
app.Router.Post("/auth/login", customPasskeyOrPasswordLogin).Name("auth.login")

// 2. Fluent Route Groups, Regex Constraints & Middleware Chains:
v1 := app.Routes().Prefix("/api/v1").Middleware("auth", "verified")
v1.Get("/portfolios/:desk/:id", showPortfolioHandler).
	Where("desk", `^[A-Z0-9_]{2,12}$`).
	Where("id", `^[0-9]+$`).
	Name("portfolios.show")

// 3. Tamper-Evident Expiring Signed URLs (HMAC-SHA256 via TokenSigner KeyRing):
downloadURL, err := app.TemporarySignedRouteURL(
	"portfolios.show",
	15*time.Minute,
	map[string]string{"desk": "FX_G10", "id": "42"},
	map[string]string{"format": "pdf"},
)
```

### Layered Admission & Security Middleware

RawGo enforces backpressure and transport security explicitly before expensive business logic executes:
1. **Host & Origin Validation**: `router.TrustedHostPolicy` prevents Host-header cache poisoning and password-reset link spoofing; `security.CORS` enforces explicit origin allowlists distinct from raw TCP/UDP sockets.
2. **BREACH-Safe CSRF & CSP Nonces**: `security.CSRFProtector` masks per-response tokens with random XOR pads to defeat BREACH compression oracles; `security` injects per-request `script-src 'nonce-...'` plus `view.FrontendImportMapCSPHash`.
3. **32-Shard Rate & Concurrency Bulkheads**: `security.RateLimiter` (`429 Too Many Requests`), `security.ConcurrencyLimiter`, `unified.CPUExecutionBudget` (isolating heavy numerical/AI routes from `/livez` and `/readyz`), and `unified.DrainLoadShedMiddleware` (`503` + `Retry-After` during rolling drain).

---

## 2.5 Reusable `OperationFunc`s, Typed Changesets, Mail & Notifications

A core RawGo MVC design rule is **controller-thin domain reuse**: business mutations are registered once as an `OperationFunc` (guarded by `access.OperationGuard` RBAC/ABAC/ReBAC policies) so HTTP controllers, CLI commands, Live components, and background `queue` workers invoke the exact same transactional code path.

```go
// Register once on core.App or mvc.App:
app.RegisterOperation("invoices.issue", func(ctx context.Context, app *mvc.App, input map[string]any) (any, error) {
	// 1. Sub-2µs typed casting & constraint validation (1,069 ns/op, 8 allocs/op)
	cs := store.CastChangeset(input, []string{"customer_email", "title", "amount_minor", "currency"}).
		ValidateRequired("customer_email", "title", "currency").
		ValidateFormat("customer_email", `^[^@\s]+@[^@\s]+\.[^@\s]+$`).
		ValidateNumberMin("amount_minor", 1)
	if !cs.Valid() {
		return nil, cs.ValidationError()
	}

	var created map[string]any
	// 2. Atomic transaction + AfterCommit side-effect hook (never fires on Rollback!)
	err := app.DB.WithTx(ctx, func(tx *store.Tx) error {
		rec, err := tx.Insert("invoices", cs.Changes())
		if err != nil {
			return err
		}
		created = rec
		tx.AfterCommit(func() {
			// Safe Markdown email (renders sanitized HTML + plaintext multipart/alternative,
			// automatically skipping addresses on mail.SuppressionList from DSN bounces)
			_ = app.SendMarkdownMail(ctx, cs.String("customer_email"), "Invoice Issued", "emails/invoice.md", created)

			// Durable multi-channel notification with idempotency key & user preferences
			_ = app.NotifyPrincipal(ctx, cs.String("customer_email"), "invoice.issued", created)
		})
		return nil
	})
	return created, err
})
```

> [!TIP]
> **Immutable Copy-on-Write Query Builders**: Both `mvc/eloquent_mvc.go` (`app.Query("invoices")`), `primitives/sql` (`SelectQuery`), and `primitives/rawmongo` (`ModelQuery[T]`) clone filter, sort, and eager-preload (`IN` / `$in` batching, zero N+1) slices on write. Sharing a base tenant-scoped builder across concurrent goroutines is completely race-free.

---

## 2.6 Durable `queue` WAL Workers, Incremental `LR(1)` & `LSP` `v0.2.0`, and the `rawgo` Inspector CLI (`40+` Suites)

### Crash-Durable Background Jobs (`primitives/queue` `v0.3.0`)
Unlike volatile in-memory goroutine channels that lose work on `SIGTERM` or power loss, `primitives/queue` (`v0.3.0`) persists jobs in a CRC-protected write-ahead log with:
- **Visibility Leases & Heartbeats**: Workers acquire time-bounded leases; crashed workers' leases expire for deterministic redelivery.
- **Idempotency Keys & Dead-Letter Queues (DLQ)**: Deduplicates retried producer dispatches and isolates poison jobs after `MaxAttempts` with exponential jitter backoff.
- **Fair Tenant Quotas & Online Backup**: Prevents a single noisy tenant from starving shared worker pools and supports consistent online snapshots.

### Incremental `LALR(1)` Compiler (`primitives/lr1` `v0.2.0`) & UTF-16 Rope Language Server (`primitives/lsp` `v0.2.0`)
`primitives/lr1` (`v0.2.0`) provides Pager minimal-state weak-compatibility `CompileLALR1` (`14.41 ms/op`), Menhir-style shift/reduce & reduce/reduce `SynthesizeConflictCounterexamples`, and Wagner–Graham incremental subtree-reusing `ParseIncremental` (`158.7 µs/op`), while `primitives/lsp` (`v0.2.0`) upgrades `rawgo lsp` with an AVL-balanced UTF-16 incremental `TextRope`, LSP 3.17 delta semantic tokens (`semanticTokens/full/delta`), cross-layer `.go` controller + `.rawgo.html` / Blade template `WorkspaceEdit` rename refactoring, and diagnostic quick-fix code actions.

### The `rawgo` Developer & Operational Inspector CLI (`mvc/cmd/rawgo`)

`mvc/cmd/rawgo` compiles into a single static pure-Go binary providing development ergonomics, dependency/security audits, release orchestration, and **40+ live & offline forensic `--self-test` inspectors**:

| CLI Category | Commands (`go run ./cmd/rawgo <cmd>`) | Operational Purpose |
| :--- | :--- | :--- |
| **Boundary, Security & Release** | `verify-deps`, `audit`, `release-prepare`, `deploy-bundle`, `staging-check`, `doctor`, `primitives` | Cross-tag Go AST + ESM zero-deps proof (`775` Go modules), security/handoff SHA-256 audit, two-phase module staging (`302` tags), Ed25519 `systemd`/`launchd` bundle synthesis. |
| **Developer Workflow & Codegen** | `dev`, `lsp`, `typegen`, `scaffold` (`--packs admin,...`), `make:universal-view`, `make:live`, `routes`, `route:list`, `export:schemas`, `studio` | Live reload dev server, LSP 3.17 server (`lsp v0.2.0`), Pager/Wagner–Graham `lr1 v0.2.0`, Go→TS/JSDoc typegen, turnkey admin/pack scaffolding, route table JSON inspector, and view/live scaffolding. |
| **Lakehouse, Compressed Text, OLAP, Succinct, CDC & Vector Forensics** | `sqlite-inspect`, `fst-sais-csa-inspect`, `olap-succinct-inspect`, `lsm-inspect`, `tsdb-inspect`, `storage-inspect`, `journal-inspect`, `bson-inspect`, `search-inspect`, `vector-inspect`, `mcp-vector-inspect`, `egraph-datalog-inspect` | Offline B-Tree/WAL/`AQE`/`IVM`/`PIVOT`/`MERGE INTO`/morsel/SQL-PGQ/`DPccp`/Bloom/`ASOF JOIN` verification (`sqlite v0.16.0`), `CompiledFST` (`88.12 ns/op`) + `SA-IS` (`70.72 ns/op` `LCE`) + Elias–Fano `CSA` (`4.46 µs/op` `Count`) (`fst`, `sais`, `csa` `v0.2.0`), `olap`/`fmindex`/`succinct`, `Parquet`/`Roaring`/`Erasure`, MCP `2025-06-18` + `IVF-PQ`/`RaBitQ`, lattice `EClassAnalysis` & Magic-Sets `Datalog`. |
| **Distributed, `2PC`/`Sharding`/`NetCalc`/`WebRTC`, `ACME`/`WAF`/`Provenance`/`Compliance`, Custody & Markets Forensics** | `acme-waf-provenance-inspect`, `twopc-netcalc-lr1-inspect`, `admin-inspect`, `vault-policy-sbom-inspect`, `disruptor-fountain-cdcl-inspect`, `raft-inspect`, `stream-inspect`, `gossip-inspect`, `actor-inspect`, `mesh-inspect`, `crdt-inspect`, `discovery-inspect`, `observe-inspect`, `reconcile-inspect`, `h3-inspect`, `mcp-inspect`, `wasm-inspect`, `zkp-inspect`, `frost-mpc-inspect`, `pqc-oram-inspect`, `orderbook-irrbb-inspect`, `gnap:inspect`, `frtb:inspect` | RFC 8737 `tls-alpn-01`/`ARI` `acme` + zero-ReDoS lexical `waf` + SLSA PQ `provenance` + 4-framework OSCAL `compliance` + `VOPRF` `PrivacyPass`/`DBSC` (`auth v0.15.0`), Presumed-Abort WAL `twopc` + `0`-alloc `Maglev`/`Jump` `sharding` + `(min,+)` `netcalc` + `webrtc` + `lr1`, Sovereign `admin v0.4.0`, Enclave `vault` + Cedar `policy` + `bdd` + RFC 9162 `sbom`, `Disruptor`/`STM`/`Fountain`/`CDCL`, Joint-Consensus `Raft`, FIPS 204/205 `PQC`/`ORAM`/`RDP`, Magnanti–Wong `benders` + Basel III `IRB`/`LEV30`/`LEX`/`DvP`/`SA-CVA`/`SMA`/`IRRBB`/`LCR`/`NSFR`/`FRTB` (`ledger v0.13.0`), and `FROST`/`SPDZ`/`BFV`/`IPA`/`GKR`. |
| **Formal, Optimization, Quant & SciComp Suites** | `freudenthal-sdp-fvm-inspect`, `hopf-amg-weno-inspect`, `pushout-tt-inspect`, `directed-dg-inspect`, `real-cohesive-inspect`, `cohesive-inspect`, `univalence-inspect`, `homotopy-inspect`, `proof-inspect`, `logic-inspect`, `quant-inspect`, `scicomp-inspect`, `saga-inspect` | Freudenthal suspension ($\pi_4(S^3)\cong\mathbb{Z}/2\mathbb{Z}$), $K(G,n)$ & cup-product ring $H^*(\mathbb{C}P^2;\mathbb{Z})$ (`gentzen v0.10.0`), Knuth–Bendix completion (`knuthbendix v0.2.0`), Inductive/$A^*$ `processmine` (`v0.2.0`), HKM `sdp` (`v0.2.0`), Restarted `pdhg` (`v0.2.0`), 2D MUSCL-HLLC Euler & Audusse `SWE` (`fvm v0.2.0`), Hopf/James/Serre spectral sequences, `Petri`, `AMG`, `WENO-Z`, $F_4$ `Gröbner`, Pushouts/Torus, Timed Automata, 3D `FMM`, Merton `ETDRK4`, 6D/10D `TT-ALS`, Nodal `DG`, `MGRIT` & Nelson–Oppen SMT. |

```sh
# Inspect registered MVC routes or run offline SQLite v0.16.0, FST/SA-IS/CSA, ACME/WAF/Provenance, 2PC/NetCalc/LR1 & Wave IX forensic self-tests:
cd mvc
CGO_ENABLED=0 go run ./cmd/rawgo routes
CGO_ENABLED=0 go run ./cmd/rawgo sqlite-inspect --self-test
CGO_ENABLED=0 go run ./cmd/rawgo fst-sais-csa-inspect --self-test
CGO_ENABLED=0 go run ./cmd/rawgo acme-waf-provenance-inspect --self-test
CGO_ENABLED=0 go run ./cmd/rawgo twopc-netcalc-lr1-inspect --self-test
CGO_ENABLED=0 go run ./cmd/rawgo freudenthal-sdp-fvm-inspect --self-test
CGO_ENABLED=0 go run ./cmd/rawgo admin-inspect --self-test
```
