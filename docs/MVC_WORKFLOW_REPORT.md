# RawGo MVC — Authenticated Edit Workflow Implementation & Verification Report

## 1. Executive Summary & Baseline vs. Delivered Changes

This report records the implementation and independent acceptance verification of the **RawGo MVC Authenticated Edit Workflow** (Prompts 1 & 2). The implementation delivers a Laravel-inspired application workflow with Go-native public interfaces (`http.Handler`, `context.Context`, `io.Reader`, `io.Writer`, `url.Values`) composed directly from RawGo's standalone zero-third-party-dependency primitives.

### 1.1 Baseline (What Existed Before This Change)

| Capability | Owning Module | Public Integration Point in MVC | Baseline Behavior Before Change |
| :--- | :--- | :--- | :--- |
| **MVC Composition & Operations** | `github.com/ericsonweah/rawgo/mvc` ([`mvc/mvc.go`](../mvc/mvc.go)) | `mvc.New`, `App.Start`, `App.Shutdown`, `App.ServeHTTP`, `App.RegisterOperation`, `App.ExecuteOperation`, `App.RenderView`, `App.RedirectWithFlash` | Composed all 68 standalone primitives; supported `incident.create` and `incident.generate_export` operations in `examples/opsboard`. |
| **HTTP Routing & Middleware Groups** | `github.com/ericsonweah/rawgo/primitives/router` ([`primitives/router/router.go`](../primitives/router/router.go)) | `app.Router.Group`, `app.Router.Get`/`Post`/`Put`/`Patch`/`Delete`, `.Name(...)`, `app.Router.URL(name, kv...)` | Supported named routes, method spoofing (`_method=PUT`/`PATCH`/`DELETE`), route groups, and standard `func(http.Handler) http.Handler` middleware. |
| **Authentication, Authorization & CSRF** | `github.com/ericsonweah/rawgo/primitives/security`, `github.com/ericsonweah/rawgo/primitives/session`, `github.com/ericsonweah/rawgo/primitives/auth`, `github.com/ericsonweah/rawgo/primitives/access` | `app.Sessions`, `app.CSRF`, `app.Gate`, `security.RequireAuthMiddleware`, `security.PrincipalFromContext`, `app.SetPrincipalResolver` | Session/Bearer auth middleware, BREACH-mitigated masked CSRF tokens, and RBAC/resource-ownership `Gate` policies (`incident.modify`). |
| **Validation & Safe Old Input** | `github.com/ericsonweah/rawgo/primitives/validation` ([`primitives/validation/validation.go`](../primitives/validation/validation.go)) | `validation.New()`, `validation.SanitizeOldInput`, `mvc.BindAndValidateForm` | Fluent and struct-tag validation (`Required`, `MinLen`, `MaxLen`, `In`, `NoControlChars`) and blacklisting of sensitive fields in `SanitizeOldInput`. |
| **Durable Persistence & Migrations** | `github.com/ericsonweah/rawgo/primitives/store` ([`primitives/store/store.go`](../primitives/store/store.go)) | `app.DB.WithTx`, `app.DB.WithReadTx`, `app.RegisterMigrations`, `app.Migrator.Up` | ACID WAL-backed relational/document table store with versioned migrations and rollback on error or context cancellation. |
| **Shared Blade-Like View & Browser Runtime** | `github.com/ericsonweah/rawgo/primitives/view` ([`primitives/view/view.go`](../primitives/view/view.go), [`blade.go`](../primitives/view/blade.go)) + `@rawgo/reactive` ([`frontend/reactive`](../frontend/reactive)) | `app.Views.RegisterPage`, `app.Views.RegisterPartial`, `app.Views.Render`, `app.Views.RenderBladeFragment` | Shared lexical and AST rules between Go `BladeLexer`/`BladeParser` and browser `@rawgo/reactive` `Lexer`/`Parser`/`Compiler`. |

### 1.2 What Changed (Targeted Additions for the Authenticated Edit Workflow)

1. **`github.com/ericsonweah/rawgo/primitives/view` ([`primitives/view/view.go`](../primitives/view/view.go#L2745-L2751))**:
   - Added `(*Engine).TemplateSource(name string) (string, bool)` so that a Blade partial registered once on the server (`partials/incident-preview-card`) can be retrieved directly from `app.Views` and supplied to the browser runtime without duplicating template strings.
2. **`github.com/ericsonweah/rawgo/primitives/validation` ([`primitives/validation/validation.go`](../primitives/validation/validation.go#L862-L878))**:
   - Added `OnlySafeOldInput(form url.Values, safeFields ...string) map[string]string` to combine explicit field allowlisting (`"title"`, `"summary"`, `"severity"`, `"status"`) with `SanitizeOldInput` and `IsSensitiveFieldName` / `IsSensitiveValueString` filtering so sensitive inputs (such as `audit_token`, passwords, or unexpected parameters) are never repopulated when validation fails.
3. **`github.com/ericsonweah/rawgo/mvc` ([`mvc/mvc.go`](../mvc/mvc.go#L1722-L1744), [`mvc/mvc.go`](../mvc/mvc.go#L2006-L2088))**:
   - Added `(*App).ResolvePrincipal(ctx context.Context, userID string) (*security.Principal, error)` so reusable business operations invoked from either HTTP controllers or CLI commands resolve principals through one contract.
   - Added `(*App).IsStarted() bool` and `(*App).IsStopped() bool` lifecycle inspection helpers and updated `(*App).Start(ctx)` so that if any startup step (such as a migration or adapter connection) fails, `app.shutdownLocked(ctx)` automatically cleans up all opened resources before returning the error.
4. **`github.com/ericsonweah/rawgo/examples/opsboard` ([`examples/opsboard/opsboard.go`](../examples/opsboard/opsboard.go), [`examples/opsboard/views.go`](../examples/opsboard/views.go), [`examples/opsboard/cmd/opsboard/main.go`](../examples/opsboard/cmd/opsboard/main.go))**:
   - Registered the reusable `"incident.update"` operation via `app.RegisterOperation("incident.update", ...)` enforcing actor resolution (`security.PrincipalFromContext(ctx)` or `actor_id` via `app.ResolvePrincipal`), authorization (`app.Gate.Authorize(ctx, actor, "incident.modify", existing)`), domain validation (`title`, `summary`, `severity`, `status`), transactional persistence (`app.DB.WithTx`), cache tag invalidation (`"incidents"`), and domain event publication (`"incident.updated"`).
   - Registered the shared Blade partial `partials/incident-preview-card` and the accessible server-rendered edit page `incidents/edit` (`GET /incidents/:id/edit` named `incidents.edit`, submitting to `PUT /incidents/:id` / `PATCH /incidents/:id` named `incidents.update`).
   - Associated every form `<label for="...">`, format hint (`#title-hint`, `#severity-hint`, `#status-hint`, `#summary-hint`, `#audit-token-hint`), and field error container (`#title-error`, `#severity-error`, `#status-error`, `#summary-error`) programmatically via `aria-describedby` and `aria-invalid="true"`.
   - Added the browser-side enhancement in `opsboardIsomorphicJS` that compiles the shared `partials/incident-preview-card` source via `@rawgo/reactive` (`Lexer`, `Parser`, `Compiler`), verifies server/browser HTML rendering parity and XSS escaping (`<script>` -> `&lt;script&gt;`), and live-renders `#incident-live-preview-region` on form `input`/`change` events.
   - Added `opsboard.RunCLI` and wired `cmd/opsboard/main.go` so CLI subcommands (`update-incident`, `create-incident`, `routes`) start only the resources they need (persistence + schema migrations, without starting the HTTP server, queue workers, or scheduler) and invoke the exact same `"incident.update"` operation.

---

## 2. Application Conventions & Architecture Boundaries

### 2.1 Middleware Execution Order

Requests entering `mvc.App.ServeHTTP` traverse the router middleware stack in deterministic outer-to-inner order:

1. **Global Router Middleware** (`mvc.New` in [`mvc/mvc.go`](../mvc/mvc.go#L1570-L1614)):
   - `observe.HTTPMiddleware(logger, metrics)` — W3C TraceContext/Correlation-ID propagation and request telemetry.
   - `app.Monitor.HTTPMiddleware` — Dimensional APM latency/error recording.
   - `security.SecurityHeadersMiddleware` — CSP, `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy`.
   - `limiter.Middleware` (when `Options.EnableRateLimit` is enabled) — Per-IP token-bucket rate limiting.
   - `sessMgr.Middleware` — Loads/persists encrypted & HMAC-signed session state (`session.FromContext(r.Context())`).
   - `app.sessionAndBearerAuthMiddleware` — Resolves `*security.Principal` via `app.ResolvePrincipal` and attaches it via `security.WithPrincipal`.
   - `csrf.Middleware` — Validates masked BREACH-mitigated CSRF tokens on state-changing HTTP methods (`POST`, `PUT`, `PATCH`, `DELETE`).
   - `sdspaEngine.Wrap` & `app.PWA.Wrap` — Progressive enhancement wrappers.
2. **Route Group Middleware** ([`examples/opsboard/opsboard.go`](../examples/opsboard/opsboard.go#L753)):
   - `authed := rt.Group("", security.RequireAuthMiddleware("/login"))` — Redirects unauthenticated browser requests (`303 See Other` to `/login`) before any controller action runs.
3. **Route-Specific Middleware**:
   - Any per-route middleware passed to `authed.Get(pattern, handler, mw...)` (e.g., `router.TimeoutMiddleware`).
4. **Controller Action -> Reusable Business Operation**:
   - Transport parsing (`r.ParseForm()`), delegating domain execution to `app.ExecuteOperation(r.Context(), "incident.update", ...)`.

### 2.2 Overriding MVC Defaults

Applications customize MVC defaults explicitly through `mvc.Options` at construction ([`mvc/mvc.go`](../mvc/mvc.go#L276-L355)):
- `Options.TemplateFuncs`: Overrides or extends template helper functions registered on `app.Views`.
- `Options.RateLimitPerMin`: Overrides the default 300 req/min rate limit threshold.
- `Options.CacheOptions`: Overrides L1 cache capacity and encryption key settings.
- Tested in [`TestMVCHTTPInteroperabilityDefaultOverrideCancellationAndCleanup`](../mvc/mvc_test.go#L1048-L1211).

### 2.3 CLI Actor & Permission Model

- The CLI command `opsboard update-incident <id> <title> <summary> <severity> <status> [--actor=<user_id>]` resolves the actor principal via `app.ResolvePrincipal(ctx, actorID)` (defaulting to `--actor=u-alice` when omitted) and passes `actor_id` into `app.ExecuteOperation(ctx, "incident.update", ...)`.
- Inside `"incident.update"`, `app.Gate.Authorize(ctx, actor, "incident.modify", existing)` enforces the exact same RBAC and ownership policy as the HTTP `PUT`/`PATCH /incidents/:id` endpoint (`admin` role may modify any incident; `member` role may modify only incidents where `owner_id == actor.ID`; `viewer` role is denied).
- When invoked in CLI mode, `opsboard.RunCLI` initializes only `app.DB` and `app.Migrator.Up(ctx)` — it never calls `app.Start(ctx)`, so no HTTP listener, background queue workers, or scheduler goroutines are started.

---

## 3. Quick Start & Reproducible Verification Commands (Acceptance Cases A–E)

### Quick Start (Run Server & CLI Locally)

```sh
# 1. Inspect registered routes via the CLI
cd examples/opsboard
go run ./cmd/opsboard routes

# 2. Create and update an incident via the CLI (using the shared business operations)
go run ./cmd/opsboard create-incident "Edge TLS Handshake Timeout" "Elevated TLS handshake latency in eu-west." "high" --actor=u-alice
go run ./cmd/opsboard update-incident <incident_id> "Edge TLS Handshake Mitigated" "Rotated session ticket keys and restored TLS latency." "critical" "resolved" --actor=u-alice

# 3. Start the interactive HTTP server on http://127.0.0.1:8080
go run ./cmd/opsboard
```

### Acceptance Case Matrix & Observed Results

| Case | Requirement | Reproducible Command | Observed Result |
| :--- | :--- | :--- | :--- |
| **Case A** | Authenticated, authorized user loads accessible server-rendered edit form via named route (`incidents.edit`) inside middleware group (`authed`); works with JS disabled. | `cd examples/opsboard && go test -race -v -run TestAuthenticatedEditWorkflowEndToEndCLIAndBrowserParity ./...` | `PASS`: `app.Router.URL("incidents.edit", "id", incID)` resolves `/incidents/<id>/edit`; form labels (`<label for="...">`), hints (`#title-hint`, etc.), and errors (`#title-error`, etc.) are associated via `aria-describedby`; Headless Chrome with `--disable-javascript` (`script-src 'none'`) renders the complete edit form and preview card; full submission flow succeeds without JS. |
| **Case B** | Unauthenticated (`303 /login`), unauthorized (`bob` & `viewer` -> `403 Forbidden`), invalid CSRF (`403 Forbidden`), and invalid fields (`422` with field errors, restored safe inputs, excluded sensitive `audit_token`) each leave the stored record intact. | `cd examples/opsboard && go test -race -v -run TestAuthenticatedEditWorkflowEndToEndCLIAndBrowserParity ./...` | `PASS`: Every rejected request returns the documented HTTP status (`303`, `403`, `403`, `422`), restores `title="ab"` and `summary="short"`, omits `SensitiveAuditSecretNeverRepopulate!999`, sets `aria-invalid="true"`, and leaves the stored record in `app.DB` untouched after each check. |
| **Case C** | Valid submission persists changes, redirects (`303 /dashboard`), shows saved values on fresh DB read; browser enhancement uses the same Blade-like view (`partials/incident-preview-card`) with equivalent rendering and XSS escaping. | `cd examples/opsboard && go test -race -v -run TestAuthenticatedEditWorkflowEndToEndCLIAndBrowserParity ./...` | `PASS`: `PUT /incidents/<id>` persists changes and recalculates `sla_tier="Tier-1 (15m)"`, redirects `303` to `/dashboard`, and Headless Chrome with JS enabled compiles `partials/incident-preview-card` via `@rawgo/reactive` (`Lexer`, `Parser`, `Compiler`), setting `data-opsboard-edit-parity="true"`, `data-opsboard-edit-xss-escaped="true"`, and `data-opsboard-edit-preview="verified"`. |
| **Case D** | CLI `update-incident` calls the same `"incident.update"` operation, enforces actor/permission & domain validation, starts only needed resources, and verifies persisted result. | `cd examples/opsboard && go test -race -v -run TestAuthenticatedEditWorkflowEndToEndCLIAndBrowserParity ./...` | `PASS`: `opsboard.RunCLI` rejects `--actor=u-bob` with `security.ErrForbidden`, rejects short `title="no"` with `validation.Errors`, and updates the incident with `--actor=u-alice` (`CLI updated incident: ... status=resolved sla=Tier-2 (1h) actor=u-alice`) without starting HTTP or background workers. |
| **Case E** | Bidirectional `net/http` interop (ordinary handler/middleware in MVC; MVC mounted in `http.NewServeMux`), direct standalone primitive use (`examples/standalone-showcase`), default override, context cancellation, and startup-failure cleanup. | `cd mvc && go test -race -v -run TestMVCHTTPInteroperabilityDefaultOverrideCancellationAndCleanup .` and `cd examples/standalone-showcase && go test -race -v ./...` | `PASS`: Standard `http.Handler` & middleware run in `group-mw->route-mw->handler` order; `http.StripPrefix("/mvc", app)` coexists with `/native-go/health` on `http.NewServeMux`; `Options.TemplateFuncs` override renders `[CUSTOM:OPS-READY]`; pre-cancelled `context.Context` aborts `DB.WithTx` leaving `"INITIAL"` intact; failed migration during `app.Start(ctx)` cleans up resources (`app.IsStopped() == true`). |

---

## 4. Direct Standalone Primitive Use vs. MVC Public API Call Sites

| Standalone Primitive | Direct Standalone Use (`examples/standalone-showcase/main.go`) | Where `mvc` Calls the Same Public API (`mvc/mvc.go`) |
| :--- | :--- | :--- |
| `github.com/ericsonweah/rawgo/primitives/router` | `rt := router.New(router.Options{})`, `rt.Use(...)`, `rt.Post("/notes", ...)`, `rt.Get("/notes/:id", ...)` ([`main.go`](../examples/standalone-showcase/main.go#L61-L108)) | `rt := router.New(router.Options{...})`, `rt.Use(...)`, `rt.Group(...)`, `rt.Mount(...)` ([`mvc/mvc.go`](../mvc/mvc.go#L1017-L1656)) |
| `github.com/ericsonweah/rawgo/primitives/security` | `security.SecurityHeadersMiddleware(...)` ([`main.go`](../examples/standalone-showcase/main.go#L62)) | `security.SecurityHeadersMiddleware(...)`, `security.NewCSRFProtector(...)`, `security.NewGate("admin")` ([`mvc/mvc.go`](../mvc/mvc.go#L620-L632), [`mvc/mvc.go`](../mvc/mvc.go#L1575)) |
| `github.com/ericsonweah/rawgo/primitives/validation` | `validation.New().Required(...).MinLen(...).MaxLen(...)` ([`main.go`](../examples/standalone-showcase/main.go#L72-L76)) | `validation.New()`, `validation.SanitizeOldInput`, `validation.OnlySafeOldInput` ([`mvc/validator_mvc.go`](../mvc/validator_mvc.go), [`examples/opsboard/opsboard.go`](../examples/opsboard/opsboard.go#L616-L629)) |
| `github.com/ericsonweah/rawgo/primitives/store` | `db, err := store.Open(...)`, `db.WithTx`, `db.WithReadTx` ([`main.go`](../examples/standalone-showcase/main.go#L35-L99)) | `db, err := store.Open(...)`, `store.NewMigrator(app.DB, ...)` ([`mvc/mvc.go`](../mvc/mvc.go#L725), [`mvc/mvc.go`](../mvc/mvc.go#L1761)) |
| `github.com/ericsonweah/rawgo/primitives/view` | `view.NewEngine(...)`, `RegisterPartial`, `RegisterPage`, `Render`, `TemplateSource` ([`primitives/view/view.go`](../primitives/view/view.go)) | `views := view.NewEngine(assets, extraFuncs)`, `app.Views.Render(...)` ([`mvc/mvc.go`](../mvc/mvc.go#L1083), [`mvc/mvc.go`](../mvc/mvc.go#L2326)) |

---

## 5. Performance Benchmark: Baseline `net/http` vs. `mvc.App` Authenticated Edit Workload

Measured on `darwin/amd64` (`Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz`, Go `1.27.3`) via `cd mvc && go test -bench=EditWorkflow -benchmem .`:

| Benchmark | Iterations | Latency (`ns/op`) | Bytes (`B/op`) | Allocations (`allocs/op`) |
| :--- | :--- | :--- | :--- | :--- |
| `BenchmarkBaselineNetHTTPEditWorkflow-12` (Direct primitives over `net/http`) | 30 | `41,212,296 ns/op` (`~41.21 ms`) | `29,918 B/op` | `247 allocs/op` |
| `BenchmarkMVCAuthenticatedEditWorkflow-12` (`mvc.App` + `ExecuteOperation("incident.update")`) | 28 | `42,004,968 ns/op` (`~42.00 ms`) | `60,999 B/op` | `511 allocs/op` |

- **Observation**: Both workloads are dominated by durable WAL disk `fsync` in `store.DB.WithTx` (`~41.2 ms` vs `~42.0 ms`, a `< 2%` wall-clock difference). The MVC layer adds `~31 KB` and `264` allocations per request to provide full W3C trace enrichment, dimensional APM metrics, security headers, durable file-backed session management, and operation event telemetry.

---

## 6. Dependency Hygiene, Isolated Builds & Release Order Notes

1. **Zero Third-Party Dependencies**:
   - Every standalone primitive `go.mod` (`primitives/*/go.mod`) declares zero `require` and zero `replace` directives.
   - `go list -m all` and `go list -deps -test ./...` across `primitives/config`, `primitives/router`, `primitives/security`, `primitives/session`, `primitives/validation`, `primitives/store`, and `primitives/view` resolve exclusively to Go standard-library packages and the primitive's own package.
2. **Isolated `GOWORK=off` Verification & External Consumer Build**:
   - Each affected primitive builds and passes `GOWORK=off go test -race ./...` when copied into an isolated temporary directory outside the repository with no sibling modules.
   - Local unreleased development uses relative `replace` directives in `mvc/go.mod` and `examples/*/go.mod`. For clean external `go install` / `go get` consumption without local `replace` directives, publish the standalone `primitives/*` modules first (in any order, as they have zero inter-primitive dependencies), followed by `mvc`, and then consuming applications (`cd mvc && go run ./cmd/rawgo release-prepare --self-test --root ..`).
3. **Operational Prerequisites & Remaining Limitations**:
   - **Operational Prerequisites**: None required for default local execution (`store.DB` and `session.FileStore` use a local `DATA_DIR` directory; Google Chrome is optional and used only for headless browser DOM verification tests).
   - **Remaining Limitations**: Public module path publication remains gated on owner supply of a public module namespace and remote repository credentials, per standing policy in `AGENTS.md`.
- **System and MVC Upgrade Program Cross-Reference**: For the 14-outcome System and MVC Upgrade Program (isomorphic Blade + CommonMark + lossless `int64`/`PortableMoney`, 5-tier state precedence, live server↔browser conformance, SQLite/`rawmongo` hybrid outbox, RFC 9700 PKCE OAuth2/OIDC, multi-product loan servicing, `rawgo-unified` CPU fairness, runnable showcases, and `-count=3` benchmarks), see [`docs/SYSTEM_AND_MVC_UPGRADE_GUIDE.md`](SYSTEM_AND_MVC_UPGRADE_GUIDE.md).
