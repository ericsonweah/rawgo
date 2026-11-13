# Architecture & Ownership Boundaries — `rawgo-routes` (`primitives/router` `v0.2.0`)

## 1. Purpose & What `rawgo-routes` Adds Beyond `net/http.ServeMux`

Go's `net/http.ServeMux` (enhanced in Go 1.22+) provides basic method + brace-wildcard path routing. `rawgo-routes` (`module github.com/ericsonweah/rawgo/primitives/router`, `package router`) preserves 100% native `http.Handler` / `http.ServeMux` / `r.PathValue` interoperability while adding application-grade routing and pure message dispatch that `ServeMux` deliberately omits:

1. **Scoped Route Groups & Compile-Time Middleware Pre-Chaining**: Hierarchical prefixes, subdomain groups (`Domain("{tenant}.api.example.com")`), API version groups (`Version("v1")`), route-name prefixes (`NamePrefix`), named middleware aliases (`AliasMiddleware`), and middleware bundles (`MiddlewareGroup`) pre-chained once at compile time so route-specific authorization evaluates the exact route selected to execute.
2. **Typed & Validated Parameter Constraints with Radix Backtracking**: Regex, numeric, alpha, UUID, allowlist (`WhereIn`), and custom predicate (`WhereFunc`) constraints ordered deterministically (`literal > constrained param > unconstrained param > catch-all`) with full backtracking when a higher-priority constrained branch fails on a deeper segment.
3. **Named Routes & Safe Reverse URL Generation**: `URL`, `URLQuery`, and `URLHost` validate parameter constraints, substitute defaults, percent-escape dynamic segments (preserving `/` boundaries only in terminal catch-alls), format IPv6 host literals safely, and preserve multi-value query parameters.
4. **Hardened Path, Host, Redirect, & Proxy Trust Semantics**: Single-pass raw target inspection (`400` on NUL/control bytes or malformed `%ZZ`, `414` on oversize paths, `404` on `.`/`..` across all routes), explicit `TrustedHostPolicy` gating `Forwarded` / `X-Forwarded-Host`, IPv6 & trailing-FQDN-dot host normalization, open-redirect sanitization, automatic `HEAD`->`GET` fallback, RFC-accurate `405 Allow` headers, and automatic `OPTIONS` (`204` + `Allow` with zero implicit CORS grants).
5. **Capability-Exact `ResponseWriter` & Expressive Error Adapters**: 8 concrete pooled `ResponseWriter` wrappers (`rwTracker0`..`rwTracker7`) track response commitment and status codes while advertising **only** the exact `http.Flusher`, `http.Hijacker`, and `io.ReaderFrom` interfaces implemented by the underlying writer (plus `Unwrap() http.ResponseWriter` for `http.ResponseController`). `ErrorHandlerFunc` (`GetErr`, `PostErr`, `AdaptError`) centralizes pre-commit error rendering without mandatory response envelopes or post-commit duplicate writes.
6. **Pure, Transport-Agnostic Message Dispatch (`Dispatcher[M]`)**: Synchronous, zero-I/O pattern matching (`KeyModeHierarchical` for `.`/`/` event topics and `KeyModeCommand` for space/slash tokenized commands) usable across WebSocket messages, framed TCP messages, decoded UDP datagrams, and in-process buses without turning `rawgo-routes` into a network server.

---

## 2. Ecosystem Audit & Transport Ownership Boundaries

During the `v0.2.0` architecture audit, all routing implementations across RawGo were evaluated:

| Component | Owner Module | Architectural Role & Boundary Decision |
| :--- | :--- | :--- |
| **`router.Router`** | `primitives/router` | **Canonical standalone & MVC `net/http` router.** Zero sibling imports; first-class `http.Handler` / `http.ServeMux` / `r.PathValue` engine. |
| **`router.Dispatcher[M]`** | `primitives/router` | **Canonical standalone & MVC application-key dispatcher.** Pure synchronous matching over decoded messages; zero sockets, framers, codecs, or connection state. |
| **`rawhttp.Router`** | `primitives/http` | **Retained in transport owner.** Coupled directly to `rawhttp.Server` and pooled `*rawhttp.Context` handlers (`ORIGIN_AND_PROVENANCE.md` tracks shared HTTP radix ancestry). |
| **`rawws.Router` & `Hub`** | `primitives/ws` | **Retained in transport owner.** Coupled to RFC 6455 wire frames, binary/JSON `Envelope` correlation IDs, RPC request/reply state, and pub/sub room membership. |
| **`rawtcp.Router`** | `primitives/tcp` | **Retained in transport owner.** Coupled to `EnvelopeFramer` v1 wire headers, stream reassembly (`MsgStreamChunk`), `MsgCancel` propagation, and `MsgAck` wire receipts. |
| **`rawudp.Router`** | `primitives/udp` | **Retained in transport owner.** Coupled to stateless HMAC source-address verification cookies (`MsgChallenge`/`MsgCookie`), anti-amplification byte budgets, and `PacketConn` sessions. |
| **Legacy `WSRouter`, `TCPRouter`, `UDPRouter`** | Removed from `primitives/router` in `v0.2.0` | **Removed.** `v0.2.0-rc1` embedded RFC 6455 frame I/O (`ws.go`), `LineFramer`/`LengthPrefixedFramer` (`tcp.go`), and `PacketConn`/peer-LRU servers (`udp.go`), duplicating `primitives/{ws,tcp,udp}` and violating the boundary rule that `rawgo-routes` must not be a network server, framing engine, serializer, or connection manager. Cross-primitive wiring now lives cleanly in `mvc/routes_mvc.go` and consumer code (`examples/routes-showcase`). |

---

## 3. Matching Strategy & Deterministic Precedence

Rather than using backtracking regular expressions over full URLs or custom bytecode compilers, `rawgo-routes` uses a **dual-tier static hash map + segment-granularity radix tree** compiled into an immutable snapshot:

1. **Tier 1 — Static Map (`O(1)` when no dynamic shadow can compete)**: Exact literal paths with no overlapping constrained/domain/version dynamic candidates resolve via a per-method Go `map[string][]*compiledRoute` with zero segment scanning and zero heap allocations.
2. **Tier 2 — Segment Radix Tree (`O(path segments)`)**: Dynamic patterns split on raw `/` boundaries (or `.`/`/`/`' '` in `Dispatcher[M]`) without `strings.Split` slice allocations. At each segment node, edges are evaluated in strict specificity order with depth-first backtracking:
   - **Literal segment** (`/users/me`)
   - **Constrained parameter** (`/users/{id:[0-9]+}` or `.WhereUUID("id")`)
   - **Unconstrained parameter** (`/users/:id` or `/users/{id}`)
   - **Terminal catch-all wildcard** (`/files/*filepath` or `/files/{filepath...}`)
3. **Host, Version, & Mount Precedence**:
   - **Explicit route > Mounted handler (`Mount` / `MountStrip`) > `Fallback` > `NotFoundHandler`**.
   - Within candidate routes matching the same path specificity: **exact host (`billing.example.com`) > parameterized host (`{tenant}.example.com`, ranked by literal label count) > host-agnostic**, followed by **version-constrained (`Version("v1")`) > version-agnostic**.
4. **Explicit Conflict Detection**: Registration + `Validate()` / `Compile()` reject structurally ambiguous routes (`GET /users/:id` vs `GET /users/{userID}` under identical host/version constraints -> `ErrRouteConflict`), duplicate route names (`ErrDuplicateRouteName`), mid-path catch-alls (`ErrInvalidPattern`), invalid RFC 9110 method tokens (`ErrInvalidMethod`), and unknown middleware aliases (`ErrUnknownMiddleware`).

---

## 4. Mount Boundaries, `r.PathValue`, and Parameter Ownership

- **`Mount(prefix, handler)`**: Matches `prefix` and `prefix/...`, forwarding the full unstripped request path while recording `MountPrefixFromContext(r.Context()) == prefix` and preserving `r.URL.RawQuery` and all valid HTTP methods (including custom WebDAV/extension verbs such as `PROPFIND`).
- **`MountStrip(prefix, handler)` / `StripPrefixHandler(prefix, handler)`**: Strips `prefix` from **both** `r.URL.Path` and `r.URL.RawPath` without double-decoding `%2F` or mutating `r.URL.RawQuery`, normalizes an empty remainder to `"/"`, and stores the cumulative prefix in `MountPrefixFromContext(r.Context())`.
- **`RegisterOnMux(mux, prefix)`**: Adapts `Router` into an outer `*http.ServeMux` at `"/"` or a sub-prefix.
- **Parameter Ownership & `r.PathValue` Interoperability**:
  - Every extracted parameter (and configured default) is written via Go's native `r.SetPathValue(name, value)` **and** stored in an immutable per-request `routeContext` value (unless `Options.DisableContextParams` is `true`, in which case only `r.SetPathValue` is populated for `0 B/op, 0 allocs/op` dynamic dispatch).
  - Extracted strings slice directly into the request's immutable path string or a freshly unescaped string owned by that request—pooled matcher scratch buffers are **never** retained after matching returns, so handlers may safely retain parameter strings across goroutines.

---

## 5. Middleware, Panic Recovery, Concurrency, & Observability

- **Middleware Execution Order**:
  `Global (rt.Use) -> Group (g.Use) -> Named Aliases/Groups (WithMiddleware) -> Route (mw...) -> Handler`.
  Route and group middlewares execute **after** route resolution so route-specific authorization always evaluates the route that will actually execute (never firing on `404` or `405` mismatches). Global middlewares wrap the matched handler chain (and, when `WrapFallbackWithGlobalMiddleware` is enabled, fallback/404 paths as well).
- **Commitment-Aware Panic Policy**:
  - By default (`PanicHandler == nil` and `PanicRecovery == nil`), panics propagate naturally to `net/http.Server` (or the caller) after pooled `ResponseWriter` wrappers are returned via `defer`.
  - When `PanicRecovery` (or `PanicHandler`) is configured, `ResponseCommitted(w)` reports whether headers/body bytes or a `101` hijack have already occurred so recovery handlers write `500` responses **only** on uncommitted connections and never corrupt active SSE streams or upgraded WebSocket/TCP sockets.
- **Concurrency & Snapshot Semantics**:
  - Concurrent `ServeHTTP`, `MatchHTTP`, `URL`, and `Dispatcher.Dispatch` calls are **100% lock-free** on the hot path via `atomic.Pointer[httpCompiled]` / `atomic.Pointer[dispatchCompiled[M]]`.
  - Recommended lifecycle: register routes during startup, call `MustCompile()` (or `Validate()`), and serve. If routes are mutated at runtime, the internal `sync.RWMutex` serializes registration and atomically publishes a complete new compiled snapshot on the next compile/dispatch; in-flight requests safely finish against the immutable snapshot they loaded at entry.
- **Zero Per-Request Goroutines & Cooperative Cancellation**:
  - Dispatch is strictly synchronous with zero hidden worker pools, queues, or retries.
  - `TimeoutMiddleware(d)` derives `context.WithTimeout(r.Context(), d)` cooperatively; downstream handlers and I/O operations must honor `ctx.Done()`.
- **Low-Cardinality Observability**:
  - `Options.Observer` (`func(RouteEvent)`) and `DispatchOptions[M].Observer` (`func(DispatchEvent)`) emit route name, **pattern template** (`RoutePattern` / `MatchedPattern`), HTTP method, status code, `Outcome`, and `Duration`—never raw URLs, query strings, headers, tokens, or raw parameter values. Observers run synchronously on completion with panic containment and should be non-blocking (`O(1)` atomic/metric recording).
