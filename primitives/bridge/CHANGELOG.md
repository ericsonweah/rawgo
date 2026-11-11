# Changelog — `rawgo-bridge`

## [v0.2.0] — 2026-11-11

### Added
- **Bidirectional `"RBG1"` Host Callbacks (`WireMinorVersion = 1`, `CapBidirectional = "bidirectional"`)**:
  - `ClientConfig.HostHandler` and `ClientConfig.MaxHostCallsInFlight` allow connected PHP, Python, or Go `"RBG1"` workers to invoke Go host services (`FrameCall` worker -> host, `FrameResponse`/`FrameError` host -> worker, plus reverse `FrameCancel` propagation) concurrently over their existing persistent connection.
  - `CallContext.CallPeer(ctx, req)` enables Go `Server` handlers to invoke callbacks on connected `"RBG1"` clients.
  - `BridgeMetrics.HostCallbacksHandled` & `BridgeMetrics.FastCGIRequests` atomic telemetry counters.
- **Native Zero-Dependency FastCGI v1 (`php-fpm` / RawPress / RawPHP) Bridge**:
  - `FastCGIConfig`, `DefaultFastCGIConfig`, and `FastCGIRelay` (`net/http.Handler`) with `FCGI_KEEP_CONN` connection pooling, `DestinationPolicy` enforcement, `CVE-2016-5385` (`httpoxy`) `Proxy` header stripping, `..` / `DocumentRoot` escape rejection, W3C `HTTP_TRACEPARENT` propagation, streaming `FCGI_STDOUT`, bounded `FCGI_STDERR` capture, and strict `StageDispatchedUncertain` non-replay discipline (`X-RawGo-Bridge-Uncertain: true`).
  - `EncodeFastCGINameValues`, `DecodeFastCGINameValues`, and pure-Go `FastCGIServer` (`FastCGIResponderFunc`) for standalone verification and reference responders.

## [v0.1.0] — 2026-11-11

### Added
- Initial standalone zero-dependency release of `rawgo.local/primitives/bridge`:
  - `DestinationPolicy` (SSRF, link-local metadata, private network, Unix path traversal, and upstream TLS peer identity enforcement).
  - `SanitizeForwardedHeaders` & `RedactHeaders` (inbound spoofing defense + secret redaction).
  - `TCPRelay` (bidirectional TCP/TLS/Unix stream relay with `CloseWrite` half-close, backpressure, `StallTimeout`, and uncertain-outcome tracking).
  - `UDPRelay` (datagram-boundary-preserving UDP relay with bounded TTL+LRU session table and amplification limits).
  - `HTTPRelay` (full-duplex HTTP/1.1 & SSE streaming + RFC 6455 WebSocket upgrade relay preserving buffered post-handshake bytes).
  - `rawgo.bridge/v1` (`"RBG1"`) wire framing, `Client`, `ClientPool`, and `Server` with capability negotiation, multiplexed unary & streaming calls, wire `CANCEL`, `GOAWAY`, and strict zero-silent-replay uncertain-outcome reporting.
