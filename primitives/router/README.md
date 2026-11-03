# `rawgo-routes` (`primitives/router`)

**Zero-Third-Party-Dependency Polymorphic Routing for HTTP, WebSocket, TCP, and UDP in Go.**

`rawgo-routes` (`module rawgo.local/primitives/router`) is RawGo's standalone, independently buildable routing primitive. It combines **100% idiomatic native Go networking** (`http.Handler`, `http.ServeMux`, `r.PathValue`, `context.Context`, `net.Listener`, `net.Conn`, `net.PacketConn`) with **Laravel-inspired expressive MVC routing**—and extends coherent, protocol-honest dispatch to **WebSocket**, **TCP**, and **UDP** without importing a single external or `golang.org/x` package.

---

## Table of Contents

1. [Overview and Routing Philosophy](#1-overview-and-routing-philosophy)
2. [Standalone Installation and Quickstart](#2-standalone-installation-and-quickstart)
3. [Traditional Go HTTP Routing Guide](#3-traditional-go-http-routing-guide)
4. [`http.ServeMux` Compatibility and Migration Guide](#4-httpservemux-compatibility-and-migration-guide)
5. [Laravel-Inspired MVC HTTP Routing Guide](#5-laravel-inspired-mvc-http-routing-guide)
6. [Middleware Authoring and Ordering](#6-middleware-authoring-and-ordering)
7. [Route Parameters, Constraints, and Typed Parsing](#7-route-parameters-constraints-and-typed-parsing)
8. [Named Routes and URL Generation](#8-named-routes-and-url-generation)
9. [Route Groups, Domains, and Versioning](#9-route-groups-domains-and-versioning)
10. [WebSocket Routing Guide](#10-websocket-routing-guide)
11. [TCP Stream and Command Routing Guide](#11-tcp-stream-and-command-routing-guide)
12. [UDP Datagram Routing Guide](#12-udp-datagram-routing-guide)
13. [Custom Protocol and Framing Extension Guide](#13-custom-protocol-and-framing-extension-guide)
14. [Error Handling and Panic Recovery](#14-error-handling-and-panic-recovery)
15. [Security Configuration and Operational Limits](#15-security-configuration-and-operational-limits)
16. [Performance Characteristics and Tuning](#16-performance-characteristics-and-tuning)
17. [Testing and Benchmarking Guide](#17-testing-and-benchmarking-guide)
18. [MVC Integration Guide](#18-mvc-integration-guide)
19. [Limitations and Design Trade-Offs](#19-limitations-and-design-trade-offs)

---

## 1. Overview and Routing Philosophy

`rawgo-routes` is governed by three architectural commitments:

- **Two Permanent First-Class HTTP Styles**: Standard Go `http.Handler` / `http.ServeMux` patterns and expressive Laravel-inspired MVC routing are permanent co-equals sharing a single compiled lock-free engine.
- **Honest Protocol Polymorphism**: HTTP requests, WebSocket frames/events, TCP byte streams, and UDP connectionless datagrams do not share identical transport physics. `rawgo-routes` provides ergonomic middleware, parameter extraction, lifecycle management, and telemetry across all four protocols while respecting each protocol's true semantics (`TCPFramer` for byte streams, stateless pooled dispatch for UDP, separated `WSUpgrader`/`WSConn` for WebSockets).
- **Zero Hidden Runtime**: Importing `router` starts zero goroutines, opens zero sockets, and creates zero global state. Every router instance owns its compiled dispatch table and shuts down deterministically via `Shutdown(ctx)`.

---

## 2. Standalone Installation and Quickstart

`primitives/router` has zero third-party or sibling RawGo dependencies and works in any standard Go 1.22+ application.

```go
package main

import (
	"net/http"
	"rawgo.local/primitives/router"
)

func main() {
	rt := router.New()

	rt.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		_ = router.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	rt.Get("/users/{id:[0-9]+}", func(w http.ResponseWriter, r *http.Request) {
		id, _ := router.ParamInt(r, "id")
		_ = router.JSON(w, http.StatusOK, map[string]any{"user_id": id})
	}).Name("users.show")

	rt.MustCompile()
	_ = http.ListenAndServe("127.0.0.1:8080", rt)
}
```

---

## 3. Traditional Go HTTP Routing Guide

Developers accustomed to standard `net/http` can use `Router` with zero MVC concepts:

- `rt.Handle(method, pattern, http.Handler, mw...)` and `rt.HandleFunc(method, pattern, http.HandlerFunc, mw...)`.
- `router.Middleware` is a **type alias** (`type Middleware = func(http.Handler) http.Handler`), so any standard Go or third-party `func(http.Handler) http.Handler` slice works directly with zero type conversion.
- Standard Go 1.22+ brace parameters (`/orders/{orderID}`) and catch-all wildcards (`/files/{filepath...}`) populate `r.PathValue("orderID")` and `r.PathValue("filepath")` natively.
- Set `Options{DisableContextParams: true}` when handlers read parameters via `r.PathValue` or `router.Param(r, name)` (without `ParamsFromContext`) to achieve **0 B/op, 0 allocs/op** dynamic dispatch.

---

## 4. `http.ServeMux` Compatibility and Migration Guide

`Router` composes bidirectionally with `net/http.ServeMux` for incremental adoption:

```go
// A. Mount an existing *http.ServeMux inside rawgo-routes (stripping prefix):
legacyMux := http.NewServeMux()
legacyMux.HandleFunc("/reports", reportsHandler)
rt.MountStrip("/legacy", legacyMux) // GET /legacy/reports -> legacyMux sees /reports

// B. Mount rawgo-routes inside an outer *http.ServeMux:
outerMux := http.NewServeMux()
outerMux.Handle("/v2/", http.StripPrefix("/v2", rt))
// Or keep full paths intact:
rt.RegisterOnMux(outerMux, "/api")
```

---

## 5. Laravel-Inspired MVC HTTP Routing Guide

`Router` supports expressive declarative registration modeled after Laravel's ergonomics:

- **HTTP Verbs & Multi-Verb Helpers**: `Get`, `Post`, `Put`, `Patch`, `Delete`, `Head`, `Options`, `Match([]string{"GET", "POST"}, ...)`, and `Any(...)` (plus automatic `HEAD` fallback to `GET` and RFC-accurate `405 Allow` headers).
- **Web & API Resource Controllers**:
  - `rt.Resource("photos", ctrl, opts...)` registers `index`, `create`, `store`, `show`, `edit`, `update` (`PUT` + `PATCH`), and `destroy` with singularized route parameter `:photo` and names `photos.index`..`photos.destroy`.
  - `rt.APIResource("photos", apiCtrl, opts...)` registers the 5 stateless API actions (`index`, `store`, `show`, `update`, `destroy`), with `ResourceOptions{Only, Except, ParamName, Names, Middleware, MiddlewareNames, Where}`.
  - `ResourceFuncs` and `APIResourceFuncs` adapt inline functions without requiring struct boilerplate.
- **Controller Action Blocks**: `rt.Controller(actionMap, func(c *router.ControllerGroup) { c.Post("/companies/:id/archive", "archive") })`.
- **Redirects & Fallbacks**: `rt.Redirect(from, to, 302)`, `rt.PermanentRedirect(from, to)`, and `rt.Fallback(fn, mw...)`.

---

## 6. Middleware Authoring and Ordering

Middlewares execute in deterministic outer-to-inner order and are **pre-chained once at compile time**:

```text
Global (rt.Use) -> Group (g.Use) -> Named Aliases/Groups (WithMiddleware / MiddlewareNames) -> Route (mw...) -> Handler
```

Named aliases and middleware bundles:

```go
rt.AliasMiddleware("auth", requireAuthMW)
rt.MiddlewareGroup("api", rateLimitMW, router.TimeoutMiddleware(5*time.Second))

api := rt.Group("/api").WithMiddleware("api", "auth")
```

---

## 7. Route Parameters, Constraints, and Typed Parsing

Supported parameter syntaxes: `:id`, `{id}`, `{id:[0-9]+}`, `*filepath`, and `{filepath...}`.

**Deterministic Precedence** (with full radix backtracking if a higher-priority branch fails on a deeper segment):

```text
Static Segment > Constrained Parameter > Unconstrained Parameter > Catch-All Wildcard
```

- **Fluent Constraints**: `.Where(param, regex)`, `.WhereNumber(params...)`, `.WhereAlpha(params...)`, `.WhereAlphaNumeric(params...)`, `.WhereUUID(params...)`, `.WhereIn(param, allowed...)`, `.WhereFunc(param, label, fn)`.
- **Typed Readers**: `Param(r, name)`, `ParamInt`, `ParamInt64`, `ParamUint64`, `ParamBool`, `ParamUUID` (returning `ErrParamMissing` or `ErrParamType`).

---

## 8. Named Routes and URL Generation

```go
rt.Get("/projects/:projectID/incidents/:incidentID", showIncident).
	WhereNumber("incidentID").
	Defaults("projectID", "core").
	Name("incidents.show")

path, err := rt.URL("incidents.show", "incidentID", "42")
// -> "/projects/core/incidents/42" (validates constraints & URL-escapes segments!)

full, err := rt.URLQuery("incidents.show", map[string]string{"incidentID": "42"}, url.Values{"tab": {"timeline"}})
// -> "/projects/core/incidents/42?tab=timeline"
```

---

## 9. Route Groups, Domains, and Versioning

Groups compose cleanly across prefixes, subdomains, versions, middleware groups, and route-name prefixes:

```go
v1 := rt.Domain("{tenant}.api.example.com").
	Version("v1").
	Group("/billing").
	WithMiddleware("api", "auth").
	NamePrefix("v1.billing.")

v1.Get("/invoices", listInvoices).Name("invoices.index")
// Route name: "v1.billing.invoices.index"
// Matches Host "acme.api.example.com" + Header "X-API-Version: v1" (or "Accept: application/json; version=v1")
// Extracts router.Param(r, "tenant") == "acme"
```

Call `rt.Validate()` or `rt.MustCompile()` at startup to detect `ErrRouteConflict`, `ErrDuplicateRouteName`, `ErrUnknownMiddleware`, or `ErrInvalidPattern`.

---

## 10. WebSocket Routing Guide

`WSRouter` separates message routing from wire transport via `WSUpgrader` and `WSConn`, shipping a zero-dependency RFC 6455 `DefaultWSUpgrader`:

```go
ws := router.NewWSRouter(router.WSOptions{
	Subprotocols:       []string{"chat.v1"},
	MaxConcurrentConns: 1024,
	MessageTimeout:     5 * time.Second,
	AuthHook:           authenticateUpgradeRequest,
})

ws.Group("room.:room").On("send", func(ctx *router.WSContext) error {
	// Accesses both HTTP handshake params and WS topic params!
	return ctx.ReplyJSON("room.ack", map[string]string{"room": ctx.Param("room")})
})
ws.OnBinaryOpcode(0x0102, handleBinaryTelemetry)

rt.Get("/ws/tenants/:tenantID", ws.ServeHTTP)
```

---

## 11. TCP Stream and Command Routing Guide

TCP is a continuous byte stream—never discrete packets. `TCPRouter` requires an explicit `TCPFramer` (`LineFramer`, `LengthPrefixedFramer`, `JSONLinesFramer`) and `TCPClassifier`:

```go
tr := router.NewTCPRouter(router.TCPOptions{
	Framer:             router.NewLineFramer('\n'),
	MaxFrameBytes:      64 << 10, // Checked BEFORE buffer growth
	MaxConcurrentConns: 512,
	IdleTimeout:        60 * time.Second,
})

tr.Route("PING", func(c *router.TCPContext) error { return c.Session.SendString("PONG") })
kv := tr.Group("KV", requireConnAuthMW)
kv.Route("GET :ns/:key", handleKVGet)
kv.Route("SET :ns/:key *value", handleKVSet)

// Run over any standard net.Listener (TCP, TLS, Unix socket):
go tr.Serve(ctx, listener)
```

---

## 12. UDP Datagram Routing Guide

UDP is connectionless and vulnerable to IP spoofing and amplification. `UDPRouter` recycles packet buffers via `sync.Pool`, keeps **zero per-peer state by default**, and provides opt-in bounded LRU `UDPPeerTable` and anti-amplification guards:

```go
ur := router.NewUDPRouter(router.UDPOptions{
	MaxPayloadBytes:          1472, // Ethernet MTU-safe ceiling
	MaxInFlight:              16,
	DropOnOverload:           true,
	MaxResponseAmplification: 3,    // Blocks >3x amplification replies
})

ur.Route("METRIC :service/:name *val", recordMetricDatagram)
go ur.ServePacketConn(ctx, packetConn)
```

---

## 13. Custom Protocol and Framing Extension Guide

Every transport boundary is defined by a small, idiomatic Go interface:

- **Custom WebSocket Transport**: Implement `WSUpgrader` and `WSConn`, or pass any mock `WSConn` directly to `ws.ServeConn(ctx, conn, req, principal)`.
- **Custom WebSocket Wire Format**: Implement `WSCodec` (`Decode(WSMessageType, []byte) (string, WSEnvelope, bool)`), e.g., for binary CBOR/MsgPack/custom envelopes.
- **Custom TCP Framing & Classification**: Implement `TCPFramer` (`ReadFrame` / `WriteFrame`) and `TCPClassifier` (or `TCPClassifierFunc`).
- **Custom UDP Classification**: Use `OpcodeUDPClassifier{Magic: []byte("RG"), Width: 2}` for `O(1)` binary headers or supply a `UDPClassifierFunc`.

---

## 14. Error Handling and Panic Recovery

- **HTTP**: Custom `NotFoundHandler`, `MethodNotAllowedHandler` (with sorted `Allow` header), `PanicHandler`, and RFC 9457 `WriteProblem(w, r, ProblemDetails{...})`.
- **WebSocket / TCP / UDP**: Per-message/frame/datagram `recover()` increments `Stats().PanicsRecovered` and invokes `PanicHandler` without crashing the listener or sibling connections.

---

## 15. Security Configuration and Operational Limits

See [`SECURITY.md`](SECURITY.md) for the full threat analysis. Built-in guardrails enabled by default or explicit `Options`:

- **HTTP**: `%00` null-byte rejection (`400`), `%2F` encoded-slash path-confusion isolation, wildcard `..` traversal rejection, open-redirect & CRLF target sanitization, and `MaxBodyBytes` (`http.MaxBytesReader`).
- **WebSocket**: Same-origin `Origin` check by default, pre-upgrade `AuthHook`, RFC 6455 client frame mask enforcement (`1002`), pre-allocation `MaxMessageBytes` (`1009`), and `MaxConcurrentConns`.
- **TCP**: Pre-allocation `MaxFrameBytes` check in both `LineFramer` and `LengthPrefixedFramer`, `IdleTimeout`, `WriteTimeout`, and `MaxConcurrentConns`.
- **UDP**: Oversize detection (`+1` sentinel byte in `sync.Pool`), `SourceFilter`, `ValidationHook`, `MaxResponseAmplification`, `DropOnOverload`, and bounded LRU+TTL `UDPPeerTable`.

---

## 16. Performance Characteristics and Tuning

See [`PERFORMANCE.md`](PERFORMANCE.md) for full benchmarks. Key measured highlights (`darwin/amd64`, Intel Core i9-8950HK, Go 1.27):

- **Static HTTP**: `93.3 ns/op` (`0 B/op`, `0 allocs/op`) — **3.56x faster** than stdlib `http.ServeMux` (`332.1 ns/op`).
- **Dynamic HTTP (`DisableContextParams: true`)**: `287.9 ns/op` (`0 B/op`, `0 allocs/op`) — **1.86x faster** than stdlib `http.ServeMux` (`536.3 ns/op`, `2 allocs/op`).
- **Dynamic HTTP (Default `ParamsFromContext` + `PathValue`)**: `509.1 ns/op` (`448 B/op`, `2 allocs/op`) — **3.51x faster** than pre-upgrade `primitives/router` (`1,789 ns/op`, `832 B/op`, `6 allocs/op`).
- **1,000-Route Table Scaling**: Flat `305.6 ns/op` (`0 B/op`, `0 allocs/op`).
- **12-Core Parallel Contention**: `22.1 ns/op` (`0 B/op`, `0 allocs/op` — ~45.2M ops/sec).

---

## 17. Testing and Benchmarking Guide

```bash
cd primitives/router

# Unit + concurrency race detector
GOWORK=off go test -race -v ./...

# Benchmarks + memory allocation verification
GOWORK=off go test -run=^$ -bench=. -benchmem ./...

# p50 / p95 / p99 latency & real loopback socket throughput
GOWORK=off RAWGO_BENCH_LATENCY=1 go test -v -run=TestProtocolLatencyPercentiles .

# Native Go fuzzing
GOWORK=off go test -run=^$ -fuzz=FuzzHTTPRouter -fuzztime=5s .
GOWORK=off go test -run=^$ -fuzz=FuzzTCPFramerAndRouter -fuzztime=5s .
GOWORK=off go test -run=^$ -fuzz=FuzzUDPRouter -fuzztime=5s .
```

---

## 18. MVC Integration Guide

RawGo MVC (`mvc.App`) composes `primitives/router` directly via its public API:

- `app.Router` (`*router.Router`) pre-registers named aliases `"auth"`, `"admin"`, `"throttle"` and middleware groups `"web"` and `"api"`, plus Blade `{{ route("name", "k", "v") }}` URL generation.
- `app.WSRouter`, `app.TCPRouter`, and `app.UDPRouter` are available on `mvc.App` with zero startup goroutines until mounted/served, and are drained automatically during `app.Shutdown(ctx)`.

---

## 19. Limitations and Design Trade-Offs

- **No Implicit TLS / ACME**: Callers supply standard `tls.NewListener` or `http.Server.ListenAndServeTLS` so certificate lifecycle remains explicit.
- **No WebSocket Compression (`permessage-deflate`)**: RFC 7692 compression is intentionally omitted to avoid CRIME/BREACH oracle risks and per-connection zlib state memory amplification; pluggable `WSUpgrader` allows custom transports when needed.
- **No Fake Reliable UDP**: `UDPRouter` does not re-invent QUIC or KCP; datagrams remain stateless by default with optional bounded LRU `UDPPeerTable`.
