# Part II — Composition Spectrum: Standalone Go, `mvc/core`, 8 Domain Packs & Full-Stack `mvc`

[← Part I: Foundations & Boundaries](PART_I_FOUNDATIONS_AND_BOUNDARIES.md) | [Portal (`INDEX.md`)](INDEX.md) | [Next: Part III — Isomorphic Blade, Live & Vanilla ESM →](PART_III_ISOMORPHIC_BLADE_LIVE_AND_VANILLA_ESM.md)

RawGo treats **standalone ordinary-Go composition** and **opinionated MVC composition** as first-class citizens. Because `mvc` (`v1.16.0`), `mvc/core`, and `mvc/packs/*` compose standalone primitives exclusively through their supported public APIs—never via private forks or hidden internal packages—engineering teams can pick the exact weight class a service requires and move along the spectrum without rewriting domain logic.

---

## 2.1 Choosing Your Composition Tier

| Dimension | Tier 1: Standalone Primitives | Tier 2: `mvc/core` Kernel | Tier 3: `mvc/core` + Domain Packs | Tier 4: Root `mvc.App` (`v1.16.0`) |
| :--- | :--- | :--- | :--- | :--- |
| **Go Import Path** | `github.com/ericsonweah/rawgo/primitives/<name>` | `github.com/ericsonweah/rawgo/mvc/core` | `mvc/core` + `mvc/packs/{admin,ai,commerce,data,...}` | `github.com/ericsonweah/rawgo/mvc` |
| **Primitives Compiled** | `1..N` chosen explicitly | **20** essential web/app primitives | `20` + pack-selected (**`73`** across 3-pack; **`88`** across 4-pack; **`127`** across 6-pack; **`146`** across 7-pack; **`150`** across all 8 packs) | All **301** primitives (`IntegratedPrimitives()`) |
| **Go 1.27 Module Pruning** | Minimal (`0` `require` per primitive) | Fast cold compile via lazy pruning | Pay only for attached domain packs | Kitchen-sink sovereign monolith |
| **Lifecycle Contract** | Direct `Open` / `Start` / `Close` | `core.New` → `Start(ctx)` → `Shutdown(ctx)` | Automatic `Extension.Attach/Start/Shutdown` | Full `mvc.New` → `Start(ctx)` → `Shutdown(ctx)` |
| **Ideal Workload** | CLI daemons (`rawx-ops`), sidecars (`admin-showcase`), embedded libraries | SaaS web apps, REST/HTML APIs, portals | Multilingual publishing (`sovereign-press`), AI/MCP agents, FinTech desks, SQLite+CQRS+Aho/rANS apps | Flagship multi-protocol platforms (`opsboard`, `global-fx-treasury`, `epistemic-quant-lab`) |

```mermaid
flowchart LR
    T1["Tier 1: Standalone Primitives (1..N modules, 0 MVC)"]
    T2["Tier 2: mvc/core (20-Primitive Web/App Kernel)"]
    T3["Tier 3: mvc/core + 1..8 Domain Packs (73 across 3-pack / 88 across 4-pack / 127 across 6-pack / 146 across 7-pack / 150 across all 8 packs)"]
    T4["Tier 4: Full-Stack mvc.App v1.15.0 (All 301 Primitives)"]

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
| **Security & Identity** | `hash`, `jwt` (`v0.2.0`), `security` (`v0.2.0`), `auth` (`v0.16.0`), `access` (`v0.3.0`), `session` (`v0.2.0`) | `Passwords` (Argon2id/PBKDF2), `TokenSigner`, `JWTService` (`COSE`/`CWT` + JOSE), `CSRF`, `RateLimiter`, `Auth` (`CWT-PoP`, `JARM`, Passkey Policy), `AuthGate`, `Access`, `AccessGuard`, `Sessions` (`SecurityEpoch`) |
| **HTTP, Routing & Validation** | `router` (`v0.3.0`), `http` (`v0.2.0`), `validation` (`v0.2.0`) | `Router`, `HTTPServer`, `Validator` |
| **Persistence & Caching** | `store` (`v0.2.0`), `cache` (`v0.3.0`) | `DB` (AES-256 encrypted document/table store), `Migrator`, `Cache` (`SWRWTinyLFUCache`, `SingleflightGroup`, `PolicyWTinyLFU`, `XFetch`, `CuckooFilter`) |
| **Views & Static Assets** | `view` (`v0.2.0`), `assets` | `Views`, `Assets`, `AssetServer` |
| **Events, Jobs & Cron** | `event` (`v0.2.0`), `queue` (`v0.3.0`), `scheduler` (`v0.2.0`) | `Events`, `Queue` (WAL-backed DAG worker pool), `Scheduler` (fenced leases, `HolidayCalendar` & DAG chains) |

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

Across `mvc/v1.16.0`, `mvc/core` (`20` primitives) composes **`73` unique active primitives** across `3-pack` (`core + data + ai + protocol`), **`88`** across `4-pack`, **`127` unique active primitives** across `mvc/core` + the 6 core domain packs (`ai`, `commerce`, `data`, `observability`, `ops`, `protocol` — powering `mvc-core-showcase` and `rawcloud`), **`146` unique active primitives** when attaching the 7th `scicomp` pack (`25` total / `+19` unique), and **`150` unique active primitives** when attaching the 8th `admin` pack (`14` total / `+4` unique over `7-pack`: `admin v0.4.0`, `editor`, `image`, `storage v0.4.0`), while root `mvc.App` `v1.16.0` integrates all **`301` standalone primitives**:

| Pack Import Path | Active Count | Composed Primitives (`mvc/v1.16.0`) | Key Mounted Capabilities & Endpoints |
| :--- | ---: | :--- | :--- |
| **`mvc/packs/admin`** | **`14`** (`+4` unique over `7-pack`) | `admin` (`v0.4.0`), `sqlite` (`v0.17.0`), `search`, `editor`, `image`, `storage` (`v0.4.0`), `crdt` (`v0.3.0`), `raft` (`v0.3.0`), `wasm` (`v0.2.0`), `wasi` (`v0.2.0`), `ai`, `mcp` (`v0.2.0`), `vector` (`v0.2.0`), `i18n` | Multilingual `LocaleSpec` / `ContentTranslation` + `hreflang` SEO, zero-cookie SHA-256 Privacy Analytics (`/admin/analytics` + `/admin/beacon`), `AIVectorEditorialAssistant` co-pilot (`/admin/api/ai/assist`) + `NewAdminMCPServer` (`/_packs/admin/mcp`), relational `BelongsTo`/`HasMany` + `SavedViews` + `Workflows`, `FormSpec` Form Builder, ETag Headless Delivery API + RSS/Atom/JSON Feeds + XML Sitemap + JSON-LD SEO, Static `.tar.gz` Exporter (`admin.cms.export_static`), `SQLCMSBackend`, `RaftAdminReplicator`, `CRDTCollabEngine` (`Peritext`+`MoveTree`), and `NewWASISandboxedBlockRenderer` (powering `examples/sovereign-press`). |
| **`mvc/packs/ai`** | **`19`** | `ai`, `mcp` (`v0.2.0`), `vector` (`v0.2.0`), `smt` (`v0.3.0`), `kripke` (`v0.5.0`), `belief` (`v0.2.0`), `causal` (`v0.2.0`), `gentzen` (`v0.11.0`), `angluin` (`v0.2.0`), `lattice` (`v0.2.0`), `egraph` (`v0.3.0`), `absinterp` (`v0.2.0`), `buchi` (`v0.2.0`), `datalog` (`v0.2.0`), `cdcl` (`v0.2.0`), `grobner` (`v0.2.0`), `lsp` (`v0.2.0`), `knuthbendix` (`v0.2.0`), `lr1` (`v0.2.0`) | Alexander–Whitney cap-product & Poincaré Duality certifying $\mathbb{Z}$-orientable $S^n, T^2, \Sigma_2, \mathbb{C}P^2_9$ vs. $\mathbb{F}_2$-only Klein bottle $K$, Postnikov Towers $P_n X$ $k$-invariants & Cellular Whitehead Equivalence (`gentzen v0.11.0`); Kearns–Vazirani Discrimination-Tree + Rivest–Schapire $O(\log |w|)$ active DFA & Mealy protocol learner (`angluin v0.2.0`); Freudenthal suspension & cup-product ring $H^*(X;\mathbb{Z})$, Knuth–Bendix completion (`knuthbendix v0.2.0`), Pager/Wagner–Graham incremental `LR(1)` (`lr1 v0.2.0`), MCP `2025-06-18`, `IVF-PQ`/`RaBitQ`, `DRAT` `CDCL`, Faugère $F_4$ `Gröbner`, AVL-rope `LSP`, Magic-Sets `Datalog`, `EClassAnalysis`, and Nelson–Oppen `QF_AUFLRA`. |
| **`mvc/packs/commerce`** | **`24`** | `payment`, `ledger` (`v0.14.0`), `networksimplex` (`v0.2.0`), `benders` (`v0.2.0`), `mincostflow` (`v0.2.0`), `sde` (`v0.4.0`), `mehrotra` (`v0.4.0`), `fem` (`v0.3.0`), `zkp` (`v0.2.0`), `evt` (`v0.2.0`), `copula` (`v0.2.0`), `ot` (`v0.2.0`), `sinkhorn` (`v0.3.0`), `tda` (`v0.3.0`), `pdf`, `i18n`, `feature`, `dkg` (`v0.2.0`), `mpc` (`v0.2.0`), `fhe` (`v0.2.0`), `ipa` (`v0.2.0`), `orderbook` (`v0.2.0`), `auction` (`v0.2.0`), `privacy` (`v0.2.0`) | Basel III `CRE40–CRE44` `SEC-IRBA` & `SEC-SA` tranche securitization (`10%`/`15%` STC/non-STC floors), `RBC25` `72.5%` Output Floor & `MDA` capital stack, ISO 20022 `colr.016.001.05` Triparty Collateral Valuation & `semt.002.001.11` Custody Holdings Reconciliation, `CRE30–36` `F-IRB`/`A-IRB` Vasicek, `LEV30`+`LEX10–40`, `sese.023/025` 4-leg `DvP`, `SA-CVA`, `SMA`, `IRRBB`, `LCR`/`NSFR`, Unified `FRTB` Pillar-1 (`ledger v0.14.0`); Cunningham strongly-feasible spanning-tree Primal Network Simplex w/ `math/big.Int` zero-duality-gap complementary slackness certificate (`networksimplex v0.2.0`); Magnanti–Wong stochastic `benders`, cost-scaling netting, L3 CLOB, auctions, Rényi `DP` & `FROST`/`SPDZ`/`BFV`/`IPA`/`GKR`. |
| **`mvc/packs/data`** | **`22`** | `sqlite` (`v0.17.0`), `ukkonen` (`v0.2.0`), `aho` (`v0.2.0`), `bitap` (`v0.2.0`), `repair` (`v0.2.0`), `arithcode` (`v0.2.0`), `schemareg` (`v0.2.0`), `eventsource` (`v0.2.0`), `fst` (`v0.2.0`), `sais` (`v0.2.0`), `csa` (`v0.2.0`), `sharding` (`v0.2.0`), `olap` (`v0.2.0`), `fmindex` (`v0.2.0`), `succinct` (`v0.2.0`), `sql` (`v0.4.0`), `cdc` (`v0.2.0`), `crdt` (`v0.3.0`), `search`, `parquet` (`v0.2.0`), `roaring` (`v0.2.0`), `erasure` (`v0.2.0`) | Pure-Go SQLite 3 (`v0.17.0`: SQL `QUALIFY <expr>` post-window filtering, `LATERAL` correlated joins, FOR+Dict `CompressedZoneMapColumn` `>99%` cold-block pruning & shadow BLOB persistence, `AQE`, DBSP $\mathbb{Z}$-bag `IVM` `25.87 µs/op`, `PIVOT`/`UNPIVOT`, `MERGE INTO`, `4.29x` morsel scans, SQL/PGQ `MATCH`, `DPccp`, Bloom/ASOF joins, `STRICT`, Expression Indexes, `RGW1` WAL streaming, `R*-Tree`, `JSONB`, `FTS5`, `AES-256-GCM`); `OnlineSuffixTree` & `GeneralizedSuffixTree` (`ukkonen v0.2.0`); `0`-alloc `551 MB/s` `CompiledDoubleArrayAC` & `StreamScanner` (`aho v0.2.0`); `WuManberBitap` (`bitap v0.2.0`); `0`-alloc `SLPIndex` (`repair v0.2.0`); 4-way `rANS`, `tANS` & order-1 `arithcode` (`v0.2.0`); transitive `schemareg` (`v0.2.0`) & `77x` `SnapshotEventStore` + CQRS `ProjectionRunner` (`eventsource v0.2.0`); `fst`/`sais`/`csa`/`sharding`/`olap`/`fmindex`/`succinct`/`parquet`/`roaring`/`erasure`/`cdc`/`crdt`/`sql v0.4.0`. |
| **`mvc/packs/observability`** | **`3`** | `telemetry` (`v0.2.0`), `monitor` (`v0.2.0`), `waf` (`v0.2.0`) | W3C TraceContext `telemetry.Tracer` with key redaction, `monitor.Monitor` readiness/liveness SLO probes, zero-ReDoS linear-time `AnalyzeSQLiLexical` (`5.22 µs/op`) + `AnalyzeXSSLexical` (`1.75 µs/op`) + OWASP CRS `PL1–PL4` `NewAnomalyWAFMiddleware` (`14.75 µs/op`, `/_packs/observability/*`). |
| **`mvc/packs/ops`** | **`28`** | `deploy` (`v0.7.0`), `reconcile` (`v0.3.0`), `crypto` (`v0.2.0`), `vass` (`v0.2.0`), `raft` (`v0.3.0`), `wasm` (`v0.2.0`), `wasi` (`v0.2.0`), `pm` (`v0.2.0`), `vault` (`v0.2.0`), `policy` (`v0.2.0`), `bdd` (`v0.2.0`), `sbom` (`v0.2.0`), `petri` (`v0.2.0`), `acme` (`v0.2.0`), `provenance` (`v0.2.0`), `compliance` (`v0.2.0`), `twopc` (`v0.2.0`), `processmine` (`v0.2.0`), `sessiontype` (`v0.2.0`), `workflow` (`v0.2.0`), `mtl` (`v0.2.0`), `pdr` (`v0.2.0`), `bft` (`v0.2.0`), `control` (`v0.3.0`), `mehrotra` (`v0.4.0`), `pqc` (`v0.2.0`), `oram` (`v0.2.0`), `timedauto` (`v0.2.0`) | Kubernetes-style `ResourceStore` `ResourceVersion` CAS, lifecycle `Finalizers`, `RunGarbageCollector` `OwnerReference` cascading GC & `RateLimitingWorkQueue[K]` unified atop `DurableSagaCoordinator` & `MerkleDriftTree` (`reconcile v0.3.0`); RFC 9420 `MLSGroup` `TreeKEM` $O(\log N)$ FS/PCS & Signal `DoubleRatchetSession` (`crypto v0.2.0`); WSTS antichain `DecideBackwardCoverabilityVASS`, Karp–Miller/Rackoff `AnalyzeVASSBoundedness` & Farkas pruning (`vass v0.2.0`); burn-rate canary `deploy v0.7.0`, `acme`/`provenance`/`compliance`/`twopc`/`processmine`/`vault`/`policy`/`bdd`/`sbom`/`petri`/`pqc`/`oram`/`timedauto`/`raft`/Wasm/WASI. |
| **`mvc/packs/protocol`** | **`12`** | `quic` (`v0.3.0`), `ws` (`v0.2.0`), `rpc` (`v0.2.0`), `unified` (`v0.12.0`), `ldpc` (`v0.2.0`), `polar` (`v0.2.0`), `graphql` (`v0.2.0`), `disruptor` (`v0.2.0`), `stm` (`v0.2.0`), `fountain` (`v0.2.0`), `netcalc` (`v0.2.0`), `webrtc` (`v0.2.0`) | Quasi-Cyclic protograph `QCLDPCCodec` & TDMP layered Normalized Min-Sum / Sum-Product LLR decoding (`ldpc v0.2.0`); Arıkan–Tal–Vardy CRC-Aided `CA-SCL` `CASCLPolarCodec` w/ GA & Bhattacharyya design (`polar v0.2.0`); static cost/depth/alias `AnalyzeQuerySecurity`, SHA-256 `APQStore` & `@defer` `ExecuteIncrementalDefer` (`graphql v0.2.0`); `(min, +)` `netcalc`, `webrtc`, `disruptor`, `TL2` `stm`, Raptor `fountain`, QUIC `0-RTT`/WebTransport & `CoDel` LIFO `unified.Server` (`v0.12.0`). |
| **`mvc/packs/scicomp`** | **`25`** (`+19` unique) | `tensor` (`v0.3.0`), `sim` (`v0.3.0`), `symplectic` (`v0.2.0`), `ode`, `sde` (`v0.4.0`), `infogeo` (`v0.2.0`), `eikonal` (`v0.2.0`), `fem` (`v0.3.0`), `tda` (`v0.3.0`), `sinkhorn` (`v0.3.0`), `control` (`v0.3.0`), `dg` (`v0.2.0`), `parareal` (`v0.2.0`), `unified` (`v0.12.0`), `fmm` (`v0.2.0`), `etdrk4` (`v0.2.0`), `tucker` (`v0.2.0`), `multigrid` (`v0.2.0`), `weno` (`v0.2.0`), `sdp` (`v0.2.0`), `pdhg` (`v0.2.0`), `fvm` (`v0.2.0`), `admm` (`v0.2.0`), `sqp` (`v0.2.0`), `lbm` (`v0.2.0`) | CPU-budgeted (`429` overload shedding) scientific endpoints: safeguarded Type-II Anderson-Accelerated `AA-ADMM` (`4.87x` Lasso speedup), parallel `SolveConsensusADMM` & OSQP-style `SolveQPBoxADMM` (`admm v0.2.0`); Powell-damped BFGS Filter-`SQP` w/ Second-Order Correction solving `HS71` to `8.88e-15` KKT stationarity & Curved Rosenbrock Maratos (`sqp v0.2.0`); 2D `D2Q9` BGK & `MRT` Lattice-Boltzmann Navier–Stokes validated against Poiseuille & Ghia–Ghia–Shin lid-driven cavity at `3.24e-13` mass conservation (`lbm v0.2.0`); HKM `SDP`, Restarted `PDHG`, 2D MUSCL-HLLC `FVM`, `AMG`, `WENO-Z`, 3D `FMM`, `ETDRK4`, 6D/10D `TT-ALS`, Nodal `DG` & `MGRIT`. |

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

## 2.6 Durable DAG `queue` & Fenced `scheduler`, `GraphQL` `v0.2.0`, Incremental `LR(1)` & `LSP` `v0.2.0`, and the `rawgo` Inspector CLI (`45+` Suites)

### Crash-Durable DAG Background Jobs (`primitives/queue` `v0.3.0`) & Fenced Calendar Cron (`primitives/scheduler` `v0.2.0`)
Unlike volatile in-memory goroutine channels that lose work on `SIGTERM` or power loss, `primitives/queue` (`v0.3.0`) and `primitives/scheduler` (`v0.2.0`) coordinate durable background execution with:
- **Topological Diamond/DAG Dependencies & Rate Pacing (`queue v0.3.0`)**: `EnqueueDAG` enforces Kahn/DFS cycle rejection, deterministic fan-in unblocking, failure cascades, visibility leases, idempotency keys, tenant quotas, and `SetQueueRateLimit` outbound pacing.
- **Monotonic-Epoch Fenced Leader Leases, Holiday Calendars & Dependent Schedule DAGs (`scheduler v0.2.0`)**: `MemoryLeaseCoordinator` / `0600` CRC32C `FileLeaseCoordinator` + `FencedTaskGuard` reject stale zombie-leader dispatches via `ErrStaleFencingToken`, `HolidayCalendar` shifts business days (`HolidaySkip` / `HolidayNextBusinessDay` / `HolidayPrevBusinessDay`), and `TriggerAfterSuccessOf` chains dependent schedules.

### Static-Cost / `APQ` / `@defer` GraphQL (`primitives/graphql` `v0.2.0`), Incremental `LALR(1)` (`primitives/lr1` `v0.2.0`) & UTF-16 Rope `LSP` (`primitives/lsp` `v0.2.0`)
`primitives/graphql` (`v0.2.0`) hardens GraphQL APIs with pre-execution `AnalyzeQuerySecurity` static query-cost, depth, and alias-amplification bounds, SHA-256 Automatic Persisted Queries (`APQStore`), and incremental `@defer` streaming (`ExecuteIncrementalDefer`). `primitives/lr1` (`v0.2.0`) provides Pager minimal-state `CompileLALR1` (`14.41 ms/op`), Menhir-style `SynthesizeConflictCounterexamples`, and Wagner–Graham `ParseIncremental` (`158.7 µs/op`), while `primitives/lsp` (`v0.2.0`) upgrades `rawgo lsp` with an AVL-balanced UTF-16 incremental `TextRope`, LSP 3.17 delta semantic tokens, cross-layer `.go` + `.rawgo.html` `WorkspaceEdit` rename refactoring, and diagnostic quick-fix code actions.

### The `rawgo` Developer & Operational Inspector CLI (`mvc/cmd/rawgo`)

`mvc/cmd/rawgo` compiles into a single static pure-Go binary providing development ergonomics, dependency/security audits, release orchestration, and **45+ live & offline forensic `--self-test` inspectors**:

| CLI Category | Commands (`go run ./cmd/rawgo <cmd>`) | Operational Purpose |
| :--- | :--- | :--- |
| **Boundary, Security & Release** | `verify-deps`, `audit`, `release-prepare`, `deploy-bundle`, `staging-check`, `doctor`, `primitives` | Cross-tag Go AST + ESM zero-deps proof (`775` Go modules), security/handoff SHA-256 audit, two-phase module staging (`302` tags at `mvc/v1.16.0`), Ed25519 `systemd`/`launchd` bundle synthesis. |
| **Developer Workflow & Codegen** | `dev`, `lsp`, `typegen`, `scaffold` (`--packs admin,...`), `make:universal-view`, `make:live`, `routes`, `route:list`, `export:schemas`, `studio` | Live reload dev server, LSP 3.17 server (`lsp v0.2.0`), Pager/Wagner–Graham `lr1 v0.2.0`, Go→TS/JSDoc typegen, turnkey admin/pack scaffolding, route table JSON inspector, and view/live scaffolding. |
| **Lakehouse, String/Grammar/ANS, CQRS, OLAP, Succinct & Vector Forensics** | `sqlite-inspect`, `ukkonen-aho-rans-inspect`, `cose-mls-cqrs-inspect`, `fst-sais-csa-inspect`, `olap-succinct-inspect`, `lsm-inspect`, `tsdb-inspect`, `storage-inspect`, `journal-inspect`, `bson-inspect`, `search-inspect`, `vector-inspect`, `mcp-vector-inspect`, `egraph-datalog-inspect` | Offline B-Tree/WAL/`QUALIFY`/`LATERAL`/`CompressedZoneMapColumn`/`AQE`/`IVM`/`PIVOT`/`MERGE INTO`/morsel/SQL-PGQ/`DPccp`/Bloom/`ASOF JOIN` verification (`sqlite v0.17.0`), `OnlineSuffixTree`/`GeneralizedSuffixTree` + `0`-alloc `551 MB/s` `CompiledDoubleArrayAC` + `WuManberBitap` + `SLPIndex` + `rANS`/`tANS` + `NetworkSimplex` + Basel III `SEC-IRBA`/`72.5%` Output Floor (`ukkonen-aho-rans-inspect`), `COSE`/`CWT-PoP`/`JARM` + `MLS` `TreeKEM`/`DoubleRatchet` + `SchemaReg` + `77x` `SnapshotEventStore` CQRS (`cose-mls-cqrs-inspect`), `FST`/`SA-IS`/`CSA`, `olap`/`fmindex`/`succinct`, `Parquet`/`Roaring`/`Erasure`, MCP `2025-06-18` + `IVF-PQ`/`RaBitQ`, and Magic-Sets `Datalog`. |
| **Channel-Coded, GraphQL, Cache/Reconcile `v0.3.0`, Resilience, Zero-Trust & Markets Forensics** | `ldpc-polar-graphql-inspect`, `resilience-proxy-cache-inspect`, `federation-canary-inspect`, `acme-waf-provenance-inspect`, `twopc-netcalc-lr1-inspect`, `admin-inspect`, `vault-policy-sbom-inspect`, `disruptor-fountain-cdcl-inspect`, `raft-inspect`, `stream-inspect`, `gossip-inspect`, `actor-inspect`, `mesh-inspect`, `crdt-inspect`, `discovery-inspect`, `observe-inspect`, `reconcile-inspect`, `h3-inspect`, `mcp-inspect`, `wasm-inspect`, `zkp-inspect`, `frost-mpc-inspect`, `pqc-oram-inspect`, `orderbook-irrbb-inspect`, `gnap:inspect`, `frtb:inspect` | `QCLDPCCodec` + `CASCLPolarCodec` + `GraphQL` security/APQ/`@defer` + generic `SWRWTinyLFUCache`/`SingleflightGroup` (`cache v0.3.0`) + K8s `ResourceVersion` CAS/`Finalizers`/`OwnerReference` GC/`RateLimitingWorkQueue` (`reconcile v0.3.0`) (`ldpc-polar-graphql-inspect`), SRE `AdaptiveThrottle`/`AIMD`/Hedge + `Maglev`/`OutlierDetector` + `SecurityEpoch` + fenced `scheduler` (`resilience-proxy-cache-inspect`), `sql v0.4.0` + OpenID Federation `iam v0.2.0` + `LeopardGroupIndex` `access v0.3.0` + burn-rate canary (`federation-canary-inspect`), `acme`/`waf`/`provenance`/`compliance`/`PrivacyPass`/`DBSC`, `twopc`/`sharding`/`netcalc`/`webrtc`, `admin v0.4.0`, `vault`/`policy`/`bdd`/`sbom`, `Disruptor`/`STM`/`Fountain`/`CDCL`, `Raft` `v0.3.0`, `PQC`/`ORAM`/`RDP`, and `FROST`/`SPDZ`/`BFV`/`IPA`/`GKR`. |
| **Formal, Poincaré Duality, Active Learning, `VASS`, Optimization & CFD/SciComp Suites** | `poincare-vass-sqp-lbm-inspect`, `freudenthal-sdp-fvm-inspect`, `hopf-amg-weno-inspect`, `pushout-tt-inspect`, `directed-dg-inspect`, `real-cohesive-inspect`, `cohesive-inspect`, `univalence-inspect`, `homotopy-inspect`, `proof-inspect`, `logic-inspect`, `quant-inspect`, `scicomp-inspect`, `saga-inspect` | Alexander–Whitney cap-product & Poincaré Duality + Postnikov Towers + Whitehead Equivalence (`gentzen v0.11.0`), Kearns–Vazirani/Rivest–Schapire active learner (`angluin v0.2.0`), WSTS `VASS` backward coverability (`vass v0.2.0`), safeguarded `AA-ADMM` `4.87x` (`admm v0.2.0`), Filter-`SQP` `8.88e-15` KKT (`sqp v0.2.0`) & 2D `D2Q9` `MRT` Lattice-Boltzmann (`lbm v0.2.0`) (`poincare-vass-sqp-lbm-inspect`), Freudenthal/Cup-Ring/`KnuthBendix`/`ProcessMine`/`SDP`/`PDHG`/`FVM`, Hopf/`Petri`/`AMG`/`WENO-Z`/$F_4$ `Gröbner`, Pushouts/TimedAuto/3D `FMM`/`ETDRK4`/6D & 10D `TT-ALS`, Nodal `DG`, `MGRIT` & Nelson–Oppen SMT. |

```sh
# Inspect registered MVC routes or run offline SQLite v0.17.0 & Grand Unification VI forensic self-tests:
cd mvc
CGO_ENABLED=0 go run ./cmd/rawgo routes
CGO_ENABLED=0 go run ./cmd/rawgo sqlite-inspect --self-test
CGO_ENABLED=0 go run ./cmd/rawgo ukkonen-aho-rans-inspect --self-test
CGO_ENABLED=0 go run ./cmd/rawgo cose-mls-cqrs-inspect --self-test
CGO_ENABLED=0 go run ./cmd/rawgo ldpc-polar-graphql-inspect --self-test
CGO_ENABLED=0 go run ./cmd/rawgo poincare-vass-sqp-lbm-inspect --self-test
CGO_ENABLED=0 go run ./cmd/rawgo resilience-proxy-cache-inspect --self-test
CGO_ENABLED=0 go run ./cmd/rawgo admin-inspect --self-test
```
