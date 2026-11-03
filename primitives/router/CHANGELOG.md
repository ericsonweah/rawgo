# Changelog — `rawgo-routes` (`primitives/router`)

## [v0.2.0-rc1] — 2026-11-02

### Added

- **Lock-Free Compiled HTTP Engine (`Router`)**:
  - `atomic.Pointer[httpCompiled]` dispatch table with `O(1)` static map + zero-`strings.Split` segment radix tree and backtracking (**static > constrained param > unconstrained param > catch-all wildcard**).
  - Full Go 1.22+ `r.PathValue` / `r.SetPathValue` compatibility, brace `{id}` & `{filepath...}` patterns, zero-cast `type Middleware = func(http.Handler) http.Handler`, and bidirectional `http.ServeMux` helpers (`MountStrip`, `RegisterOnMux`).
  - Laravel-inspired MVC routing: `Head`, `Options`, `Match`, `Any`, `AliasMiddleware`, `MiddlewareGroup`, `WithMiddleware`, `NamePrefix`, `Domain("{tenant}.example.com")`, `Version("v1")`, `Resource` & `APIResource`, `Controller`, `Redirect`, `PermanentRedirect`, `Fallback`, `SlashPolicy` (`SlashNormalize`, `SlashStrict`, `SlashRedirect`), `Where` / `WhereNumber` / `WhereAlpha` / `WhereAlphaNumeric` / `WhereUUID` / `WhereIn` / `WhereFunc`, `Defaults`, `Meta`, `URLQuery`, `MustURL`, `Validate`, `Conflicts`, `Compile`, `MustCompile`, and typed extractors (`ParamInt`, `ParamInt64`, `ParamUint64`, `ParamBool`, `ParamUUID`).
- **WebSocket Endpoint & Message Router (`WSRouter` in `ws.go`)**:
  - Pluggable `WSUpgrader` & `WSConn` interfaces plus zero-dependency RFC 6455 `DefaultWSUpgrader` (strict same-origin default, masking enforcement, fragmentation reassembly, `MaxMessageBytes` `1009` cap, Ping/Pong, Close handshake, subprotocol negotiation).
  - Pre-upgrade `AuthHook`, `MaxConcurrentConns`, `WSConnMiddleware`, `WSMessageMiddleware`, hierarchical topic/event pattern dispatch (`On("room.:roomID.send", ...)`), binary opcode dispatch (`OnBinaryOpcode`), `WSGroup`, `Subprotocol`, `Stats()`, and graceful `Shutdown(ctx)`.
- **TCP Framed Byte-Stream Router (`TCPRouter` in `tcp.go`)**:
  - Explicit `TCPFramer` (`LineFramer`, `LengthPrefixedFramer`, `JSONLinesFramer`) with pre-allocation `MaxFrameBytes` bounds + `TCPClassifier` (`CommandLineTCPClassifier`, `OpcodeTCPClassifier`, `JSONFieldTCPClassifier`, `TCPClassifierFunc`).
  - `TCPSession` state bag, `UseConn`, `Use`, `Group`, `Route`, `OpcodeRoute`, `Fallback`, `IdleTimeout`, `WriteTimeout`, `MaxConcurrentConns`, `Stats()`, and `Shutdown(ctx)`.
- **UDP Stateless Datagram Dispatcher (`UDPRouter` in `udp.go`)**:
  - `sync.Pool` packet buffer recycling with `+1` sentinel oversize/truncation detection, `PrefixUDPClassifier`, `OpcodeUDPClassifier` (with optional magic header), `JSONFieldUDPClassifier`, `SourceFilter`, `ValidationHook`, anti-amplification `MaxResponseAmplification`, `MaxInFlight` + `DropOnOverload`, optional bounded LRU+TTL `UDPPeerTable`, `Stats()`, and `Shutdown(ctx)`.

### Changed / Performance

- Preserved 100% backward compatibility with all `v0.1.0` `router.*` APIs while accelerating dynamic HTTP routing **3.51x** (`1,789 ns/op` -> `509.1 ns/op`, or `287.9 ns/op` with `0 allocs` in `DisableContextParams` mode) and static HTTP routing to `93.3 ns/op` (`0 allocs`).

## [v0.1.0] — Initial Baseline

- Basic HTTP router (`Get`, `Post`, `Put`, `Patch`, `Delete`, `Group`, `Mount`, `URL`, `Routes`, `JSON`, `ProblemDetails`, `TimeoutMiddleware`).
