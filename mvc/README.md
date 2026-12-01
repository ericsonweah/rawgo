# `rawgo-mvc` (`github.com/ericsonweah/rawgo/mvc`)

`rawgo-mvc` (`github.com/ericsonweah/rawgo/mvc`) is RawGo's opinionated, batteries-included full-stack MVC application composition framework and CLI (`mvc/cmd/rawgo`).

Current production evidence and open findings: [`docs/AUDIT.md`](../docs/AUDIT.md).

### Security and lifecycle migration (November 2026 audit)

In root MVC and `mvc/core`, a requested tenant must match a trusted `store.WithTenant` context
or the authenticated principal's `Attributes["tenant_id"]`. `X-Tenant-ID` and
`X-RawGo-Tenant` cannot establish tenant authority. Anonymous tenant selection and
cross-tenant overrides return 403, including overrides of a tenant named `default`.
Applications supporting tenant switching must authorize membership in outer
middleware before binding `store.WithTenant`; role names alone do not authorize
switching.

Generic MVC API mutations require the normal CSRF cookie plus `_csrf` or `X-CSRF-Token`,
or a bearer/DPoP token that the authentication middleware cryptographically verified on a
stateless request without an active session cookie. `X-Requested-With`, path/content-type
lists (`/api/*`, `/_rawgo/*`, `application/json`, `application/octet-stream`, etc.), and
unverified `Authorization` headers no longer bypass CSRF in root `mvc` or `AdminPanel`.
Session-authenticated requests always require CSRF even when they include a bearer header.
Built-in non-public MVC routes registered during `mvc.New` require an authenticated
principal (`401 UNAUTHENTICATED`), and session revocation/expiry is enforced across HTTP
and `/ws/v2` (`Close(1008, "session revoked")`) as well as `/ws/live` and Unified
WebSocket/TCP/UDP room and tenant subscriptions (`AuthorizeLiveHubRoom` and
`AuthorizeUnifiedTransportTenant`). Browser `EventFabric` handshakes use per-session
derived HMAC keys (`DeriveSessionEventFabricKey`, `keyId: "session:<prefix>"`) rather
than exporting `app.EventFabricSecret`.

Inspector HTTP (`/_rawgo/inspector*`, `/api/inspector/*`), WAF (`/_rawgo/waf/*`,
`/api/waf/*`), Live (`inspector:*` rooms), reusable `inspector.*` operations, and
Unified WebSocket/TCP/UDP administrative routes all enforce one consistent
authenticated admin (`admin` role or `inspector.admin` permission) boundary.

Core `Start`, `Shutdown`, and extension attachment are serialized. A lifecycle
call waiting on another respects its context. Failed startup closes the app,
rolls back all attached extensions (including the failing one), and joins startup
and cleanup errors. Rollback gets a fresh five-second context. An extension must
release resources after partial initialization, honor contexts, and never call
the app's lifecycle methods from its lifecycle callbacks. Attach extensions before
startup. Failed attachment also closes the app because partial route registration
cannot be undone. Resource providers start before queue workers and the scheduler;
shutdown drains consumers before closing those providers. A failed or stopped app must be replaced with a new instance; shutdown
does not enable restart. Repeated shutdown returns the original cleanup result.

Browser JSON writes must send the CSRF token rendered in the page with the signed
cookie. The cookie is HttpOnly; expose the token through an escaped SSR field or
meta element, then set `X-CSRF-Token` on same-origin unsafe requests. For example,
OpsBoard's layout renders `<meta name="live-csrf" content="{{ $csrfToken }}">`.
`mvc/testkit.AddCSRF(t, app.CSRF, request)` performs the real token exchange for
Go integration fixtures; it does not bypass the middleware.

Both root MVC (`mvc.Options.SessionStore`) and Core MVC (`core.Options.SessionStore`)
accept an application-owned shared `session.Store`, and `(*data.Pack).NewSQLiteSessionStore`
bridges pure-Go SQLite into `session.SQLStore`. Nodes receiving the same signed session
cookie must configure matching `APP_SECRET` / `APP_PREVIOUS_SECRET` key material and
access shared session state; copying a cookie alone does not replicate sessions, and the
caller owns the supplied store's lifecycle. Multi-instance failover, barrier-synchronized
cross-node optimistic CAS (`ConcurrencyLastWriteWins` delta rebasing and
`ConcurrencyStrictVersion` conflict detection), one-time flash consumption, multi-device
indexing, and cross-node `SecurityEpoch` HTTP + `/ws/v2` WebSocket revocation are verified
over networked TCP RESP (`mvc.RedisSessionBackend` implementing `session.AtomicKVBackend`
with Lua-free `WATCH`/`MULTI`/`EXEC` transactions against `redis.MiniServer`) and over
relational SQL (`session.SQLStore` + pure-Go SQLite WAL). Cross-host POSIX filesystem lock
semantics for `FileStore` and multi-host WAN partition chaos remain separate operational
environment concerns.

Background work and scheduled tasks follow the same single-node-default, explicit
multi-worker boundary: both root MVC (`mvc.Options{QueueBroker, SchedulerLeaseCoordinator,
EnableRedisQueueBroker, EnableRedisSchedulerLeases}`) and Core MVC
(`core.Options{QueueBroker, SchedulerLeaseCoordinator}`, plus `(*data.Pack).NewSQLiteQueueBroker`
and `(*data.Pack).NewSQLiteSchedulerLeaseCoordinator`) allow web producer nodes
(`QUEUE_WORKERS=0`) and separate background worker / `OnOneServer` cron nodes to coordinate
through `queue.SQLBroker` / `queue.KVBroker` (`mvc.NewRedisQueueBroker`) and
`scheduler.SQLLeaseCoordinator` / `scheduler.KVLeaseCoordinator`
(`mvc.NewRedisSchedulerLeaseCoordinator`) with monotonic fencing tokens and leased worker
failover (`TestDistributedQueueAndSchedulerMultiNodeFailover`, `rawgo queue-inspect --self-test`).

Inspector Live events require an explicit `inspector:*` room subscription and an
authenticated admin principal (`admin` role or `inspector.admin` permission), matching
the HTTP, operation, and Unified WS/TCP/UDP Inspector boundaries above. Anonymous and
non-admin connections are rejected across all Inspector and WAF diagnostic entry points.

`rawgo verify-deps` now checks the actual manifests with `-mod=readonly`. Fix stale
module declarations instead of relying on synthesized local replacements. Root
and core primitive catalogs now match MVC module requirements; tests catch future
metadata drift. These corrections do not publish or change release tags. Nine
showcases now declare Go 1.27, matching their already-required primitive versions.

It is **not** another standalone primitive and does not re-implement foundational capabilities. Instead, it connects RawGo's independently distributed first-party primitives through their public APIs into a cohesive developer experience covering configuration, dependency injection, modular boundaries, selective runtime lifecycle, HTTP trust boundaries, server-rendered + reactive browser workflows, background work, and operational tooling.

---

## 1. Capability Ownership Map (selected integration domains)

The current inventory contains 616 primitive modules, composed across domain-organized files in `mvc/` and 8 opt-in domain packs in `mvc/packs/*`. See the audit matrix for
per-module isolation results and outstanding tests. `rawgo-mvc` composes them strictly one-way (`mvc -> primitives/*`):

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
