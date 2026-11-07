# Changelog — `rawgo-unified`

All notable changes to `rawgo-unified` (`module rawgo.local/primitives/unified`) are documented in this file.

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
