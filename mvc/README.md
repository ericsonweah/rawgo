# `rawgo-mvc` (`github.com/ericsonweah/rawgo/mvc`)

`rawgo-mvc` (`github.com/ericsonweah/rawgo/mvc`) is RawGo's opinionated, batteries-included full-stack MVC application composition framework and CLI (`mvc/cmd/rawgo`).

It is **not** another standalone primitive and does not re-implement foundational capabilities. Instead, it connects RawGo's **42 standalone zero-third-party-dependency primitives** through their public APIs into a cohesive developer experience covering configuration, dependency injection, modular boundaries, selective runtime lifecycle, HTTP trust boundaries, server-rendered + reactive browser workflows, background work, and operational tooling.

---

## 1. Capability Ownership Map (42 Integrated Primitives)

Every standalone primitive in `primitives/*` has zero `require`/`replace` directives in its `go.mod` and builds/tests in complete isolation (`GOWORK=off GOPROXY=off`). `rawgo-mvc` composes them strictly one-way (`mvc -> primitives/*`):

| Capability Domain | Owning Standalone Primitive(s) | MVC Composition Responsibility (`github.com/ericsonweah/rawgo/mvc`) |
|---|---|---|
| Environment & Typed Config | `primitives/dotenv`, `primitives/config` | `WithDotEnv` adapter (`dotenv.Environment` -> `config.LoaderFunc`), `DefaultSchema()` validation, secret redaction (`APP_SECRET`, `APP_PREVIOUS_SECRET`, `MONGO_URI`, `REDIS_URL`), and startup validation in `mvc.New`. |
| Dependency Injection & Modules | Go generics + `mvc.Container` / `mvc.ModuleSpec` | Explicit constructor injection (`Provide`, `ProvideTyped`, `Resolve`, `ResolveTyped`) with `LifetimeSingleton`, `LifetimeScoped` (per-request/per-operation), and `LifetimeTransient`; topological cycle/duplicate/missing-dependency diagnostics (`Validate`, `BootEager`); bounded `ModuleSpec` registration (`RegisterModule`). |
| Lifecycle & Resource Ownership | `mvc.App` state machine + `primitives/pm` | Explicit `LifecycleState` (`StateConstructed` -> `StateBooting` -> `StateRunning` -> `StateStopping` -> `StateStopped` / `StateFailed`), selective runtime modes (`ModeFull`, `ModeHTTP`, `ModeWorker`, `ModeCLI`) via `StartWithOptions`, deterministic reverse-order partial-startup unwinding (`StartupError`), and `ManagedResource` (`OwnedByFramework` vs external caller-owned resources). |
| Routing, HTTP & Trust Boundaries | `primitives/router`, `primitives/http`, `primitives/security` | Pre-wired middleware stack (`Observe`, `Monitor`, `SecurityHeaders`, `Session`, `PrincipalResolver`, `CSRF`), plus `TrustBoundaryMiddleware` (`MaxBodyBytes`, `AllowedHosts`, `TrustedProxies` `X-Forwarded-For` parsing, browser `Origin`/`Sec-Fetch-Site` validation), `BindAndValidateRequest`, and `WriteProductionSafeError`. |
| Authentication, Authorization & Crypto | `primitives/auth`, `primitives/access`, `primitives/security`, `primitives/hash`, `primitives/jwt`, `primitives/session` | Session cookie + Bearer token authentication, MFA/WebAuthn/OAuth2/API-key flows (`auth_mvc.go`), RBAC/ABAC policy gates (`access_mvc.go`), Argon2id/scrypt/PBKDF2 password hashing (`hash`), EdDSA/RS256/HS256 JWTs (`jwt`), and durable file-backed sessions (`session`). |
| Validation, Helpers & Support | `primitives/validation`, `primitives/helpers`, `primitives/support`, `primitives/phone`, `primitives/faker` | Server-side form/JSON/struct validation (`validation`), old-input sanitization (`SanitizeOldInput`), E.164 phone & OTP verification (`phone_mvc.go`), deterministic seeding (`faker_mvc.go`), and collection/value utilities (`helpers`, `support`). |
| Persistence, Caching & Storage | `primitives/store`, `primitives/bson`, `primitives/rawmongo`, `primitives/cache`, `primitives/redis`, `primitives/storage`, `primitives/journal` | ACID WAL relational store (`app.DB`), transactional outbox (`PublishAfterCommit`, `JournalAfterCommit`), BSON HTTP/cache codecs (`bson`), MongoDB wire-protocol ORM & migrations (`rawmongo_mvc.go`), L1/L2 memory+file+Redis cache (`cache`, `redis`), content-addressed blob storage (`fs_mvc.go`), and CRC32C append-only event journal (`journal_mvc.go`). |
| Views, Live UI & Browser Transport | `primitives/view`, `primitives/sdspa`, `primitives/live`, `primitives/realtime`, `primitives/ws` | Canonical `resources/views/` root (`Options.ViewsDir` / `VIEWS_DIR`), isomorphic Blade view contract (`1.0.0`) with `/_view/artifacts` and `RenderIsomorphicViewScripts` (`view`), Server-Driven SPA fragment swap & prefetch (`sdspa`), stateful reactive `live` components over WebSocket (`live`), SSE broker with `Last-Event-ID` replay (`realtime`), and RFC 6455 WebSocket hub (`ws_mvc.go`). |
| Events, Queue, Scheduling, Mail & Notifications | `primitives/event`, `primitives/queue`, `primitives/scheduler`, `primitives/mail`, `primitives/notify` | In-process synchronous + bounded async event bus (`events_mvc.go`), durable retry/DLQ background job queue (`queue`), standalone one-time/interval/IANA-timezone cron scheduler with queue bridge (`scheduler_mvc.go`), SMTP/MIME/DKIM mailer (`mail_mvc.go`), and multi-channel notifications (`in_app`, `mail`, `realtime`, signed `webhook`). |
| Observability, Logging & Runtime Ops | `primitives/observe`, `primitives/logger`, `primitives/monitor`, `primitives/console`, `primitives/discovery`, `primitives/microservice`, `primitives/tcp`, `primitives/udp`, `primitives/cicd`, `primitives/payment`, `primitives/reconcile`, `primitives/concurrency` | W3C `traceparent` propagation + metrics (`observe`), redacted rotating structured logs (`logger_mvc.go`), APM alerting (`monitor_mvc.go`), CLI console (`console_mvc.go`), service discovery (`discovery_mvc.go`), in-process RPC/saga orchestration (`microservice_mvc.go`), TCP/UDP servers (`tcp_mvc.go`, `udp_mvc.go`), CI/CD pipelines (`cicd_mvc.go`), idempotent payment ledger (`payment_mvc.go`), state-convergence reconciliation engine (`reconcile_mvc.go`), and bounded task execution, task groups, concurrent pipelines & resource budgets (`concurrency_mvc.go`). |

---

## 2. Application Composition, Dependency Injection & Modularity

`rawgo-mvc` avoids ambient global state and reflection magic:

```go
app, err := mvc.New(mvc.Options{Config: cfg})
if err != nil {
    log.Fatal(err)
}

// Register a bounded domain module with explicit dependencies, routes, operations, and lifecycle hooks.
err = app.RegisterModule(mvc.ModuleSpec{
    Name: "billing",
    Providers: []mvc.ServiceRegistration{
        mvc.ProvideTyped[*BillingRepo](mvc.LifetimeSingleton, true, func(ctx context.Context, s *mvc.Scope) (*BillingRepo, error) {
            return NewBillingRepo(app.DB), nil
        }),
        mvc.ProvideTyped[*CheckoutUnitOfWork](mvc.LifetimeScoped, false, func(ctx context.Context, s *mvc.Scope) (*CheckoutUnitOfWork, error) {
            repo, err := mvc.ResolveTyped[*BillingRepo](ctx, s)
            if err != nil {
                return nil, err
            }
            return NewCheckoutUnitOfWork(repo), nil
        }),
    },
    Routes: func(a *mvc.App) {
        a.Router.Post("/billing/charge", handleCharge(a))
    },
    Operations: map[string]mvc.OperationFunc{
        "billing.charge": runChargeOperation,
    },
})
```

### Container Guarantees
- **Lifetimes**: `LifetimeSingleton` (instantiated once per `Container`, closed in reverse initialization order), `LifetimeScoped` (instantiated once per HTTP request or operation `Scope`, closed when `scope.Close` runs), and `LifetimeTransient` (fresh instance per resolution).
- **Fail-Fast Diagnostics**:
  - Duplicate service keys fail immediately with `mvc/container: duplicate registration for service "<key>"`.
  - Missing dependencies fail with `mvc/container: unregistered dependency "<dep>" required by "<caller>"`.
  - Circular dependencies fail deterministically with the exact cycle chain (`mvc/container: circular dependency detected: A -> B -> A`).

---

## 3. Selective Lifecycle, Partial-Startup Unwinding & Resource Ownership

Applications can boot all subsystems (`ModeFull`) or only the subsystems required for a specific process role (`ModeHTTP`, `ModeWorker`, `ModeCLI`):

```go
// Start only background queue workers and scheduled jobs (skipping HTTP/TCP/UDP listeners):
err := app.StartWithOptions(ctx, mvc.StartOptions{
    Mode: mvc.ModeWorker,
})
```

- **Partial-Startup Unwinding**: If any migration, module `OnStart` hook, or managed resource fails during `StartWithOptions`, `rawgo-mvc` transitions to `StateFailed`, unwinds every resource started during that attempt in **strict reverse order**, and returns a `*mvc.StartupError` containing both the causal `Err` and any `UnwindErrors`.
- **Resource Ownership (`OwnedByFramework`)**: Resources registered via `app.RegisterResource(mvc.ManagedResource{Name: "ext-db", OwnedByFramework: false, ...})` are started during `StartWithOptions`, but their `Stop` callback is **skipped** during `ShutdownGraceful` so externally managed connection pools remain under caller control.
- **Detached Background Context (`app.BackgroundContext`)**: Copies the request's `observe.TraceContext`, correlation ID, and `security.Principal` into a new context governed by its own timeout rather than the HTTP request's cancellation lifetime.

---

## 4. HTTP Trust Boundaries & Production-Safe Error Handling

```go
app.Router.Use(app.TrustBoundaryMiddleware(mvc.TrustBoundaryConfig{
    MaxBodyBytes:         1 << 20, // 1 MiB
    AllowedHosts:         []string{"ops.example.com", "*.internal.example.com"},
    TrustedProxies:       []string{"10.0.0.0/8", "127.0.0.1"},
    EnforceBrowserOrigin: true,
}))
```

- **Host Header Validation**: Rejects unrecognized `Host` headers with `400 Bad Request`.
- **Proxy Trust (`X-Forwarded-For`)**: Only parses `X-Forwarded-For` when `r.RemoteAddr` belongs to `TrustedProxies` (walking right-to-left to select the first non-trusted client IP); ignores spoofed headers from untrusted peers and stores the verified IP in `mvc.ResolvedClientIPFromContext(r.Context())`.
- **Browser Cross-Origin Protection**: Rejects state-changing requests (`POST`, `PUT`, `PATCH`, `DELETE`) carrying cross-site `Sec-Fetch-Site` or mismatched `Origin` headers with `403 Forbidden`.
- **Production-Safe Errors (`app.WriteProductionSafeError`)**: Logs internal errors with `trace_id` to `app.Logger` while omitting internal error strings from HTTP JSON/HTML responses when `APP_ENV=production`.

---

## 5. Canonical View Root & Isomorphic View Hydration (`1.0.0`)

`rawgo-mvc` configures a single canonical view root for both Go server-side rendering (`primitives/view`) and browser rendering/hydration (`@rawgo/reactive` / `@rawgo/view/universal`):

- **Default View Root**: `resources/views` (override via `mvc.Options{ViewsDir: "..."}` or `VIEWS_DIR` in configuration; existing programmatic `RegisterLayout`/`RegisterPartial`/`RegisterPage`/`RegisterComponent` calls remain 100% compatible).
- **Development Reload vs. Production Caching**: Enabled automatically when `APP_ENV` is `development`, `dev`, `local`, or `test` (`app.Views.SetDevReload(true)`), recomputing composite `SHA-256` revisions across transitive layouts, partials, and `<x-*>` components on edit.
- **Browser Artifact Delivery (`/_view/artifacts`)**: Serves `BrowserViewArtifact` JSON with `ETag`, `304 Not Modified`, `409 Conflict` on revision skew (`RAWGO_VIEW_REVISION_MISMATCH`), and `403 Forbidden` on path traversal (`RAWGO_VIEW_PATH_TRAVERSAL`) or direct/transitive server-only directives (`RAWGO_VIEW_SERVER_ONLY_DIRECTIVE`).
- **In-Place Browser Hydration**: Use `app.RenderIsomorphicViewScripts(scriptID, viewName, state, allowedKeys...)` (or `{{ rawgoViewArtifactScript ... }}` in templates) paired with `hydrateIsomorphicView` from `@rawgo/view/universal` to hydrate SSR DOM in place while preserving DOM node identity, input focus, and dirty form values.

---

## 6. Verification & CLI Tooling

```sh
# Format, vet, and run race-enabled MVC & CLI test suites without workspace or network proxy:
cd mvc
GOWORK=off GOPROXY=off go vet ./...
GOWORK=off GOPROXY=off go test -race -v ./...

# Run repository-wide zero-dependency and security audit:
GOWORK=off GOPROXY=off go run ./cmd/rawgo audit --root ..

# Run reference MVC application test suite:
cd ../examples/opsboard
GOWORK=off GOPROXY=off go test -race -v ./...
```
