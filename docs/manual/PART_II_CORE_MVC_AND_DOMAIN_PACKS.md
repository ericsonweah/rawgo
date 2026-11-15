# Part II — Composition Spectrum: Standalone Go, `mvc/core`, 7 Domain Packs & Full-Stack `mvc`

[← Part I: Foundations & Boundaries](PART_I_FOUNDATIONS_AND_BOUNDARIES.md) | [Portal (`INDEX.md`)](INDEX.md) | [Next: Part III — Isomorphic Blade, Live & Vanilla ESM →](PART_III_ISOMORPHIC_BLADE_LIVE_AND_VANILLA_ESM.md)

RawGo treats **standalone ordinary-Go composition** and **opinionated MVC composition** as first-class citizens. Because `mvc` (`v1.3.0`), `mvc/core`, and `mvc/packs/*` compose standalone primitives exclusively through their supported public APIs—never via private forks or hidden internal packages—engineering teams can pick the exact weight class a service requires and move along the spectrum without rewriting domain logic.

---

## 2.1 Choosing Your Composition Tier

| Dimension | Tier 1: Standalone Primitives | Tier 2: `mvc/core` Kernel | Tier 3: `mvc/core` + Domain Packs | Tier 4: Root `mvc.App` (`v1.3.0`) |
| :--- | :--- | :--- | :--- | :--- |
| **Go Import Path** | `github.com/ericsonweah/rawgo/primitives/<name>` | `github.com/ericsonweah/rawgo/mvc/core` | `mvc/core` + `mvc/packs/{ai,commerce,data,...}` | `github.com/ericsonweah/rawgo/mvc` |
| **Primitives Compiled** | `1..N` chosen explicitly | **20** essential web/app primitives | `20` + pack-selected primitives | All **300** primitives (`IntegratedPrimitives()`) |
| **Go 1.27 Module Pruning** | Minimal (`0` `require` per primitive) | Fast cold compile via lazy pruning | Pay only for attached domain packs | Kitchen-sink sovereign monolith |
| **Lifecycle Contract** | Direct `Open` / `Start` / `Close` | `core.New` → `Start(ctx)` → `Shutdown(ctx)` | Automatic `Extension.Attach/Start/Shutdown` | Full `mvc.New` → `Start(ctx)` → `Shutdown(ctx)` |
| **Ideal Workload** | CLI daemons (`rawx-ops`), sidecars, embedded libraries, microservices | SaaS web apps, REST/HTML APIs, admin portals | AI/MCP agents, FinTech desks, SQLite+RAG apps, scientific APIs | Flagship multi-protocol platforms (`opsboard`, `global-fx-treasury`, `epistemic-quant-lab`) |

```mermaid
flowchart LR
    T1["Tier 1: Standalone Primitives (1..N modules, 0 MVC)"]
    T2["Tier 2: mvc/core (20-Primitive Web/App Kernel)"]
    T3["Tier 3: mvc/core + 1..7 Domain Packs (ai, commerce, data, observability, ops, protocol, scicomp)"]
    T4["Tier 4: Full-Stack mvc.App v1.3.0 (All 300 Primitives)"]

    T1 -->|"Add opinionated HTTP/Auth/Session/Queue wiring"| T2
    T2 -->|"Attach core.Extension packs on demand"| T3
    T3 -->|"Pre-wire full 300-primitive sovereign runtime"| T4
```

---

## 2.2 Inside the 20-Primitive `mvc/core` Kernel

`github.com/ericsonweah/rawgo/mvc/core` (`mvc/core/core.go`) wires the **20 foundational web and application primitives** with HKDF key derivation (`APP_SECRET` + rotation ring `APP_PREVIOUS_SECRET`), `/livez` and `/readyz` probes, session management, CSRF/rate-limit middleware, Blade view rendering, and durable background workers:

| Category | Primitives in `core.CorePrimitives()` (`20` Total) | Wired `core.App` Fields |
| :--- | :--- | :--- |
| **Configuration & CLI** | `dotenv`, `config`, `console` | `DotEnv`, `Config`, `Console` |
| **Observability** | `observe` (`v0.2.0`) | `Logger` (redacting JSON ring), `Metrics` (`MaxSeries: 4096`), `Health` (`/livez`, `/readyz`) |
| **Security & Identity** | `hash`, `jwt`, `security` (`v0.2.0`), `auth` (`v0.9.0`), `access` (`v0.3.0`), `session` | `Passwords` (Argon2id/PBKDF2), `TokenSigner`, `JWTService`, `CSRF`, `RateLimiter`, `Auth`, `AuthGate`, `Access`, `AccessGuard`, `Sessions` |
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

| Pack Import Path | Composed Primitives (`mvc/v1.3.0`) | Key Mounted Capabilities & Endpoints |
| :--- | :--- | :--- |
| **`mvc/packs/ai`** | `ai`, `mcp`, `vector`, `smt` (`v0.2.0`), `kripke` (`v0.3.0`), `belief` (`v0.2.0`), `causal` (`v0.2.0`), `gentzen` (`v0.4.0`), `lattice` (`v0.2.0`), `egraph` (`v0.2.0`) | Streamable HTTP+SSE MCP server (`/_packs/ai/mcp`), HNSW/flat `vector.Index`, `ProofGuardedMCPMiddleware` & `EvaluateProofGuard` (Farkas + `KD`/`LP` CEGAR), `SynthesizeConflictAwareAGMRAG`, `VerifyConstructivePolicyWitness`, `VerifyCubicalAndCategoricalPipeline` (`/_packs/ai/cubical-categorical`). |
| **`mvc/packs/commerce`** | `payment`, `ledger` (`v0.7.0`), `sde` (`v0.3.0`), `mehrotra` (`v0.3.0`), `evt` (`v0.2.0`), `copula` (`v0.2.0`), `ot` (`v0.2.0`), `sinkhorn` (`v0.2.0`), `tda` (`v0.2.0`), `fem` (`v0.2.0`), `pdf`, `i18n`, `feature` | Multi-provider `payment.Engine` + HMAC webhooks, `ledger.Engine` double-entry GL/SIMM/PvP, ISO 32000-1 PDF 1.7 invoicing, CLDR `i18n`, `feature` flags, plus exact `math/big.Rat` → `int64` quant bridges (`OptimizeWassersteinDROHold`, `EvaluateRegimeWassersteinBarycenterMarginHold`, `EvaluateTopologicalRegimeMarginHold`). |
| **`mvc/packs/data`** | `sqlite` (`v0.10.0`), `sql` (`v0.3.0`), `search` | Pure-Go SQLite 3 (`WAL`, `JSONB`, `FTS5`, `R-Tree`, `AES-256-GCM`, `Changeset`), `sql.DB` MySQL/PostgreSQL/SQLite query builder & ORM, BM25F `search.Engine`, `/_packs/data/status` + `/readyz` SQLite probe. |
| **`mvc/packs/observability`** | `telemetry` (`v0.2.0`), `monitor` (`v0.2.0`), `waf` | W3C TraceContext `telemetry.Tracer` with key redaction, `monitor.Monitor` readiness/liveness SLO probes, OWASP-rule `waf.Shield` L7 request inspection (`/_packs/observability/*`). |
| **`mvc/packs/ops`** | `deploy` (`v0.5.0`), `pm` (`v0.2.0`), `vault` (`v0.2.0`), `acme`, `sessiontype` (`v0.2.0`), `workflow` (`v0.2.0`), `mtl` (`v0.2.0`), `pdr` (`v0.2.0`), `bft` (`v0.2.0`), `control` (`v0.2.0`) | Ed25519 ops bundles, `QuorumRolloutCoordinator`, `DynamicCertRotator`, Shamir-unsealed `vault.Vault` KMS, ACME TLS, `pm.Supervisor`, Girard `ILL` linear sagas (`StatusQuarantined`), IC3/PDR + HotStuff invariant verifiers, and $H_\infty$ game controllers. |
| **`mvc/packs/protocol`** | `quic` (`v0.2.0`), `ws` (`v0.2.0`), `rpc` (`v0.2.0`), `unified` (`v0.9.0`) | RFC 9000/9114 HTTP/3 + RFC 9297 WebTransport (`quic`), RFC 6455 WebSocket upgrader (`ws`), framed `rpc.Server`, and single-port `unified.Server` with `DrainController` & `SCM_RIGHTS` handoff. |
| **`mvc/packs/scicomp`** | `tensor` (`v0.3.0`), `sim` (`v0.3.0`), `symplectic` (`v0.2.0`), `ode`, `sde` (`v0.3.0`), `infogeo` (`v0.2.0`), `eikonal` (`v0.2.0`), `fem` (`v0.2.0`), `unified` (`v0.9.0`) | CPU-budgeted (`429` overload shedding) scientific endpoints: `RunBayesianLinearNUTS`, `RunLotkaVolterraAdjoint`, `RunSymplecticLyapunov`, `RunGPMarginalGrad` (`HyperDual` Hessians), `RunInformationGeometryDiagnostics`, and `RunViscosityHJBAndIsaacsDiagnostics`. |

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

## 2.6 Durable `queue` WAL Workers, `scheduler` & the `rawgo` Inspector CLI

### Crash-Durable Background Jobs (`primitives/queue` `v0.3.0`)
Unlike volatile in-memory goroutine channels that lose work on `SIGTERM` or power loss, `primitives/queue` (`v0.3.0`) persists jobs in a CRC-protected write-ahead log with:
- **Visibility Leases & Heartbeats**: Workers acquire time-bounded leases; crashed workers' leases expire for deterministic redelivery.
- **Idempotency Keys & Dead-Letter Queues (DLQ)**: Deduplicates retried producer dispatches and isolates poison jobs after `MaxAttempts` with exponential jitter backoff.
- **Fair Tenant Quotas & Online Backup**: Prevents a single noisy tenant from starving shared worker pools and supports consistent online snapshots.

### The `rawgo` Developer & Operational Inspector CLI (`mvc/cmd/rawgo`)

`mvc/cmd/rawgo` compiles into a single static pure-Go binary providing development ergonomics, dependency/security audits, release orchestration, and **18+ live & offline forensic `--self-test` inspectors**:

| CLI Category | Commands (`go run ./cmd/rawgo <cmd>`) | Operational Purpose |
| :--- | :--- | :--- |
| **Boundary, Security & Release** | `verify-deps`, `audit`, `release-prepare`, `deploy-bundle`, `staging-check`, `doctor`, `primitives` | Cross-tag Go AST + ESM zero-deps proof, security/handoff SHA-256 audit, two-phase module staging, Ed25519 `systemd`/`launchd` bundle synthesis. |
| **Developer Workflow & Codegen** | `dev`, `lsp`, `typegen`, `scaffold`, `make:universal-view`, `make:live`, `routes`, `export:schemas`, `studio` | Live reload dev server, LSP 3.17 server (Go/Blade/`.env`/`i18n`), Go→TS/JSDoc typegen, route table JSON inspector, and view/live scaffolding. |
| **Persistence & Search Forensics** | `sqlite-inspect`, `lsm-inspect`, `tsdb-inspect`, `storage-inspect`, `journal-inspect`, `bson-inspect`, `search-inspect`, `vector-inspect` | Offline B-Tree/WAL/`sqlite_stat4`/changeset/checksum verification, `RGLSMWL2` SSTable v2 & MVCC inspection, `RWTSWAL1` Gorilla TSDB verification. |
| **Distributed & Mesh Forensics** | `raft-inspect`, `stream-inspect`, `gossip-inspect`, `actor-inspect`, `mesh-inspect`, `crdt-inspect`, `discovery-inspect`, `observe-inspect`, `reconcile-inspect`, `h3-inspect`, `mcp-inspect` | Quorum WAL `RWFTWAL1` & torn-tail verification, `RWSMWAL1` read-committed broker checks, SWIM/Merkle sync, `/xds/v1/*` LKG NACK proofs, HTTP/3 + MCP probes. |
| **Formal, Quant & SciComp Suites** | `logic-inspect`, `quant-inspect`, `scicomp-inspect`, `saga-inspect`, `proof-inspect`, `homotopy-inspect` | Machine-checked Farkas/KD/LP/AGM/Rung-3 proofs, DRO/OT/TDA→`int64` ledger conservation, NUTS/Pontryagin/Lyapunov accuracy, ILL sagas, MLTT/Cubical/E-Graph/BFT/PDR invariants. |

```sh
# Inspect registered MVC routes or run offline SQLite & Raft WAL forensic self-tests:
cd mvc
CGO_ENABLED=0 go run ./cmd/rawgo routes
CGO_ENABLED=0 go run ./cmd/rawgo sqlite-inspect --self-test
CGO_ENABLED=0 go run ./cmd/rawgo raft-inspect --self-test
CGO_ENABLED=0 go run ./cmd/rawgo homotopy-inspect --self-test
```
