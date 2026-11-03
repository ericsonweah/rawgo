# Architectural Decision Record — `rawgo-routes` (`primitives/router`)

## Status

Accepted and Verified (Local Release Candidate `v0.2.0`).

## Context

RawGo required a production-grade polymorphic routing primitive (`rawgo-routes`) supporting:

1. Idiomatic native Go HTTP (`http.Handler`, `http.ServeMux`, `r.PathValue`, `context.Context`).
2. Laravel-inspired expressive MVC HTTP routing (groups, named aliases/middleware groups, regex/predicate constraints, resources, domains, versions, redirects, fallbacks, reverse URL generation).
3. Genuine multi-protocol routing across **HTTP**, **WebSocket**, **TCP**, and **UDP** without third-party dependencies or sibling primitive imports.

Inspection of the existing repository confirmed `primitives/router` (`module rawgo.local/primitives/router`) already powered `mvc`, `examples/standalone-showcase`, and `examples/opsboard`, but used an `O(N)` `strings.Split` HTTP loop (`1,789 ns/op`, `6 allocs/op`) and lacked WebSocket, TCP, and UDP routers.

## Key Architectural Decisions

### ADR-01: Evolve `primitives/router` in Place as `rawgo-routes`

- **Decision**: Upgrade `primitives/router` in place rather than introducing a competing `primitives/routes` module.
- **Rationale**: Preserves 100% backward compatibility with every existing RawGo and standalone consumer while honoring the mandate that one single standalone primitive powers both ordinary Go apps and MVC without duplicate routing engines.

### ADR-02: Lock-Free `atomic.Pointer` Compiled Dispatch Tables Across All Four Protocols

- **Decision**: Separate mutable registration state (`sync.RWMutex`) from an immutable compiled snapshot (`atomic.Pointer[httpCompiled]`, `wsCompiled`, `tcpCompiled`, `udpCompiled`) swapped atomically on `Compile()` or lazy first dispatch.
- **Rationale**: Eliminates read-lock cache-line bouncing across CPU cores (`22.11 ns/op` under 12-core `b.RunParallel`) and pre-chains middlewares once at compile time instead of allocating closure wrappers per request/frame.

### ADR-03: Dual-Tier Static Map + Segment Radix Tree with Backtracking

- **Decision**: Route static HTTP paths via an `O(1)` per-method map and dynamic paths via a zero-`strings.Split` byte-offset segment radix tree ordered strictly as **static > constrained param > unconstrained param > catch-all wildcard**, with backtracking when a constrained branch fails on a deeper segment.
- **Rationale**: Static routes achieve `93.3 ns/op` (`0 allocs`), while 1,000-route dynamic tables remain flat at `~305 ns/op` (`O(path depth)`).

### ADR-04: Zero-Cast `Middleware` Type Alias and Lazy `routeContext`

- **Decision**: Define `type Middleware = func(http.Handler) http.Handler`, populate native Go 1.22+ `r.SetPathValue`, and materialize `Params` maps lazily inside `routeContext` only when `ParamsFromContext(ctx)` is called (or skip context cloning completely when `Options.DisableContextParams` is `true`).
- **Rationale**: Preserves 100% `ParamsFromContext` compatibility (`509 ns/op`, `2 allocs/op`) while unlocking `0 B/op, 0 allocs/op` (`287.9 ns/op`) for `r.PathValue` / `router.Param` callers.

### ADR-05: Protocol-Honest Multi-Transport Abstractions

- **WebSocket (`WSRouter`)**: Decouples routing from wire I/O via `WSUpgrader` and `WSConn` interfaces while shipping a built-in zero-dependency RFC 6455 `DefaultWSUpgrader`.
- **TCP (`TCPRouter`)**: Rejects fake packet assumptions on byte streams; requires explicit `TCPFramer` (`LineFramer`, `LengthPrefixedFramer`, `JSONLinesFramer`) + `TCPClassifier` over standard `net.Listener` / `net.Conn`.
- **UDP (`UDPRouter`)**: Treats datagrams as connectionless and stateless by default (`sync.Pool` buffers, `+1` sentinel oversize detection, anti-amplification guard), offering an opt-in bounded LRU+TTL `UDPPeerTable` when peer state is intentionally needed.
