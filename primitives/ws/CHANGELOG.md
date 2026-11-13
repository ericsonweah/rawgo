# Changelog — `rawgo-ws` (`github.com/ericsonweah/rawgo/primitives/ws`)

## `v0.2.0` (2026-11-04)

### Added
- **Standalone WebSocket Primitive (`package rawws`)**: Zero-dependency RFC 6455 & RFC 7692 (`permessage-deflate`) WebSocket server, Go client, and vanilla JavaScript browser client.
- **RFC 6455 Conformance & Hardening**:
  - Opening handshake with `Sec-WebSocket-Accept` SHA-1 verification, `Sec-WebSocket-Version: 13` enforcement (`426 Upgrade Required`), subprotocol negotiation, buffered post-upgrade byte preservation, and inherited HTTP deadline clearing.
  - Strict framing validation: client->server masking required (`ErrUnmaskedClientFrame`), server->client unmasked required (`ErrMaskedServerFrame`), minimal 16-bit/64-bit extended length validation, interleaved control frames during continuation fragmentation, non-resetting `MessageAssemblyTimeout`, whole-message UTF-8 validation (`CloseInvalidFramePayloadData = 1007`), and wire close-code validation (`IsValidWireCloseCode`, `CloseProtocolError = 1002`).
- **RFC 7692 `permessage-deflate`**: Stateless `no_context_takeover` DEFLATE compression with `io.LimitReader` zip-bomb defense (`CloseMessageTooBig = 1009`).
- **Application Envelope & Routing (`v1`)**:
  - Versioned `Envelope` (`event`, `request`, `response`, `cancel`, `subscribe`, `unsubscribe`, `publish`, `ack`, `heartbeat`, `error`), `JSONCodec`, and `BinaryOpcodeCodec`.
  - Deterministic `Router` & `RouteGroup` with `O(1)` static routes, specificity-ordered `:param` / `{param}` / `*` / `**` pattern routes, `ErrRouteConflict` detection, `Freeze()`, connection & message middleware chains, and binary opcode routes.
- **Bidirectional RPC & Remote Cancellation**:
  - `Client.Call` (Client->Server) and `Session.Call` (Server->Client) with bounded pending correlation tables (`MaxPendingRPC`), deadlines, and automatic `KindCancel` frames that cancel in-flight handler `context.Context`.
- **Multi-Tenant Rooms, Presence & Slow-Consumer Policies**:
  - Tenant namespace isolation, `RoomAuthorizer` (`PermSubscribe`, `PermPublish`), `RoomPresence` snapshots, and per-subscriber bounded outbound queues (`MaxOutboundMessages`, `MaxOutboundBytes`) with `SlowConsumerDisconnect`, `SlowConsumerDropNewest`, and `SlowConsumerDropOldest`.
- **Browser Vanilla JS Client (`RawGoWSClient`)**:
  - Embedded `BrowserClientJS` and `BrowserClientHandler()` built on native browser `WebSocket` and `AbortController`.
