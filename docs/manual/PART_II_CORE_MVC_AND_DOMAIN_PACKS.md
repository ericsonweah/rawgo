# Part II — Composition Spectrum: Standalone Go, `mvc/core`, 7 Domain Packs & Full-Stack `mvc`

[← Part I: Foundations & Boundaries](PART_I_FOUNDATIONS_AND_BOUNDARIES.md) | [Portal (`INDEX.md`)](INDEX.md) | [Next: Part III — Isomorphic Blade, Live & Vanilla ESM →](PART_III_ISOMORPHIC_BLADE_LIVE_AND_VANILLA_ESM.md)

RawGo treats **standalone ordinary-Go composition** and **opinionated MVC composition** as first-class citizens. Because `mvc` (`v1.8.0`), `mvc/core`, and `mvc/packs/*` compose standalone primitives exclusively through their supported public APIs—never via private forks or hidden internal packages—engineering teams can pick the exact weight class a service requires and move along the spectrum without rewriting domain logic.

---

## 2.1 Choosing Your Composition Tier

| Dimension | Tier 1: Standalone Primitives | Tier 2: `mvc/core` Kernel | Tier 3: `mvc/core` + Domain Packs | Tier 4: Root `mvc.App` (`v1.8.0`) |
| :--- | :--- | :--- | :--- | :--- |
| **Go Import Path** | `github.com/ericsonweah/rawgo/primitives/<name>` | `github.com/ericsonweah/rawgo/mvc/core` | `mvc/core` + `mvc/packs/{ai,commerce,data,...}` | `github.com/ericsonweah/rawgo/mvc` |
| **Primitives Compiled** | `1..N` chosen explicitly | **20** essential web/app primitives | `20` + pack-selected (**`99`** across core+6 packs; **`112`** across core+all 7 packs) | All **300** primitives (`IntegratedPrimitives()`) |
| **Go 1.27 Module Pruning** | Minimal (`0` `require` per primitive) | Fast cold compile via lazy pruning | Pay only for attached domain packs | Kitchen-sink sovereign monolith |
| **Lifecycle Contract** | Direct `Open` / `Start` / `Close` | `core.New` → `Start(ctx)` → `Shutdown(ctx)` | Automatic `Extension.Attach/Start/Shutdown` | Full `mvc.New` → `Start(ctx)` → `Shutdown(ctx)` |
| **Ideal Workload** | CLI daemons (`rawx-ops`), sidecars, embedded libraries, microservices | SaaS web apps, REST/HTML APIs, admin portals | AI/MCP agents, FinTech desks, SQLite+OLAP+Lakehouse+RAG apps, scientific APIs | Flagship multi-protocol platforms (`opsboard`, `global-fx-treasury`, `epistemic-quant-lab`) |

```mermaid
flowchart LR
    T1["Tier 1: Standalone Primitives (1..N modules, 0 MVC)"]
    T2["Tier 2: mvc/core (20-Primitive Web/App Kernel)"]
    T3["Tier 3: mvc/core + 1..7 Domain Packs (99 across 6 packs / 112 Active Primitives across ai, commerce, data, observability, ops, protocol, scicomp)"]
    T4["Tier 4: Full-Stack mvc.App v1.8.0 (All 300 Primitives)"]

    T1 -->|"Add opinionated HTTP/Auth/Session/Queue wiring"| T2
    T2 -->|"Attach core.Extension packs on demand"| T3
    T3 -->|"Pre-wire full 300-primitive sovereign runtime"| T4
```

---

## 2.2 Inside the 20-Primitive `mvc/core` Kernel

`github.com/ericsonweah/rawgo/mvc/core` (`mvc/core/core.go`) wires the **20 foundational web and application primitives** (kept strictly untouched at `20` across all `v1.x` releases) with HKDF key derivation (`APP_SECRET` + rotation ring `APP_PREVIOUS_SECRET`), `/livez` and `/readyz` probes, session management, CSRF/rate-limit middleware, Blade view rendering, and durable background workers:

| Category | Primitives in `core.CorePrimitives()` (`20` Total) | Wired `core.App` Fields |
| :--- | :--- | :--- |
| **Configuration & CLI** | `dotenv`, `config`, `console` | `DotEnv`, `Config`, `Console` |
| **Observability** | `observe` (`v0.2.0`) | `Logger` (redacting JSON ring), `Metrics` (`MaxSeries: 4096`), `Health` (`/livez`, `/readyz`) |
| **Security & Identity** | `hash`, `jwt`, `security` (`v0.2.0`), `auth` (`v0.14.0`), `access` (`v0.3.0`), `session` | `Passwords` (Argon2id/PBKDF2), `TokenSigner`, `JWTService`, `CSRF`, `RateLimiter`, `Auth`, `AuthGate`, `Access`, `AccessGuard`, `Sessions` |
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

## 2.3 Catalog of the 7 Opt-In Domain Packs (`mvc/packs/*`)

Across `mvc/v1.8.0`, `mvc/core` (`20` primitives) plus the first 6 domain packs (`ai`, `commerce`, `data`, `observability`, `ops`, `protocol`) compose **`99` unique active primitives** (powering `mvc-core-showcase` and `rawcloud`), and attaching the 7th `scicomp` pack (`19` total / `+13` unique primitives not already in `commerce`/`ops`/`protocol`) yields **`112` unique active primitives** across `mvc/core` + all 7 domain packs (while root `mvc.App` `v1.8.0` integrates all **`300` standalone primitives**):

| Pack Import Path | Active Count | Composed Primitives (`mvc/v1.8.0`) | Key Mounted Capabilities & Endpoints |
| :--- | ---: | :--- | :--- |
| **`mvc/packs/ai`** | **`16`** | `ai`, `mcp` (`v0.2.0`), `vector` (`v0.2.0`), `smt` (`v0.3.0`), `kripke` (`v0.5.0`), `belief` (`v0.2.0`), `causal` (`v0.2.0`), `gentzen` (`v0.9.0`), `lattice` (`v0.2.0`), `egraph` (`v0.3.0`), `absinterp` (`v0.2.0`), `buchi` (`v0.2.0`), `datalog` (`v0.2.0`), `cdcl` (`v0.2.0`), `grobner` (`v0.2.0`), `lsp` (`v0.2.0`) | MCP `2025-06-18` `OutputSchema`/`StructuredContent`, `elicitation/create` + `sampling/createMessage`, HMAC `CapabilityToken` sandboxes (`/_packs/ai/mcp`); `IVFPQIndex` (`32x`) + `RaBitQIndex` (`POPCNT` + rescore); `2WL`+`1-UIP`+`VSIDS`+Luby `SolveCDCL2WL` & machine-checked `VerifyDRATProof` (`cdcl v0.2.0`); Faugère $F_4$-style sparse Macaulay matrix `ComputeGrobnerF4`, Rabinowitsch `ProveRadicalIdealMembership` & `AnalyzeQuotientAlgebra` (`grobner v0.2.0`); incremental AVL UTF-16 `TextRope`, LSP 3.17 delta semantic tokens & cross-layer `.go` + `.rawgo.html` `WorkspaceEdit` rename (`lsp v0.2.0`); Synthetic Hopf fibration $S^1 \hookrightarrow S^3 \to S^2$ ($H(\eta)=1$), James $J(A)$ & Serre spectral sequence (`gentzen v0.9.0`); `StratifiedProgram` Magic-Sets `Datalog`, lattice `EClassAnalysis[D]`, Nelson–Oppen `QF_AUFLRA`, Miné Octagons, and `LTL → Büchi` NDFS lassos. |
| **`mvc/packs/commerce`** | **`22`** | `payment`, `ledger` (`v0.12.0`), `mincostflow` (`v0.2.0`), `sde` (`v0.4.0`), `mehrotra` (`v0.4.0`), `fem` (`v0.3.0`), `zkp` (`v0.2.0`), `evt` (`v0.2.0`), `copula` (`v0.2.0`), `ot` (`v0.2.0`), `sinkhorn` (`v0.3.0`), `tda` (`v0.3.0`), `pdf`, `i18n`, `feature`, `dkg` (`v0.2.0`), `mpc` (`v0.2.0`), `fhe` (`v0.2.0`), `ipa` (`v0.2.0`), `orderbook` (`v0.2.0`), `auction` (`v0.2.0`), `privacy` (`v0.2.0`) | Basel III `MAR50` Standardized `SA-CVA` (`ComputeBaselSACVA`), `OPE25` Operational Risk `SMA` (`ComputeBaselSMAOpRisk`: `BI`, `BIC`, `LC`, `ILM`, `ORC`), and ISO 20022 `camt.053.001.10` EOD statement codec & 3-way `FileJournal` reconciliation (`ReconcileCamt053V10Statement`); Goldberg–Tarjan $\varepsilon$-cost-scaling `SolveCostScalingCirculation` with complementary-slackness certificates & `OptimizeMultilateralNettingFlow` (`mincostflow v0.2.0`); Basel III `SRP31` `IRRBB` (19 buckets, 6 shocks, 15% Tier-1 outlier), `BCP40` `LCR` & `NSF30` `NSFR`, `pacs.009.001.10` FI cover settlement, Unified `FRTB` Pillar-1 (`SBM + DRC + RRAO`), `SA-CCR`/`BA-CVA`, CLS PvP & UMR SIMM; L3 CLOB (`1.05 µs/op`), Frequent Batch / Treasury / VCG auctions, Rényi `DP`, `FROST`/`SPDZ`/`BFV`/`IPA`/`GKR`, and exact `math/big.Rat` → `int64` quant bridges. |
| **`mvc/packs/data`** | **`11`** | `sqlite` (`v0.15.0`), `olap` (`v0.2.0`), `fmindex` (`v0.2.0`), `succinct` (`v0.2.0`), `sql` (`v0.3.0`), `cdc` (`v0.2.0`), `crdt` (`v0.3.0`), `search`, `parquet` (`v0.2.0`), `roaring` (`v0.2.0`), `erasure` (`v0.2.0`) | Pure-Go SQLite 3 (`v0.15.0`: SQL:2016 `MERGE INTO` + `RETURNING`, adaptive morsel-driven parallel scan/aggregates `ExecuteMorselParallelScanAgg` `4.29x` 8-worker speedup, SQL/PGQ `MATCH` `ExecuteGraphPathMatch`, `DPccp` join optimizer, Split-Block Bloom hash-joins, `ASOF JOIN`, `VectorizedBatch`, Window `EXCLUDE`, row-value seeks, `STRICT` tables, Expression Indexes, `RGW1` WAL streaming, `R*-Tree`, `JSONB`, `FTS5`, `AES-256-GCM`); columnar `olap v0.2.0` (`DataCube` Iceberg top-$k$, `0`-alloc `HLLSketch` `6.55 ns/op` & `DDSketch` `30.9 ns/op`, late-materialized `SelectionVector` `5.09x` faster); `WaveletFMIndex` & `BidirectionalFMIndex` (`fmindex v0.2.0`); $O(1)$ `CompactRankSelect` (`35 ns/op`, `0` allocs), `SuccinctRMQ` & `LOUDSNavigator` (`succinct v0.2.0`); `Parquet`/`Roaring64`/`CauchyRS`+`LRC`/`CDC`/`CRDT`/`sql.DB`/`search`. |
| **`mvc/packs/observability`** | **`3`** | `telemetry` (`v0.2.0`), `monitor` (`v0.2.0`), `waf` | W3C TraceContext `telemetry.Tracer` with key redaction, `monitor.Monitor` readiness/liveness SLO probes, OWASP-rule `waf.Shield` L7 request inspection (`/_packs/observability/*`). |
| **`mvc/packs/ops`** | **`21`** | `deploy` (`v0.6.0`), `raft` (`v0.3.0`), `wasm` (`v0.2.0`), `wasi` (`v0.2.0`), `pm` (`v0.2.0`), `vault` (`v0.2.0`), `policy` (`v0.2.0`), `bdd` (`v0.2.0`), `sbom` (`v0.2.0`), `petri` (`v0.2.0`), `acme`, `sessiontype` (`v0.2.0`), `workflow` (`v0.2.0`), `mtl` (`v0.2.0`), `pdr` (`v0.2.0`), `bft` (`v0.2.0`), `control` (`v0.3.0`), `mehrotra` (`v0.4.0`), `pqc` (`v0.2.0`), `oram` (`v0.2.0`), `timedauto` (`v0.2.0`) | Enclave `vault.TransitEngine` (convergent AES-256-GCM, zero-plaintext `RewrapCiphertext`, dual FIPS 204 `ML-DSA-65 + Ed25519` signing, Shamir `RekeyCeremony` & `LeaseTreeManager`), Cedar ABAC `EvaluateCedar` + canonical ROBDD `DiffCedarPoliciesSymbolic` (`policy v0.2.0`), Minato `ZDDManager` + symbolic `VerifySymbolicCTL` + Rudell `-96.6%` sifting (`bdd v0.2.0`), RFC 9162 Merkle Transparency Log + PQ DSSE + OpenVEX `EvaluateVEXReleaseGate` (`sbom v0.2.0`), Karp–Miller $\omega$-coverability + Farkas $P$-/$T$-invariants + Commoner Siphon-Trap `CertifyAtomicSettlementPetriNet` (`petri v0.2.0`), FIPS 204/205 `pqc`, `RecursivePathORAM`, `timedauto` `ExtraLUPlus`, Joint-Consensus `raft`, Wasm/WASI sandboxes, and `deploy` fencing leases. |
| **`mvc/packs/protocol`** | **`7`** | `quic` (`v0.3.0`), `ws` (`v0.2.0`), `rpc` (`v0.2.0`), `unified` (`v0.11.0`), `disruptor` (`v0.2.0`), `stm` (`v0.2.0`), `fountain` (`v0.2.0`) | Lock-free `disruptor` (`PublishBatch` `72 ns/op` `0` allocs, LMAX `DiamondPipeline` `177 ns/op` `0` allocs & `WorkPool[T]`), `TL2` opacity `stm` (blocking `Retry()`, `AlwaysInvariant`, `TChan[T]` & 64-way `TMap[K,V]`), `SystematicRaptorCodec` $\text{GF}(256)$ fountain erasure recovery ($K$ symbols from any $K+2$ packets), QUIC migration/`0-RTT`/WebTransport datagrams, WebSocket, framed RPC, and tail-tolerant hedged `unified.Server`. |
| **`mvc/packs/scicomp`** | **`19`** (`+13` unique) | `tensor` (`v0.3.0`), `sim` (`v0.3.0`), `symplectic` (`v0.2.0`), `ode`, `sde` (`v0.4.0`), `infogeo` (`v0.2.0`), `eikonal` (`v0.2.0`), `fem` (`v0.3.0`), `tda` (`v0.3.0`), `sinkhorn` (`v0.3.0`), `control` (`v0.3.0`), `dg` (`v0.2.0`), `parareal` (`v0.2.0`), `unified` (`v0.11.0`), `fmm` (`v0.2.0`), `etdrk4` (`v0.2.0`), `tucker` (`v0.2.0`), `multigrid` (`v0.2.0`), `weno` (`v0.2.0`) | CPU-budgeted (`429` overload shedding) scientific endpoints: Ruge–Stüben Algebraic Multigrid (`BuildAMGHierarchy`, `SolveAMG`, `SolveAMGCG` 4–7 iteration convergence `< 1e-10` on $10^4\times$ jumping-conductivity PDEs) & geometric `SolveFMG2D` (`multigrid v0.2.0`); 5th-order Borges `WENO-Z` (`order 5.09`) + Toro `HLLC` & `SSP-RK3` 1D Euler Sod shock-tube (`SolveEuler1DWENOZ`, `0.22%` $L^1$ $\rho$ error, `3.8e-14` conservation defect, `weno v0.2.0`); 3D Octree `FMM`, Adaptive `ETDRK4(3)` Merton Jump-PIDE, 6D/10D Tensor-Train `TT-ALS`, Nodal LGL `DG` (`0 allocs/op`), `Parareal`/`MGRIT`, 3D DEC Hodge, Log-ODE RDEs, and NUTS/Control. |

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

## 2.6 Durable `queue` WAL Workers, Incremental `LSP` `v0.2.0` & the `rawgo` Inspector CLI

### Crash-Durable Background Jobs (`primitives/queue` `v0.3.0`)
Unlike volatile in-memory goroutine channels that lose work on `SIGTERM` or power loss, `primitives/queue` (`v0.3.0`) persists jobs in a CRC-protected write-ahead log with:
- **Visibility Leases & Heartbeats**: Workers acquire time-bounded leases; crashed workers' leases expire for deterministic redelivery.
- **Idempotency Keys & Dead-Letter Queues (DLQ)**: Deduplicates retried producer dispatches and isolates poison jobs after `MaxAttempts` with exponential jitter backoff.
- **Fair Tenant Quotas & Online Backup**: Prevents a single noisy tenant from starving shared worker pools and supports consistent online snapshots.

### Incremental UTF-16 Rope & Cross-Layer Language Server (`primitives/lsp` `v0.2.0`)
`primitives/lsp` (`v0.2.0`) upgrades `rawgo lsp` with an AVL-balanced UTF-16 incremental `TextRope` ($O(\log N)$ ranged `textDocument/didChange` edits with exact surrogate-pair code-unit indexing), LSP 3.17 delta semantic tokens (`semanticTokens/full/delta`), cross-layer `.go` controller + `.rawgo.html` / Blade template `WorkspaceEdit` rename refactoring, and diagnostic quick-fix code actions.

### The `rawgo` Developer & Operational Inspector CLI (`mvc/cmd/rawgo`)

`mvc/cmd/rawgo` compiles into a single static pure-Go binary providing development ergonomics, dependency/security audits, release orchestration, and **35+ live & offline forensic `--self-test` inspectors**:

| CLI Category | Commands (`go run ./cmd/rawgo <cmd>`) | Operational Purpose |
| :--- | :--- | :--- |
| **Boundary, Security & Release** | `verify-deps`, `audit`, `release-prepare`, `deploy-bundle`, `staging-check`, `doctor`, `primitives` | Cross-tag Go AST + ESM zero-deps proof, security/handoff SHA-256 audit, two-phase module staging (`301` tags), Ed25519 `systemd`/`launchd` bundle synthesis. |
| **Developer Workflow & Codegen** | `dev`, `lsp`, `typegen`, `scaffold`, `make:universal-view`, `make:live`, `routes`, `route:list`, `export:schemas`, `studio` | Live reload dev server, LSP 3.17 server (`lsp v0.2.0`: AVL UTF-16 `TextRope`, delta semantic tokens, cross-layer `.go` + `.rawgo.html` rename & quick-fixes), Go→TS/JSDoc typegen, route table JSON inspector, and view/live scaffolding. |
| **Lakehouse, OLAP, Succinct, CDC & Vector Forensics** | `sqlite-inspect`, `olap-succinct-inspect`, `lsm-inspect`, `tsdb-inspect`, `storage-inspect`, `journal-inspect`, `bson-inspect`, `search-inspect`, `vector-inspect`, `mcp-vector-inspect`, `egraph-datalog-inspect` | Offline B-Tree/WAL/`MERGE INTO`/morsel-parallel/SQL-PGQ/`DPccp`/Bloom/`ASOF JOIN` verification (`sqlite v0.15.0`), columnar `DataCube` + `0`-alloc `HLLSketch`/`DDSketch` + `WaveletFMIndex` + $O(1)$ `CompactRankSelect`/`SuccinctRMQ`/`LOUDSNavigator` (`olap`, `fmindex`, `succinct` `v0.2.0`), `Parquet`/`Roaring`/`Erasure`, MCP `2025-06-18` + `IVF-PQ`/`RaBitQ`, lattice `EClassAnalysis` & Magic-Sets `Datalog`. |
| **Distributed, Lock-Free/Fountain, Enclave/PQC/ORAM, Custody & Markets Forensics** | `vault-policy-sbom-inspect`, `disruptor-fountain-cdcl-inspect`, `raft-inspect`, `stream-inspect`, `gossip-inspect`, `actor-inspect`, `mesh-inspect`, `crdt-inspect`, `discovery-inspect`, `observe-inspect`, `reconcile-inspect`, `h3-inspect`, `mcp-inspect`, `wasm-inspect`, `zkp-inspect`, `frost-mpc-inspect`, `pqc-oram-inspect`, `orderbook-irrbb-inspect`, `gnap:inspect`, `frtb:inspect` | Enclave `TransitEngine` (`ML-DSA-65 + Ed25519`, Shamir `RekeyCeremony`, `LeaseTreeManager`) + Cedar ABAC ROBDD diff + `ZDD`/`CTL`/Rudell `BDD` + RFC 9162 `SBOM` OpenVEX (`vault`, `policy`, `bdd`, `sbom` `v0.2.0`), lock-free `Disruptor` + `TL2` `STM` + `GF(256)` Raptor `Fountain` + `2WL`/`DRAT` `CDCL`, Joint-Consensus `Raft`, FIPS 204/205 `PQC`/`Path-ORAM`/`RDP`, cost-scaling netting (`mincostflow`) + Basel III `SA-CVA`/`SMA`/`camt.053.001.10`/`IRRBB`/`LCR`/`NSFR`/`FRTB` (`ledger v0.12.0`), and `FROST`/`SPDZ`/`BFV`/`IPA`/`GKR`. |
| **Formal, Quant & SciComp Suites** | `hopf-amg-weno-inspect`, `pushout-tt-inspect`, `directed-dg-inspect`, `real-cohesive-inspect`, `cohesive-inspect`, `univalence-inspect`, `homotopy-inspect`, `proof-inspect`, `logic-inspect`, `quant-inspect`, `scicomp-inspect`, `saga-inspect` | Synthetic Hopf fibration $S^1 \hookrightarrow S^3 \to S^2$ ($H(\eta)=1$), James $J(A)$ & Serre spectral sequence (`gentzen v0.9.0`), Karp–Miller / Farkas / Siphon-Trap `Petri` PvP (`petri v0.2.0`), Ruge–Stüben `AMG`/`FMG` (`multigrid v0.2.0`), 5th-order Borges `WENO-Z` 1D Euler Sod shock-tube (`weno v0.2.0`), Faugère $F_4$ `Gröbner` (`grobner v0.2.0`), Pushouts/Torus/Mayer–Vietoris, Timed Automata `ExtraLUPlus`, 3D Octree `FMM`, Merton `ETDRK4`, 6D/10D `TT-ALS`, Nodal `DG`, `MGRIT`, and Farkas/Nelson–Oppen SMT. |

```sh
# Inspect registered MVC routes or run offline SQLite v0.15.0, OLAP/Succinct, Vault/Policy/SBOM, Disruptor/Fountain/CDCL & Wave VIII forensic self-tests:
cd mvc
CGO_ENABLED=0 go run ./cmd/rawgo routes
CGO_ENABLED=0 go run ./cmd/rawgo sqlite-inspect --self-test
CGO_ENABLED=0 go run ./cmd/rawgo olap-succinct-inspect --self-test
CGO_ENABLED=0 go run ./cmd/rawgo vault-policy-sbom-inspect --self-test
CGO_ENABLED=0 go run ./cmd/rawgo disruptor-fountain-cdcl-inspect --self-test
CGO_ENABLED=0 go run ./cmd/rawgo hopf-amg-weno-inspect --self-test
```
