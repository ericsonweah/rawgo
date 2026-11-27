# `rawgo-bridge` (`package bridge`)

**Standalone Zero-Dependency Cross-Language Network Bridge, FastCGI Pool & Wire Contract Primitive (`v0.2.0`)**

`github.com/ericsonweah/rawgo/primitives/bridge` is an independently versioned, 100% Go standard-library network bridge primitive with zero third-party or sibling RawGo dependencies. It cleanly separates:

1. **Outbound Destination Security & Header Policy**:
   - `DestinationPolicy` & `DialValidatedStream`: DNS-rebinding-safe SSRF/open-proxy protection blocking link-local metadata endpoints (`169.254.0.0/16`, `fe80::/10`), unspecified/broadcast/multicast IPs, private/CGNAT ranges by default, non-canonical or `..`-traversing Unix socket paths, and untrusted upstream TLS peer certificates (`AllowedPeerCNs`, `AllowedPeerDNSNames`).
   - `SanitizeForwardedHeaders` & `RedactHeaders`: Strips spoofed `X-Raw-Secret`, `X-Rawgo-Internal-*`, `X-Forwarded-*`, `Forwarded`, `X-Real-IP`, and hop-by-hop headers before injecting trusted bridge headers and redacting credentials in diagnostics.
2. **Protocol-Native Transparent & FastCGI Relays**:
   - `TCPRelay` (`HandleConn(ctx, net.Conn) error`): Full-duplex stream relay over TCP/TLS or Unix domain sockets with pooled `32 KiB` buffers, natural OS socket backpressure, `StallTimeout`, and `CloseWrite` half-close propagation.
   - `UDPRelay` (`HandlePacket(ctx, net.PacketConn, net.Addr, []byte) error`): Preserves 1-to-1 datagram boundaries with a bounded TTL+LRU session table (`MaxSessions`, `SessionIdleTTL`) and `MaxAmplificationFactor` cap.
   - `HTTPRelay` (`ServeHTTP(w, r)`): Full-duplex HTTP/1.1 & SSE streaming plus RFC 6455 `101 Switching Protocols` WebSocket upgrades preserving buffered post-handshake bytes in both directions.
   - `FastCGIRelay` & `FastCGIServer` (`FCGI_VERSION_1`): Pooled `FCGI_KEEP_CONN` HTTP-to-FastCGI (`php-fpm` / RawPress / RawPHP) bridge with `httpoxy` stripping, `DocumentRoot` traversal defense, W3C `HTTP_TRACEPARENT` forwarding, streaming `FCGI_STDOUT`, bounded `FCGI_STDERR`, and `StageDispatchedUncertain` non-replay guarantees.
3. **Versioned Bidirectional Cross-Runtime Wire Protocol (`rawgo.bridge/v1`, Magic `"RBG1"`, `v1.1`)**:
   - `Client`, `ClientPool`, and `Server` implementing `HELLO`/`HELLO_ACK` capability & version negotiation (`unary`, `streaming`, `cancel`, `goaway`, `bidirectional`), bounded `24`-byte header framing, correlated unary (`Call`), streaming (`CallStream`), and reverse worker-to-host callbacks (`ClientConfig.HostHandler` / `CallContext.CallPeer`), cooperative cross-hop wire cancellation (`FrameCancel`), graceful `FrameGoAway`, and strict 3-stage delivery tracking (`StageBeforeWrite`, `StageDispatchedUncertain`, `StageConfirmed`) that **never** silently replays unconfirmed work.

## Verification

```bash
cd primitives/bridge
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go vet ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -v ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -fuzz=FuzzFastCGICodec -fuzztime=3s .
```

See [WIRE_SPECIFICATION.md](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/bridge/WIRE_SPECIFICATION.md) and [CHANGELOG.md](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/bridge/CHANGELOG.md).
