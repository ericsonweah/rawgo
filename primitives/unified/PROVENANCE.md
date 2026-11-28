# Provenance and Cross-Copy Maintenance Policy — `rawgo-unified`

## Architectural Rule

Per `AGENTS.md`:
> A standalone primitive must not import, call, require, or depend on another RawGo primitive, shared RawGo runtime, mandatory common contracts package, or MVC infrastructure. It must work without sibling checkouts, another primitive installed, or a workspace supplying hidden dependencies.
>
> RawGo-owned implementation may be incorporated from one primitive into another as native code owned and maintained by the receiving primitive. The resulting copy must be complete and independently usable, not a symlink, generated fetch, or runtime call back to the original. Track origins so relevant fixes can be evaluated across copies. This permission applies to RawGo-owned implementation, not third-party libraries.

`rawgo-unified` (`module github.com/ericsonweah/rawgo/primitives/unified`, `v0.3.0`) is a 100% self-contained Go module with zero third-party or sibling module dependencies (`go.mod` contains only `module` and `go` directives).

---

## Incorporated RawGo-Owned Subpackages

To provide full protocol parity across HTTP, WebSocket, Custom TCP, and UDP on a single coordinated host and port without importing sibling modules, `primitives/unified` incorporates and maintains four first-party RawGo transport engines as native subpackages:

| Subpackage in `primitives/unified` | Source Primitive & Baseline Version | Source Files Incorporated | Unified-Specific Enhancements |
| :--- | :--- | :--- | :--- |
| `github.com/ericsonweah/rawgo/primitives/unified/uhttp` | `github.com/ericsonweah/rawgo/primitives/http` (`v0.2.0`) | `client_and_testing.go`, `config_and_errors.go`, `context_and_io.go`, `doc.go`, `middleware_and_security.go`, `observability.go`, `router.go`, `server.go`, `sse_and_static.go`, `http_test.go`, `fuzz_bench_test.go` | Added `extractConnTLSState` and `ConnContext` TLS propagation in `uhttp/server.go` so connections wrapped in `unified.PrebufferedConn` after post-TLS byte classification preserve `r.TLS` (`*tls.ConnectionState`) on `*http.Request`. |
| `github.com/ericsonweah/rawgo/primitives/unified/utcp` | `github.com/ericsonweah/rawgo/primitives/tcp` (`v0.3.0`) | `client_and_testing.go`, `codecs_and_framing.go`, `config_and_errors.go`, `doc.go`, `router_and_middleware.go`, `security_and_observability.go`, `server.go`, `tcp_test.go`, `fuzz_bench_test.go` | Added `NextProtos []string` to `utcp.TLSConfig` for ALPN negotiation; added recursive `Unwrap() net.Conn` inspection in `extractTLSStateFromConn`, `configureTCPSocket`, `CloseWrite`, and `CloseRead` so `unified.PrebufferedConn` handoff preserves TCP socket tuning, half-close semantics, and TLS/mTLS peer identity (`ExtractTLSIdentity`) without duplicate TLS handshakes; synchronized `s.wg.Add(1)` with `s.shuttingDown.Store(true)` under `s.mu.Lock()` in `utcp/server.go` and back-ported the identical shutdown race fix to `primitives/tcp/server.go`. |
| `github.com/ericsonweah/rawgo/primitives/unified/uws` | `github.com/ericsonweah/rawgo/primitives/ws` (`v0.2.0`) | `client_and_testing.go`, `config_and_errors.go`, `doc.go`, `protocol_and_conn.go`, `rooms_presence_and_server.go`, `router_and_middleware.go`, `ws_test.go`, `fuzz_bench_test.go` | Added `RequireSubprotocol bool` and unmatched subprotocol offer rejection (`400 Bad Request` via `ErrSubprotocolMismatch`) to `uws.Upgrader`; added `(*Server).SetUpgrader` to synchronize server and upgrader configurations. |
| `github.com/ericsonweah/rawgo/primitives/unified/uudp` | `github.com/ericsonweah/rawgo/primitives/udp` (`v0.1.0`) | `client_and_testing.go`, `config_and_errors.go`, `doc.go`, `Envelope_and_codec.go`, `router_and_middleware.go`, `security_and_observability.go`, `server.go`, `udp_test.go`, `fuzz_bench_test.go` | Added `(*Server).SetPreDispatchHook` and `(*Server).SetRawHandler` for custom non-envelope UDP selector routing (`UDPService`); enhanced `AuthMiddleware(protector)` to bind `c.routeProtector` on `uudp.Context` so route-scoped `PacketProtector` instances authenticate and encrypt outgoing replies even when `ServerConfig.Protector` is nil (also back-ported to `primitives/udp/router_and_middleware.go`). |

---

## Native Root Package (`package unified`)

The root package `github.com/ericsonweah/rawgo/primitives/unified` is original RawGo-owned code implementing:
- **`server.go`**: Coordinated TCP + UDP endpoint binding on the exact same IP and port (including ephemeral `:0` port discovery and atomic rollback), `ServeListeners`, single-listener TCP acceptance, lock-free `atomic.Pointer[compiledMatcherSnapshot]` TLS ALPN + bounded byte-prefix classification, unwrapped PROXY client per-IP rate/connection enforcement, HTTP/2 `trackedHTTPConn` active-connection accounting, `chanListener` handoff, hijacked WebSocket tracking, and phased graceful `Shutdown(ctx)`.
- **`handoff_proxy_quic.go` & `scm_rights_unix.go` / `scm_rights_other.go`**: Hitless listener file-descriptor export/inheritance (`ExportListenerFiles`, `StartInheritedFiles`, `ServeInheritedFiles`, Unix `SCM_RIGHTS` `SendListenersUnix`/`RecvListenersUnix`), fail-closed PROXY Protocol v1/v2 parsing (`ProxyProtocolConfig`), and shared-UDP-port QUIC packet matching (`QUICPacketMatcher`, `RegisterQUICService`).
- **`classifier_and_conn.go`**: `PrebufferedConn` with 100% byte preservation and memory release after drain, `HTTP1Matcher`, `HTTP2PrefaceMatcher`, `TCPEnvelopeV1Matcher`, `ExactPrefixMatcher`, `inspectTLSClientHello`, `validateProtocolMatchers` startup conflict detection, and `classifyTCPStream`.
- **`config_and_errors.go`**: `ServerConfig`, `TLSMode` (`TLSModeDisabled`, `TLSModeRequired`, `TLSModeMixedOptional`), `TLSConfig`, `ProtocolSupportMatrix()`, and structured `*UnifiedError` / sentinel errors.
- **`services_and_aliases.go`**: `TCPService`, `UDPService`, and ergonomic top-level type/function aliases across all four protocols.
- **`observability.go`**: `UnifiedMetrics`, 9-bucket classification latency histogram, `UnifiedMetricsSnapshot`, `DiagnosticEvent`, `RedactSensitiveMap`, and built-in HTTP observability handlers (`HealthHandler`, `ReadinessHandler`, `MetricsHandler`, `ProtocolsHandler`).

---

## Cross-Copy Fix Evaluation Process

### November 2026 audit synchronization

`uhttp/files_uploads_streaming.go` received the same MIME allowlist, staged upload
replacement and `os.Root` static confinement repairs as the originating
`primitives/http/files_uploads_streaming.go`. The corresponding
`upload_security_test.go` regression cases were incorporated from RawGo HTTP and
are maintained within this module. Unified-specific streaming deadline and slot
release behavior was preserved. No sibling import or runtime dependency was added.
See the HTTP README's file-security contract and `docs/AUDIT.md` for verification
results and platform/durability limits.

In addition, `uudp/server.go` and `primitives/udp/server.go` were synchronized so
`ServePacketConn` and `Shutdown` wake active socket read loops via `SetReadDeadline`
and drain in-flight datagram worker goroutines (`connWG.Wait()` / `s.wg.Wait()`)
before closing owned `net.PacketConn` descriptors, preventing dropped replies during
live `SCM_RIGHTS` rolling upgrades. `uudp/udp_test.go` and `primitives/udp/udp_test.go`
were also synchronized to poll pending request registration and `SpoofedResponsesRejected`
metrics deterministically under `-race`. Furthermore, `uudp/{server.go,client.go}` and
`primitives/udp/{server.go,client.go}` were synchronized to pool 64 KiB socket read
buffers on Windows and classify Winsock2 `WSAEMSGSIZE` (`10040`) and `WSAECONNRESET`
(`10054`) as non-fatal datagram truncation / peer-reset events rather than terminating
the UDP server or client read loops.

Whenever a bug fix, security patch, or protocol enhancement is made to `primitives/http`, `primitives/tcp`, `primitives/ws`, `primitives/udp`, or `primitives/unified/{uhttp,utcp,uws,uudp}`:

1. **Impact Assessment**: Determine whether the change affects protocol framing, security boundaries, connection lifecycle, or shared ergonomics.
2. **Bidirectional Evaluation**:
   - Fixes originating in standalone primitives (`primitives/{http,tcp,ws,udp}`) must be evaluated and applied to `primitives/unified/{uhttp,utcp,uws,uudp}`.
   - Fixes originating in `primitives/unified/{uhttp,utcp,uws,uudp}` (such as the route-scoped `PacketProtector` reply signing fix in `uudp/router_and_middleware.go`) must be evaluated and back-ported to the standalone primitive (`primitives/udp/router_and_middleware.go`).
3. **Isolated Verification**: Both the standalone primitive and `primitives/unified` must pass `GOWORK=off GOPROXY=off go test -race ./...` in isolation after synchronization.
