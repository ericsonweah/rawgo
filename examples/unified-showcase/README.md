# `examples/unified-showcase` — Standalone Multiprotocol Consumer & Browser Showcase

This standalone Go application consumes `github.com/ericsonweah/rawgo/primitives/unified` directly (without MVC) and serves **HTTP**, **WebSocket**, **Custom TCP** (`RT\x01` Envelope v1 + custom `LINE ` prefix protocol), and **UDP** (`RU` Envelope v1 + custom `DGRAM:` datagrams) concurrently on the **exact same local IP and numeric port**.

## What It Demonstrates

1. **Coordinated Single-Address Serving (`NewShowcaseApp`)**:
   - Binds one TCP listener and one UDP packet endpoint to the identical IP and numeric port.
   - Executes a shared domain service (`CommandEngine`) across HTTP (`POST /api/op`), WebSocket (`ops.exec` + room broadcast on `ops.live`), Custom TCP (`OP.EXEC` Envelope v1 + `LINE ` text protocol), and UDP (`OP.EXEC` Envelope v1 + `DGRAM:` datagrams).
2. **Secure Multiprotocol Serving (`NewSecureShowcaseServer`)**:
   - Demonstrates `TLSModeRequired` (`HTTPS`, `WSS`, TLS ALPN `rawgo-tcp-v1`) on the TCP listener alongside independent UDP security (`CookieProtector` HMAC-SHA256 stateless source verification + `PacketProtector` AES-256-GCM AEAD + sliding replay window) on the companion UDP endpoint.
3. **Standard Library Interoperability**:
   - Mounts an ordinary `http.HandlerFunc` at `/stdlib/echo` via `Server.HandleHTTP`.
4. **Vanilla Browser Client (`GET /`)**:
   - Serves a zero-dependency HTML/CSS/JS dashboard that loads `/rawgo-ws.js` (`RawGoWSClient`), connects via `window.WebSocket` to `ws://<same-host:port>/ws`, runs HTTP and WebSocket operations, and displays live unified metrics across all 4 protocols.

## Run Tests

```bash
cd examples/unified-showcase
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -race -v ./...
```
