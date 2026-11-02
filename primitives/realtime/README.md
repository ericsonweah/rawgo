# `rawgo.local/primitives/realtime`

Standalone, zero-dependency Server-Sent Events (`text/event-stream`) real-time broker primitive for Go.

## Capabilities

- **Topic Authorization**: Validates subscriber access per topic (`401 Unauthorized` / `403 Forbidden`) before opening streams.
- **Reconnection Replay**: Bounded ring buffer replaying missed events via `Last-Event-ID`.
- **Bounded Slow-Consumer Handling**: Per-subscriber bounded buffers with configurable drop-oldest or disconnect policy (`DisconnectOnSlowConsumer`) and `MaxClients` ceiling.

## Isolated Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
```
