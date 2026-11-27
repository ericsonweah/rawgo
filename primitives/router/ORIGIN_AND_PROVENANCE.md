# Origin, Provenance, and Dependency Compliance — `rawgo-routes`

## 1. Module Identity & Zero-Dependency Attestation

- **Local Module Path**: `github.com/ericsonweah/rawgo/primitives/router` (`go 1.27`)
- **Candidate Version**: `v0.2.0`
- **Package**: `router` (`primitives/router`)
  - `router.go` — HTTP routing, `net/http` & `http.ServeMux` integration, route groups, parameter constraints, host/version routing, named routes, safe reverse URL generation, conflict detection, and lock-free compiled static + segment-radix dispatch.
  - `http_normalize.go` — RFC 9110 method validation, single-decode percent-encoding validation, dot-segment & repeated-slash guards, IPv6/FQDN host normalization, explicit `TrustedHostPolicy`, mount prefix boundary rewriting, and open-redirect sanitization.
  - `http_response.go` — capability-exact pooled `http.ResponseWriter` wrappers (`http.Flusher`, `http.Hijacker`, `io.ReaderFrom`, `Unwrap() http.ResponseWriter` for `http.ResponseController`), commitment-aware panic recovery, expressive `ErrorHandlerFunc` adapters, and low-cardinality `Observer` hooks.
  - `dispatch.go` — pure, synchronous, zero-I/O `Dispatcher[M]` for application-defined message keys, operation names, hierarchical topics, and tokenized commands across WebSocket, framed TCP, and decoded UDP workflows.

All source, test, fuzz, benchmark, and showcase code in `rawgo-routes` uses **100% Go standard library packages only** (`CGO_ENABLED=0`, zero `require` directives in `go.mod`, zero `golang.org/x/...` imports, zero sibling RawGo primitive imports, and zero vendored or copied third-party code).

## 2. Authoritative Standards Consulted

All matching, URL normalization, HTTP method/status semantics, and proxy header parsing were implemented natively from public specifications and Go standard-library contracts:

1. **IETF RFC 9110 (HTTP Semantics)**:
   - Section 5.6.2 (`token` / `tchar` HTTP method grammar)
   - Section 9.3.2 (`HEAD` semantics and `GET` fallback)
   - Section 9.3.7 (`OPTIONS` request target `*` and resource `Allow` discovery without implicit CORS grants)
   - Section 15.4 (`301`, `302`, `307`, `308` redirect method and query preservation)
   - Section 15.5.6 (`405 Method Not Allowed` and mandatory `Allow` header generation)
2. **IETF RFC 3986 (URI Generic Syntax)**:
   - Section 2.1 & 2.4 (percent-encoding and single-decode rules preventing double-unescaping)
   - Section 3.2.2 (host case normalization, IPv6 literal brackets, and trailing FQDN dot handling)
   - Section 5.2.4 (dot-segment `.` and `..` identification)
3. **IETF RFC 7239 (`Forwarded` HTTP Extension)**:
   - `Forwarded: host=...` and `X-Forwarded-Host` parsing strictly gated behind explicit `TrustedHostPolicy` peer verification.
4. **IETF RFC 9457 (Problem Details for HTTP APIs)**:
   - Optional `ProblemDetails` and `WriteProblem` convenience helper.

## 3. First-Party Provenance & Boundary Relationship Across RawGo

1. **Relationship to `primitives/http/router.go`**:
   - On 2026-11-04, `primitives/http` (`github.com/ericsonweah/rawgo/primitives/http`, `package rawhttp`) incorporated an earlier first-party snapshot of `primitives/router`'s HTTP radix matcher as self-contained code owned by `primitives/http` per `AGENTS.md` ("RawGo-owned implementation may be incorporated from one primitive into another as native code owned and maintained by the receiving primitive").
   - `primitives/router` (`rawgo-routes`) remains completely independent and imports zero packages from `primitives/http` or any other RawGo module.
   - Fixes delivered in `primitives/router` `v0.2.0` (host-specificity ordering, non-wildcard `.`/`..` rejection, interior `//` consistency, IPv6/FQDN host normalization, malformed `%` escape `400` responses, custom-method `Mount`/`MountStrip` raw-path handling, capability-exact `ResponseWriter` tracking, and `TrustedHostPolicy`) are documented here and in `CHANGELOG.md` so maintainers of `primitives/http/router.go` can evaluate and backport them independently.
2. **Removal of Embedded Transport Servers (`v0.1.0` -> `v0.2.0`)**:
   - In `v0.1.0`, `primitives/router` contained `ws.go`, `tcp.go`, and `udp.go`, which embedded RFC 6455 handshake/frame I/O, `LineFramer`/`LengthPrefixedFramer` stream framers, `net.Listener`/`net.PacketConn` accept loops, and connection/peer-state managers.
   - Because RawGo's dedicated transport primitives (`primitives/ws`, `primitives/tcp`, `primitives/udp`) own wire I/O, framing, handshakes, and connection lifecycles, `v0.2.0` removes those embedded servers/framers from `primitives/router` and replaces them with the pure, transport-agnostic `Dispatcher[M]` (`dispatch.go`). Cross-primitive transport composition lives in `mvc` (`mvc/routes_mvc.go`) and consumer applications (`examples/routes-showcase`).

## 4. License Metadata Status

The included `LICENSE` file (MIT) is a local pre-publication candidate matching sibling RawGo modules. Per `AGENTS.md`, final public module path ownership, copyright holder confirmation, and license grant require explicit user authorization prior to external publication.
