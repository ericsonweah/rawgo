# Changelog — `rawgo-unified`

All notable changes to `rawgo-unified` (`module github.com/ericsonweah/rawgo/primitives/unified`) are documented in this file.

## `v0.13.0` (2026-12-02)

### Added
- Standalone static `CGO_ENABLED=0` CLI (`cmd/rawgo-unified`, `RunCLI`) with a shared-port HTTP + framed-TCP `self-test [--json]`.

### Changed
- `PrebufferedConn`, `trackedHTTPConn` and the `uhttp` limit-listener conn implement `io.ReaderFrom`/`io.WriterTo`, preserving `sendfile`/`splice` fast paths.
- `utcp.Server` pools `*bufio.Reader` per connection.
- `HedgedExecutor` caches its P95 hedge delay in an `atomic.Int64` and pools hedge timers.
- Renamed `unified_v02_test.go` -> `dynamic_services_mtls_test.go`, `unified_v03_test.go` -> `scm_rights_proxy_alpn_test.go`, `upgrade13_load_bench_test.go` -> `shared_port_load_bench_test.go`.

## [v0.12.0] — 2026-11-16

### Added
- **Nichols–Jacobson `CoDel` + Adaptive FIFO/LIFO Burst Admission (`CoDelLifoAdmissionController`)**:
  - Bounded concurrency bulkhead (`MaxConcurrency`) + bounded O(1) burst deque (`MaxQueueDepth`) with zero background goroutines and injectable `Now` clock, serving fair `FIFO` when sojourn `< TargetDelay` (`5ms`) and switching to `LIFO` + inverse-sqrt `Interval / sqrt(count)` head shedding (`ErrCoDelQueueShed`, HTTP `503 Service Unavailable` + `Retry-After`) under persistent standing-queue congestion.
- **Multi-Dimensional Cost-Weighted Token Admission (`CostWeightedTokenLimiter`)**:
  - Combines per-tenant cost-unit token buckets (`TokensPerSecond`, `BurstTokens`) with bounded LRU tenant tracking, global `MaxInFlightCost` concurrency budgets, `InteractiveReserveCost` interactive headroom protection, and HTTP `Middleware(costClassifier)` honoring `X-RawGo-Cost` when configured.

## [v0.11.0] — 2026-11-15

### Added
- **Tail-Tolerant Outbound Hedging (`HedgedExecutor[T]` & `HedgedRoundTripper`)**:
  - Zero-idle-goroutine generic `HedgedExecutor[T]` and HTTP `HedgedRoundTripper` hedging idempotent requests (`GET`, `HEAD`, `OPTIONS`, `PUT`, `DELETE`, `TRACE`, and `POST`/`PATCH` carrying `Idempotency-Key` / `X-Idempotency-Key` with replayable bodies) while never hedging unkeyed `POST` by default.
  - Lock-free `HedgeBudgetBucket` (default `10%` max hedge ratio) preventing brownout retry amplification storms, `RollingLatencyTracker` P95/P99 quantile estimator, `X-RawGo-Hedge-Attempt: 2` tagging, immediate loser `context.Context` cancellation, leak-free losing `*http.Response.Body` draining/closing, and `HedgedStats` (`PrimaryWins`, `HedgeWins`, `BudgetSuppressed`, `TailP99Ns`).
- **Concurrency-Aware `AdaptiveCircuitBreaker` & `CircuitBreakerRoundTripper`**:
  - `CLOSED -> OPEN -> HALF_OPEN` sliding-window failure-ratio state machine with `MinSamples`, bounded/single-flight `HalfOpenMaxProbes` trial gating, `ErrCircuitOpen` fast-fail before network I/O (`503 Service Unavailable` via `WrapHTTP`), neutral classification of cancelled hedged losers, and `NewResilientOutboundTransport` composing `HedgedRoundTripper`, `CircuitBreakerRoundTripper`, and `DeadlineBudgetController`.

## [v0.3.0] — 2026-11-11

### Added
- **Hitless Listener File-Descriptor Export, Inheritance & Unix `SCM_RIGHTS` Socket Passing**:
  - Added `(*Server).ExportListenerFiles()`, `(*Server).StartInheritedFiles(...)`, `(*Server).ServeInheritedFiles(...)`, `SendListenersUnix(...)`, and `RecvListenersUnix(...)` so successor processes or server generations inherit the exact same TCP+UDP port and accept traffic with zero dropped connections while the retiring generation drains in-flight streams.
- **Trusted PROXY Protocol v1 & v2 Ingress (`ProxyProtocolConfig`)**:
  - Added pre-TLS / pre-classification PROXY v1 (`TCP4`/`TCP6`/`UNKNOWN`) and binary PROXY v2 (`AF_INET`/`AF_INET6`/`UNSPEC`) unwrapping + `EncodeProxyV1Header` / `EncodeProxyV2Header` helpers.
  - Enforces fail-closed `TrustedCIDRs` validation and immediately rejects forged PROXY v1/v2 headers from untrusted peers (`ErrUntrustedProxyProtocol`, `ProxyRejectedConns`).
- **Automated ACME / Dynamic Certificate Callback (`TLSConfig.GetCertificate`)**:
  - Added `TLSConfig.GetCertificate` enabling zero-dependency integration with `github.com/ericsonweah/rawgo/primitives/acme` (`"acme-tls/1"` RFC 8737 `TLS-ALPN-01` validation + live certificate rotation) on the shared unified TLS port.
- **Shared-UDP-Port QUIC Datagram Demultiplexing (`RegisterQUICService` & `QUICPacketMatcher`)**:
  - Added `QUICPacketMatcher` and `(*Server).RegisterQUICService` (`QUICPacketsHandled`) demultiplexing RawGo-QUIC (`0x01..0x04` `>=42B`) and IETF RFC 9000 QUIC Long Header (`0xC0..0xFF` `>=20B`) datagrams alongside RawGo UDP Envelope v1 (`'RU\x01'`) and custom UDP services on the same UDP socket.

### Fixed
- **HTTP/2 (`alpn == "h2"`) Active Connection Accounting & Per-IP Limits**:
  - Tracked HTTP/2 TLS connections via `trackedHTTPConn` + `rawCloseCh` so `ActiveTCPConnections` and `MaxConnectionsPerIP` enforce and release accurately on `h2` connections without breaking `net/http` `TLSNextProto["h2"]` `*tls.Conn` type assertions (`TestHTTP2TLSActiveConnAccountingAndPerIPLimit`).
- **PROXY Protocol v1/v2 Unwrapped Client IP Admission**:
  - Moved `MaxConnectionsPerIP` admission after `unwrapProxyProtocol` so per-IP connection budgets track the real unwrapped client IP rather than bucketing all proxied clients behind a trusted load balancer (`TestProxyProtocolPerIPConnectionLimitUsesUnwrappedClientIP`).
- **Structured `ReadLineHelper` Line-Length Overflow Error & `utcp` Shutdown Race**:
  - Returned a structured `*UnifiedError` (`Code: ErrCodeInvalidConfig`, `Transport: "tcp"`) when `ReadLineHelper` exceeds `maxBytes`, and synchronized `s.wg.Add(1)` with `s.shuttingDown.Store(true)` under `s.mu.Lock()` in both `utcp/server.go` and standalone `primitives/tcp/server.go`.

## [v0.2.0] — 2026-11-11

### Added
- **Lock-Free Hot-Path Protocol Classification & Dynamic Live Service Registration**:
  - Replaced per-connection lock + slice compilation with `atomic.Pointer[compiledMatcherSnapshot]` for lock-free, zero-allocation ALPN, TCP byte-prefix, and custom UDP dispatch on the hot path.
  - Enabled live runtime `RegisterTCPService`, `UnregisterTCPService`, `RegisterUDPService`, and `UnregisterUDPService` with atomic conflict validation so invalid or overlapping updates are rejected without disturbing active routes, plus dynamic TLS ALPN refresh via `GetConfigForClient`.
- **Peer Identity Allowlists & Non-Downgrade Guarantees (`TLSConfig`)**:
  - Added `AllowedClientCNs`, `AllowedClientDNSNames`, `AllowedClientURIs`, and `VerifyPeerIdentity` enforced immediately after TLS handshake completion across HTTPS, WSS, RawGo TCP Envelope v1, and custom TLS TCP services (`ClientIdentityRejections`), never downgrading failed TLS or rejected peer identities to plaintext.
- **Per-Service Resource Budgets, Drain Notice & UDP Truncation/Amplification Guards**:
  - Added `MaxConcurrentConns`, `IdleTimeout`, and `DrainTimeout` on `TCPService`, plus `ServerDrainChanFromContext` / `ContextIsServerDraining` and separated `pendingConns` from classified `activeConns` so classified `ConnHandler` streams drain gracefully within `Shutdown`.
  - Fixed caller-owned listener (`ServeListeners(..., ownSockets=false)`) wake-up and deadline reset across restarts, and eliminated a `parentCtx` watcher `WaitGroup` self-deadlock during context-triggered shutdown.
  - Added `AllowTruncated`, `MaxPacketBytes`, `MaxInFlight`, `MaxAmplificationFactor`, and panic recovery (`CustomUDPPanicsRecovered`) on custom `UDPService` via `SetPreDispatchHookWithMeta` (`MSG_TRUNC` + sentinel byte inspection).
- **Opt-In Separately Authorized Diagnostics & Published Support Matrices**:
  - Added `DiagnosticsConfig`, `WithDiagnostics`, `AuthorizeDiagnostics`, and `MountAuthorizedDiagnostics` (off by default; requires constant-time bearer token, CIDR allowlist, mTLS client cert, or custom `Authorizer`, with `Cache-Control: no-store`).
  - Published `PlatformSupportMatrix()` and `DefaultUDPDeliverySemantics()`.

## [v0.1.0] — 2026-11-06

### Added
- **Coordinated Single-Port Multiprotocol Server (`unified.Server`)**:
  - Serves HTTP/1.1, HTTP/2 (`h2` over TLS ALPN, `h2c` prior knowledge over plaintext), WebSocket (RFC 6455 + Envelope v1), Custom TCP (RawGo TCP Envelope v1 + custom prefix/ALPN/fallback services), and UDP (RawGo UDP Envelope v1 + custom datagram services) concurrently on the exact same configured local IP address and numeric port.
  - Ephemeral port `:0` coordination across TCP (`net.Listener`) and UDP (`net.PacketConn`) with retry and atomic rollback if the matching UDP port cannot be bound.
  - Caller-supplied endpoint support via `ServeListeners(ctx, tcpLn, udpPC)` with port-mismatch rejection (`ErrPortMismatch`) and caller-retained socket ownership.
- **Deterministic TCP Protocol Selection & Byte Preservation**:
  - `PrebufferedConn` wrapper guaranteeing 100% byte preservation across multi-byte classification and fragmenting clients (`1..3` byte drips), releasing temporary memory after the initial peek buffer drains.
  - Built-in matchers for HTTP/1.x (`HTTP1Matcher`), HTTP/2 preface (`HTTP2PrefaceMatcher`), RawGo TCP Envelope v1 (`TCPEnvelopeV1Matcher`), and custom prefix matchers (`NewPrefixMatcher`).
  - Startup conflict validation (`validateProtocolMatchers`) preventing duplicate service names, empty prefixes, oversized prefixes, or collisions with HTTP/TCP Envelope signatures.
  - Bounded classification deadline (`ClassificationTimeout`), max peek bytes (`MaxClassificationBytes`), and pending handshake semaphore (`MaxPendingClassifications`).
- **Complete Protocol Engines (`uhttp`, `uws`, `utcp`, `uudp`)**:
  - Zero-dependency self-contained incorporation of RawGo's verified HTTP (`v0.2.0`), WebSocket (`v0.2.0`), TCP (`v0.3.0`), and UDP (`v0.1.0`) engines with unified TLS state propagation and route-level UDP `PacketProtector` reply signing.
- **Security Controls**:
  - `TLSModeDisabled`, `TLSModeRequired`, and `TLSModeMixedOptional` (requiring explicit `WithAllowMixedPlaintext(true)` opt-in).
  - TLS 1.2/1.3 ALPN negotiation (`h2`, `http/1.1`, `rawgo-tcp-v1`, custom `ALPNProtos`), hot certificate reload, optional mTLS client certificate verification, and `ExtractTLSIdentity`.
  - Strict separation of TCP TLS and UDP security (`CookieProtector` HMAC-SHA256 stateless challenges and `PacketProtector` AES-256-GCM AEAD + sliding replay window + `KeyRing`).
- **Observability & Graceful Shutdown**:
  - `UnifiedMetrics` & `UnifiedMetricsSnapshot` with 9-bucket classification latency histogram (`<=50us` to `>100ms`) and per-protocol telemetry snapshots.
  - Built-in HTTP observability handlers: `HealthHandler`, `ReadinessHandler`, `MetricsHandler`, and `ProtocolsHandler`.
  - Phased, deadline-bounded `Shutdown(ctx)` coordinating HTTP drain, WebSocket Close frames (`1001 Going Away`), TCP `SHUTDOWN` control frames, and UDP worker drain.
