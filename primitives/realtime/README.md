# `github.com/ericsonweah/rawgo/primitives/realtime`

Standalone, zero-dependency real-time communication primitive for Go providing **Server-Sent Events (`text/event-stream`)**, a **native RFC 6455 WebSocket Server & Client** (`websocket.go`), and the **`rawgo-live` Server-Driven Live Component Runtime** (`live.go`).

## Capabilities

- **Server-Sent Events (`Broker`)**:
  - **Topic Authorization**: Validates subscriber access per topic (`401 Unauthorized` / `403 Forbidden`) before opening streams.
  - **Reconnection Replay**: Bounded ring buffer replaying missed events via `Last-Event-ID`.
  - **Bounded Slow-Consumer Handling**: Per-subscriber bounded buffers with configurable drop-oldest or disconnect policy (`DisconnectOnSlowConsumer`) and `MaxClients` ceiling.
- **Native RFC 6455 WebSockets (`WSUpgrader`, `WSConn`, `DialWebSocket`)**:
  - Zero-dependency RFC 6455 handshake (`Sec-WebSocket-Key` / `Sec-WebSocket-Accept`), same-origin validation, frame masking/unmasking, multi-frame continuation assembly, `OpPing`/`OpPong`/`OpClose` control frames, and `http.NewResponseController(w).Hijack()` support.
- **`rawgo-live` Stateful Live Component Engine (`LiveHub`)**:
  - Multiplexed WebSocket Protocol v2 (`LiveProtocolVersion = 2`) compatible with `@rawgo/reactive/live` (`LiveRuntime`, `LiveConnection`, `LivePatchCoordinator`).
  - **Tamper-Proof HMAC-SHA256 Signed Snapshots**: Stateless/hybrid state hydration using `SignSnapshot` and `VerifySnapshot` with key-ring rotation support (`PreviousSecrets`).
  - **Declarative Action Dispatch & Magic Actions**: Reflection-based struct hydration and method invocation plus built-in `$set`, `$toggle`, `$refresh`, and `$sync` magic actions.
  - **Multi-Client Real-Time Broadcasts**: `BroadcastComponentRefresh` and `BroadcastRoom` push live DOM morphing patches to all connected browsers in real time.

## Isolated Verification

[`example_test.go`](example_test.go) is an executable ordinary-Go consumer example
using the public broker API, bounded subscription buffers, and explicit cleanup.
No MVC package or sibling primitive is involved. HTTP subscription authorization,
replay and slow-consumer behavior are exercised in `realtime_test.go`.

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
```
