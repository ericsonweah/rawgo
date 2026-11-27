# Changelog — `rawgo-routes` (`primitives/router`)

All notable changes to `github.com/ericsonweah/rawgo/primitives/router` are documented in this file.

## [v0.2.0] — 2026-11-06

### Breaking Architectural Boundary Changes (Migration Guide)

- **Removed Embedded Network Servers & Wire Framers (`ws.go`, `tcp.go`, `udp.go`)**:
  - Removed `WSRouter`, `DefaultWSUpgrader`, `TCPRouter`, `LineFramer`, `LengthPrefixedFramer`, `JSONLinesFramer`, `UDPRouter`, `UDPPeerTable`, and wire classifiers from `primitives/router`.
  - **Why**: Network listeners, RFC 6455 handshakes/frames, TCP stream framers, and UDP anti-amplification peer tables belong in dedicated transport primitives (`primitives/ws`, `primitives/tcp`, `primitives/udp`) or standard `net/http`/`net` server code. Keeping `rawgo-routes` strictly transport-agnostic honors RawGo's module boundary policy.
  - **Migration**:
    - For pure standalone message/operation/topic routing across WebSocket payloads, framed TCP messages, or decoded UDP datagrams without importing sibling primitives, use **`router.NewDispatcher[M]`** (`dispatch.go`).
    - For full RFC 6455 WebSocket servers, framed TCP servers, or cookie-verified UDP servers, use `primitives/ws`, `primitives/tcp`, or `primitives/udp` directly, or compose them with `router.Dispatcher` via `mvc` (`app.MountWSDispatcher`, `app.BindTCPDispatcher`, `app.BindUDPDispatcher` in `mvc/routes_mvc.go`).

### Added

- **Pure Transport-Appropriate Message Dispatcher (`Dispatcher[M]` in `dispatch.go`)**:
  - Generic, synchronous, zero-I/O `Dispatcher[M]` supporting `KeyModeHierarchical` (`.` / `/` topics such as `room.:room.message` and `audit.*`) and `KeyModeCommand` (`' '` / `'/'` commands such as `KV GET :ns/:key` and `METRIC :svc *rest`).
  - `Handle`, `Group`, `Use`, `Unknown`, `Dispatch`, `DecodeAndDispatch` (distinguishing `ErrMalformedMessage`, `ErrMalformedKey`, `ErrUnknownRoute`, and `ErrDispatchPanicked`), `Match`, `MatchRouteOnly`, `FormatKey` reverse key generation, `Validate`, `Compile` / `MustCompile`, `Routes`, `DispatchParam` / `LookupDispatchParam` / `ParamsFromContext` / `MatchedDispatchRouteFromContext`, cooperative `context.Context` cancellation checks, configurable `PanicHandler`, and PII-free `Observer` (`DispatchEvent`).
- **Hardened HTTP Normalization & Proxy Trust (`http_normalize.go`)**:
  - `TrustedHostPolicy` (`TrustForwardedHeaders`, `TrustedProxyCIDRs`, `TrustedPeerFunc`) gating `Forwarded` (RFC 7239) and `X-Forwarded-Host`.
  - Single-pass `inspectIncomingTarget` enforcing `MaxPathBytes` (`414`), NUL/control & malformed `%ZZ` rejection (`400`), universal `.`/`..` rejection (`404`), single-decode `%2F` vs `%252F` invariants, and opt-in `RejectEncodedSlashes`, `RejectEncodedBackslashes`, and `RequireValidUTF8Path`.
  - `StripPrefixHandler` and `MountPrefixFromContext` preserving both `r.URL.Path` and `r.URL.RawPath` across nested mount boundaries without double-decoding.
- **Capability-Exact `ResponseWriter` & Expressive Error Adapters (`http_response.go`, `router.go`)**:
  - 8 concrete pooled `ResponseWriter` wrappers (`rwTracker0`..`rwTracker7`) preserving the exact runtime subset of `http.Flusher`, `http.Hijacker`, and `io.ReaderFrom` plus `Unwrap() http.ResponseWriter` (`http.ResponseController` compatible) and `ResponseCommitted(w)`.
  - `ErrorHandlerFunc`, `StatusCoder`, `HTTPErrorHandler`, `AdaptError`, and `HandleErr` / `GetErr` / `PostErr` / `PutErr` / `PatchErr` / `DeleteErr` with commitment-aware error rendering.
  - `PanicRecoveryFunc` (`Options.PanicRecovery`) respecting committed streams and upgraded connections.
  - `LookupParam(r, name)` distinguishing empty values from missing parameters, `URLHost` for host-aware reverse URL generation, `MatchHTTP` / `MatchRouteOnly` pure matching helpers, automatic `OPTIONS` (`204` + `Allow` + `OPTIONS *` with zero implicit CORS headers), and low-cardinality `Options.Observer` (`RouteEvent`).

### Fixed

- **Host & Version Specificity Precedence**: Host-agnostic routes registered before `Domain(...)` routes no longer shadow exact or parameterized domain routes (`exact domain > parameterized domain > host-agnostic`, then `versioned > unversioned`).
- **IPv6 & FQDN Host Normalization**: Fixed `[::1]` vs `[::1]:8080` host parsing and trailing FQDN dot (`example.com.`) canonicalization in both request matching and `URLHost`.
- **Non-Wildcard Dot Segments & Interior Double Slashes**: `.` and `..` segments are now rejected (`404`) across all routes (never reaching `Fallback`), and interior `//` segments are no longer silently collapsed during matching.
- **`Mount` / `MountStrip` Custom HTTP Methods**: Mounted `http.Handler` instances now receive all valid RFC 9110 methods (e.g. `PROPFIND`, `MKCOL`, `REPORT`), not just the 7 built-in verbs.
- **False `ResponseWriter` Capability Advertisement**: Eliminated unconditional `http.Hijacker` / `http.Flusher` wrapper methods that previously caused type assertions to succeed when the underlying writer did not support them.

## [v0.1.0] — Initial Baseline

- Initial standalone HTTP router (`Get`, `Post`, `Put`, `Patch`, `Delete`, `Group`, `Mount`, `URL`, `Routes`, `JSON`, `ProblemDetails`, `TimeoutMiddleware`) and experimental multi-transport servers (`v0.2.0-rc1`).
