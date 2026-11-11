# Changelog — `rawgo-bridge`

## [v0.1.0] — 2026-11-11

### Added
- Initial standalone zero-dependency release of `rawgo.local/primitives/bridge`:
  - `DestinationPolicy` (SSRF, link-local metadata, private network, Unix path traversal, and upstream TLS peer identity enforcement).
  - `SanitizeForwardedHeaders` & `RedactHeaders` (inbound spoofing defense + secret redaction).
  - `TCPRelay` (bidirectional TCP/TLS/Unix stream relay with `CloseWrite` half-close, backpressure, `StallTimeout`, and uncertain-outcome tracking).
  - `UDPRelay` (datagram-boundary-preserving UDP relay with bounded TTL+LRU session table and amplification limits).
  - `HTTPRelay` (full-duplex HTTP/1.1 & SSE streaming + RFC 6455 WebSocket upgrade relay preserving buffered post-handshake bytes).
  - `rawgo.bridge/v1` (`"RBG1"`) wire framing, `Client`, `ClientPool`, and `Server` with capability negotiation, multiplexed unary & streaming calls, wire `CANCEL`, `GOAWAY`, and strict zero-silent-replay uncertain-outcome reporting.
