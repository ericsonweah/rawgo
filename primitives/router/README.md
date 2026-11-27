# `rawgo-routes` (`primitives/router` `v0.2.0`)

**Zero-Third-Party-Dependency HTTP Routing and Transport-Appropriate Message Dispatch for Go.**

`rawgo-routes` (`module github.com/ericsonweah/rawgo/primitives/router`, `package router`) is RawGo's standalone routing and dispatch primitive. It makes conventional Go `net/http` (`http.Handler`, `http.HandlerFunc`, `http.ServeMux`, `r.PathValue`, `context.Context`) a first-class citizen while adding expressive groups, validated parameter constraints, host/version routing, named reverse URLs, capability-exact `ResponseWriter` tracking, and a pure zero-I/O `Dispatcher[M]` for application-defined message keys across WebSocket, framed TCP, and decoded UDP workflows.

- **100% Go Standard Library Only**: Zero third-party runtime, test, or build dependencies; zero `golang.org/x/...` imports; `CGO_ENABLED=0`.
- **100% Standalone**: Zero sibling RawGo imports, zero `import` side effects, zero global routes, and zero hidden goroutines.
- **Identical Standalone & MVC Semantics**: RawGo MVC (`mvc.App`) composes this exact `router` package through its public API without a separate MVC router fork.

---

## Table of Contents

1. [What `rawgo-routes` Adds Beyond `net/http.ServeMux`](#1-what-rawgo-routes-adds-beyond-nethttpservemux)
2. [Standalone Quick Start](#2-standalone-quick-start)
3. [Conventional `net/http` & `http.ServeMux` Interoperability](#3-conventional-nethttp--httpservemux-interoperability)
4. [Expressive Groups, Middleware Ordering, & Error Adapters](#4-expressive-groups-middleware-ordering--error-adapters)
5. [Matching Precedence, Constraints, Normalization, & HTTP Methods](#5-matching-precedence-constraints-normalization--http-methods)
6. [Host-Aware Routing & `TrustedHostPolicy`](#6-host-aware-routing--trustedhostpolicy)
7. [Named Routes & Safe Reverse URL Generation](#7-named-routes--safe-reverse-url-generation)
8. [Streaming, Connection Upgrades, & Cooperative Cancellation](#8-streaming-connection-upgrades--cooperative-cancellation)
9. [Transport-Appropriate Message Dispatch (`Dispatcher[M]`)](#9-transport-appropriate-message-dispatch-dispatcherm)
10. [Concurrency, Panic Policy, & Low-Cardinality Observability](#10-concurrency-panic-policy--low-cardinality-observability)
11. [MVC Composition & Behavioral Defaults](#11-mvc-composition--behavioral-defaults)
12. [Verification, Fuzzing, & Benchmark Commands](#12-verification-fuzzing--benchmark-commands)
13. [Related Documentation](#13-related-documentation)

---

## 1. What `rawgo-routes` Adds Beyond `net/http.ServeMux`

Use `net/http.ServeMux` directly when flat `METHOD /path/{id}` registration is all an application needs. Adopt `rawgo-routes` when you need:

- Hierarchical route groups, scoped middleware stacks, named aliases (`AliasMiddleware`), and middleware bundles (`MiddlewareGroup`) pre-chained at compile time.
- Regex, numeric, UUID, allowlist (`WhereIn`), and predicate (`WhereFunc`) parameter constraints with deterministic segment backtracking (`literal > constrained > unconstrained > catch-all`).
- Named routes (`Name`) and constraint-validated, percent-escaped reverse URL builders (`URL`, `URLQuery`, `URLHost`).
- Subdomain parameter routing (`Domain("{tenant}.api.example.com")`) with explicit proxy-header trust (`TrustedHostPolicy`) and API version routing (`Version("v1")`).
- Hardened single-decode path normalization (`400` on `%ZZ`/NUL/control bytes, `414` on oversize paths, `404` on `.`/`..` across all routes, open-redirect sanitization, `HEAD`->`GET` fallback, accurate `405 Allow`, and automatic `OPTIONS` `204` + `Allow` with zero implicit CORS grants).
- Expressive `ErrorHandlerFunc` adapters (`GetErr`, `PostErr`, `AdaptError`) and pooled capability-exact `ResponseWriter` tracking (`Flusher`, `Hijacker`, `ReaderFrom`, `Unwrap()`).
- Pure generic `Dispatcher[M]` for hierarchical event topics (`room.:room.send`) and tokenized wire commands (`KV GET :ns/:key`) without coupling routing to socket servers.

---

## 2. Standalone Quick Start

```go
package main

import (
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/router"
)

func main() {
	rt := router.New()

	rt.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		_ = router.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	rt.Get("/users/{id:[0-9]+}", func(w http.ResponseWriter, r *http.Request) {
		id, _ := router.ParamInt(r, "id") // also available via r.PathValue("id")
		_ = router.JSON(w, http.StatusOK, map[string]any{"user_id": id})
	}).Name("users.show")

	rt.MustCompile()
	_ = http.ListenAndServe("127.0.0.1:8080", rt)
}
```

---

## 3. Conventional `net/http` & `http.ServeMux` Interoperability

- **Zero-Cast Standard Contracts**: `Router` implements `http.Handler`. `router.Middleware` is a Go type alias (`type Middleware = func(http.Handler) http.Handler`), so any standard or third-party middleware composes with zero adapter boilerplate.
- **Parameter Access & `r.PathValue`**:
  - Every matched parameter (and route `Defaults`) populates Go 1.22+ `r.PathValue(name)` **and** `router.Param(r, name)` / `router.LookupParam(r, name)` / `router.ParamsFromContext(r.Context())`.
  - Typed helpers: `ParamInt`, `ParamInt64`, `ParamUint64`, `ParamBool`, `ParamUUID`.
  - Inspect matched route identity via `MatchedRouteFromContext(r.Context())` (`Name`, `Method`, `Pattern`, `Domain`, `Version`, `Meta`).
  - Set `Options{DisableContextParams: true}` when handlers read only `r.PathValue` to achieve **0 B/op, 0 allocs/op** parameterized `ServeHTTP`.
- **Mount Boundaries (`Mount`, `MountStrip`, `RegisterOnMux`)**:
  - `rt.Mount("/dav", webdavHandler)` forwards all valid HTTP methods (including custom RFC 9110 verbs like `PROPFIND`) with `r.URL.Path` and `r.URL.RawQuery` intact, setting `router.MountPrefixFromContext(r.Context()) == "/dav"`.
  - `rt.MountStrip("/legacy", legacyMux)` strips `"/legacy"` cleanly from **both** `r.URL.Path` and `r.URL.RawPath` (via `router.StripPrefixHandler`) without double-decoding `%2F`, normalizing an empty remainder to `"/"`, and recording cumulative `MountPrefixFromContext`.
  - `rt.RegisterOnMux(stdMux, "/api")` mounts `Router` inside a standard `*http.ServeMux`.

---

## 4. Expressive Groups, Middleware Ordering, & Error Adapters

### Deterministic Middleware Order

Middlewares are pre-chained once at compile time in outer-to-inner order:

```text
Global (rt.Use) -> Group (g.Use) -> Named Aliases/Bundles (WithMiddleware) -> Route (mw...) -> Handler
```

Group, alias, and route middlewares execute **only after** final route selection, guaranteeing that route-specific authorization (`RequireScope("billing:write")`) always evaluates the exact route and `MatchedRouteFromContext` metadata that will execute—never firing on `404` or `405` requests. Any middleware may short-circuit by writing a response without calling `next.ServeHTTP(w, r)`.

### Expressive Error-Returning Handlers (`ErrorHandlerFunc`)

Keep business handlers clean without mandatory response envelopes or duplicate writes:

```go
rt := router.New(router.Options{
	ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
		if router.ResponseCommitted(w) {
			return // headers/stream already committed; never double-write
		}
		_ = router.WriteProblem(w, r, router.ProblemDetails{
			Status: http.StatusUnprocessableEntity,
			Title:  "Request Failed",
			Detail: err.Error(),
		})
	},
})

rt.PostErr("/invoices", func(w http.ResponseWriter, r *http.Request) error {
	// Return any error (implementing router.StatusCoder optional);
	// if bytes were already written before returning err, Router will NOT write a second response.
	return createInvoice(r.Context(), r.Body)
})
```

Resource & controller helpers (`Resource`, `APIResource`, `ResourceFuncs`, `APIResourceFuncs`, `Controller`) are also built in.

---

## 5. Matching Precedence, Constraints, Normalization, & HTTP Methods

### Precedence Order

1. **Explicit route > Mounted handler (`Mount` / `MountStrip`) > `Fallback` > `NotFoundHandler`**.
2. **Host specificity**: Exact domain (`api.example.com`) > Parameterized domain (`{tenant}.example.com`, by literal label count) > Host-agnostic.
3. **Version specificity**: `Version("v1")` (`X-API-Version` or `Accept` `version=` parameter) > Version-agnostic.
4. **Segment specificity (with radix backtracking)**:
   `Literal (/users/me) > Constrained ({id:[0-9]+} / .WhereUUID) > Unconstrained (:id / {id}) > Catch-All (*path / {path...})`.

Ambiguous registrations (e.g., `GET /orders/:id` and `GET /orders/{orderID}` on the same domain/version) fail explicitly with `ErrRouteConflict` on `Validate()` / `MustCompile()`.

### Normalization & HTTP Method Semantics

- **Malformed / Hostile Targets**: Path `> MaxPathBytes` -> `414`; NUL/control bytes or invalid `%ZZ` escapes -> `400`; `.` or `..` segments (raw or single-unescaped) -> `404` across all routes (never reaching `Fallback`); interior `//` is never silently collapsed (`301`/`308` redirect only under `SlashRedirect`).
- **Single-Decode Percent Encoding**: `%2F` never splits segments; `%252F` decodes once to `"%2F"`. Opt-in `RejectEncodedSlashes`, `RejectEncodedBackslashes`, and `RequireValidUTF8Path` enforce stricter upstream proxy policies.
- **HTTP Methods**: `HEAD` falls back automatically to matching `GET` routes; unmatched methods on an existing path return `405 Method Not Allowed` with a sorted RFC 9110 `Allow` header; `OPTIONS` (and `OPTIONS *`) returns `204 No Content` + `Allow` unless `DisableAutoOptions: true` or an explicit `Options(...)` route is registered, with **zero** implicit `Access-Control-Allow-*` headers.
- **Redirects**: `Redirect`, `PermanentRedirect`, and `SlashRedirect` preserve `r.URL.RawQuery`, respect `307`/`308` method preservation, and sanitize open-redirect targets (`//evil.com`, `/\evil.com`, `javascript:`, CR/LF).

---

## 6. Host-Aware Routing & `TrustedHostPolicy`

```go
rt := router.New(router.Options{
	TrustedHostPolicy: &router.TrustedHostPolicy{
		TrustForwardedHeaders: true,
		TrustedProxyCIDRs:     []string{"10.0.0.0/8", "127.0.0.1/32"},
	},
})

tenantAPI := rt.Domain("{tenant}.api.example.com")
tenantAPI.Get("/projects", listTenantProjects).Name("tenant.projects")
```

Host matching normalizes ASCII case, strips `:port`, preserves bracketed IPv6 literals (`[::1]:8080` -> `[::1]`), and strips trailing FQDN dots (`api.example.com.`). `Forwarded` and `X-Forwarded-Host` are **ignored completely** unless `TrustedHostPolicy` authorizes the immediate peer `r.RemoteAddr`.

---

## 7. Named Routes & Safe Reverse URL Generation

```go
path, err := rt.URL("users.show", "id", "42")
// -> "/users/42" (verifies [0-9]+ constraint; returns ErrConstraintMismatch on "abc")

withQuery, err := rt.URLQuery("users.show", map[string]string{"id": "42"}, url.Values{"tab": {"security"}})
// -> "/users/42?tab=security"

fullURL, err := rt.URLHost("https", "tenant.projects", map[string]string{"tenant": "acme"}, nil)
// -> "https://acme.api.example.com/projects"
```

---

## 8. Streaming, Connection Upgrades, & Cooperative Cancellation

- **Capability-Exact `ResponseWriter`**: `Router` selects from 8 pooled wrapper types (`rwTracker0`..`rwTracker7`) matching the exact runtime combination of `http.Flusher`, `http.Hijacker`, and `io.ReaderFrom` supported by the underlying writer, plus `Unwrap() http.ResponseWriter` for `http.ResponseController`. SSE streaming and `101 Switching Protocols` WebSocket upgrades work natively, and unsupported interfaces are **never** falsely advertised.
- **Cooperative Cancellation**: `router.TimeoutMiddleware(5 * time.Second)` derives a deadline context via `context.WithTimeout` without spawning background wrapper goroutines that race on `ResponseWriter`. Cancellation is cooperative—handlers and downstream database/HTTP calls must observe `r.Context().Done()`.

---

## 9. Transport-Appropriate Message Dispatch (`Dispatcher[M]`)

`rawgo-routes` is intentionally **not** a socket server, wire framer, serializer, or connection manager. Instead, `Dispatcher[M]` provides pure, synchronous, zero-I/O routing over decoded application messages:

| Transport | Transport / Caller Owns | `router.Dispatcher[M]` Owns |
| :--- | :--- | :--- |
| **WebSocket** | HTTP upgrade (`101`), Origin check, RFC 6455 frame assembly, payload size caps, session auth | Routing complete decoded message keys (`room.:room.send`, `presence.>`) |
| **TCP** | `net.Listener`, TLS, explicit stream framing (length-prefixed or delimiter), connection lifecycle | Routing complete framed commands (`KV GET :ns/:key`, `ADMIN *cmd`) |
| **UDP** | `net.PacketConn`, datagram size bounds, source verification / anti-amplification policy | Routing decoded datagram operations (`METRIC :svc/:name *val`), distinguishing `ErrMalformedMessage` vs `ErrUnknownRoute` |

```go
type ChatMsg struct {
	Type string
	Text string
}

disp := router.NewDispatcher[ChatMsg](router.DispatchOptions[ChatMsg]{
	KeyMode: router.KeyModeHierarchical, // '.' and '/' separators; ':param', '{id:[0-9]+}', '*' catch-all
})

disp.Group("room.:room").Handle("send", func(ctx context.Context, msg ChatMsg) error {
	room := router.DispatchParam(ctx, "room")
	// handle message synchronously...
	_ = room
	return nil
}).Name("chat.send")

disp.MustCompile()

// Decode wire bytes at the transport boundary, then dispatch:
err := router.DecodeAndDispatch(ctx, disp, rawPayload, func(raw []byte) (string, ChatMsg, error) {
	// Return any parse failure -> wrapped as router.ErrMalformedMessage
	var m ChatMsg
	if err := json.Unmarshal(raw, &m); err != nil {
		return "", ChatMsg{}, err
	}
	return m.Type, m, nil
})
```

See [`examples/routes-showcase`](../../examples/routes-showcase) for complete compilable stdlib-only examples across HTTP, WebSocket upgrade + message dispatch, split/coalesced length-prefixed TCP framing + dispatch, and UDP datagram decoding + dispatch.

---

## 10. Concurrency, Panic Policy, & Low-Cardinality Observability

- **Concurrency**: Registration is protected by an internal mutex; dispatch loads an immutable compiled snapshot via `atomic.Pointer` with zero lock contention. Calling `MustCompile()` before serving is recommended; if routes are added later, a fresh snapshot is published atomically while in-flight requests finish on their prior snapshot.
- **Panic Recovery**: Off by default so `net/http.Server` or caller policies govern. Configure `Options.PanicRecovery` (or `DispatchOptions[M].PanicHandler` / `RecoverPanics`) for structured recovery; HTTP recovery checks `ResponseCommitted(w)` so committed streams and hijacked sockets are never corrupted by duplicate `500` headers.
- **Low-Cardinality Telemetry**: `Options.Observer` (`RouteEvent`) and `DispatchOptions[M].Observer` (`DispatchEvent`) report `RouteName`, `RoutePattern` / `MatchedPattern` (template only), `Method`, `Status`, `Outcome`, and `Duration`—never raw URLs, query strings, tokens, or parameter values. `Routes()` returns an in-memory slice and never exposes an automatic debug endpoint.

---

## 11. Overridable Framework Starter Routes (`.Default()`) & MVC Composition

Framework starter routes (such as default onboarding `/auth/login` or `/auth/register` handlers) can mark registrations with `.Default()`:

```go
rt.Post("/auth/login", defaultLoginHandler).Name("auth.login").Default()

// Later, an application registers its own route for the same method/pattern or name:
// cleanly supersedes the .Default() starter route without ErrRouteConflict!
rt.Post("/auth/login", customAppLoginHandler).Name("auth.login")
```

Two non-default explicit routes on the same method/domain/pattern still fail fast with `ErrRouteConflict`.

In `mvc` (`mvc/mvc.go`, `mvc/routes_mvc.go`, and `mvc/routing_fluent_mvc.go`), `mvc.App` embeds this exact package:

- `app.Router` (`*router.Router`) configures `Options.Observer` to feed `rawgo-monitor` and `app.Metrics` counters keyed by low-cardinality route pattern, pre-registers middleware aliases `"auth"`, `"admin"`, `"throttle"` and groups `"web"` and `"api"`, and wires `app.URL` into Blade `{{ route(...) }}` templates.
- `app.Routes()` provides fluent Laravel-inspired MVC routing (`Group`, `Prefix`, `Middleware`, `Can`, `Resource`, `BindModel`, `Live`, `SDSPA`, `URL`, `SignedURL`, `VerifySignedRequest`, `InspectRoutes`) and CLI introspection via `rawgo route:list [--json]`.
- `app.MessageDispatcher` (`KeyModeHierarchical`) and `app.CommandDispatcher` (`KeyModeCommand`) bridge cleanly to `primitives/ws`, `primitives/tcp`, and `primitives/udp` via `app.MountWSDispatcher`, `app.BindTCPDispatcher`, and `app.BindUDPDispatcher`.

---

## 12. Verification, Fuzzing, & Benchmark Commands

```bash
cd primitives/router

# Isolated vet + race-enabled unit, adversarial, streaming, hijack, & transport-boundary suite
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off go test -race -v ./...

# Bounded native fuzzing (pattern parser, HTTP normalizer/dispatcher, reverse URLs, message dispatcher)
GOWORK=off GOPROXY=off go test -run=^$ -fuzz=FuzzHTTPPatternParse -fuzztime=5s .
GOWORK=off GOPROXY=off go test -run=^$ -fuzz=FuzzHTTPNormalizeAndServe -fuzztime=5s .
GOWORK=off GOPROXY=off go test -run=^$ -fuzz=FuzzReverseURL -fuzztime=5s .
GOWORK=off GOPROXY=off go test -run=^$ -fuzz=FuzzMessageDispatcher -fuzztime=5s .

# Pure matching, ServeHTTP vs stdlib ServeMux, 10..1000 route scaling, & Dispatcher benchmarks
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -run=^$ -bench=. -benchmem -benchtime=250ms .
```

---

## 13. Related Documentation

- [`ARCHITECTURE.md`](ARCHITECTURE.md) — Ecosystem router audit, transport boundaries, data structures, mount/context rules, and concurrency model.
- [`SECURITY.md`](SECURITY.md) — Single-decode path invariants, `TrustedHostPolicy`, open-redirect defense, complexity bounds, and telemetry privacy.
- [`PERFORMANCE.md`](PERFORMANCE.md) — Methodology, hardware details, and reproducible benchmarks vs `net/http.ServeMux`.
- [`ORIGIN_AND_PROVENANCE.md`](ORIGIN_AND_PROVENANCE.md) — Standards consulted and first-party provenance relationship with `primitives/http/router.go`.
- [`CHANGELOG.md`](CHANGELOG.md) — `v0.2.0` release notes and migration guide from `v0.1.0` / `v0.2.0-rc1`.
- [`PUBLICATION_CHECKLIST.md`](PUBLICATION_CHECKLIST.md) — Executed verification evidence, platform matrix, and remaining external publication blockers.
