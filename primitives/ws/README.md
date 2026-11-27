# `rawgo-ws` (`github.com/ericsonweah/rawgo/primitives/ws` — `package rawws`)

**Version**: `v0.2.0`  
**Dependencies**: `0` third-party packages (100% Go standard library)

`rawgo-ws` is RawGo's standalone, zero-dependency, RFC 6455 & RFC 7692 (`permessage-deflate`) WebSocket server, Go client, and vanilla JavaScript browser client primitive. It provides low-level RFC 6455 framing alongside a full application-level real-time protocol featuring deterministic message routing, bidirectional RPC with remote context cancellation, multi-tenant rooms, presence tracking, and bounded fan-out.

---

## Transport & Protocol Support Matrix

| Capability | Status | Details |
| :--- | :--- | :--- |
| **RFC 6455 Opening Handshake (`ws://` & `wss://`)** | **Delivered & Verified** | HTTP/1.1 Upgrade, `Sec-WebSocket-Accept` SHA-1, `Sec-WebSocket-Version: 13`, subprotocol negotiation, TLS 1.2+ (`wss://`), buffered post-upgrade byte preservation, inherited HTTP deadline clearing. |
| **RFC 6455 Wire Framing & Validation** | **Delivered & Verified** | 7-bit, 16-bit, and 64-bit minimal payload length validation; mandatory client->server masking & server->client unmasked enforcement; multi-frame continuation reassembly with interleaved `Ping`/`Pong` control frames; whole-message UTF-8 validation (`CloseInvalidFramePayloadData = 1007`); wire close-code validation (`CloseProtocolError = 1002`). |
| **RFC 7692 `permessage-deflate`** | **Delivered & Verified** | Stateless `server_no_context_takeover; client_no_context_takeover` DEFLATE compression with `io.LimitReader` decompression cap (`MaxMessageBytes`) preventing zip-bomb memory exhaustion (`CloseMessageTooBig = 1009`). |
| **Application Envelope Protocol (`v1`)** | **Delivered & Verified** | Versioned JSON `Envelope` (`event`, `request`, `response`, `cancel`, `subscribe`, `unsubscribe`, `publish`, `ack`, `heartbeat`, `error`) + compact 16-bit `BinaryOpcodeCodec`. |
| **Message Routing & Middleware** | **Delivered & Verified** | `O(1)` static routes + specificity-sorted dot/slash pattern routes (`:param`, `{param}`, `*`, `**`/`#`), `RouteGroup`, `ErrRouteConflict` detection, `Freeze()`, connection & message middleware chains. |
| **Bidirectional RPC & Remote Cancellation** | **Delivered & Verified** | `Client.Call` (Client->Server) and `Session.Call` (Server->Client) with bounded pending correlation tables, deadlines, and automatic `KindCancel` frames that cancel the remote handler's `context.Context`. |
| **Multi-Tenant Rooms, Presence & Fan-Out** | **Delivered & Verified** | Tenant namespace isolation, `RoomAuthorizer` (`PermSubscribe`, `PermPublish`), `RoomPresence` snapshots, and per-subscriber bounded queues (`MaxOutboundMessages`, `MaxOutboundBytes`) with `SlowConsumerDisconnect`, `SlowConsumerDropNewest`, and `SlowConsumerDropOldest`. |
| **Browser Vanilla JS Client (`RawGoWSClient`)** | **Delivered & Verified** | Zero-dependency browser client (`BrowserClientJS` / `BrowserClientHandler()`) built on native `window.WebSocket` & `AbortController`, verified in live interop tests against `rawws.Server`. |

---

## Quick Start

### 1. Standalone Server & Router

```go
package main

import (
	"context"
	"net/http"
	rawws "github.com/ericsonweah/rawgo/primitives/ws"
)

func main() {
	router := rawws.NewRouter()

	// Route group with named parameter extraction
	rooms := router.Group("rooms")
	rooms.On(":roomId.echo", func(ctx *rawws.Context) error {
		var body map[string]any
		if err := ctx.Bind(&body); err != nil {
			return err
		}
		return ctx.Reply(200, map[string]any{
			"room":    ctx.Param("roomId"),
			"payload": body,
		})
	})
	router.Freeze()

	srv := rawws.NewServer(rawws.DefaultServerConfig(), router)
	mux := http.NewServeMux()
	mux.Handle("/ws", srv)
	mux.Handle("/rawgo-ws.js", rawws.BrowserClientHandler())

	_ = http.ListenAndServe("127.0.0.1:8080", mux)
}
```

### 2. Go Client (`ws://` and `wss://`)

```go
cli, err := rawws.Dial(ctx, "ws://127.0.0.1:8080/ws", rawws.DefaultClientConfig())
if err != nil {
	panic(err)
}
defer cli.Close(rawws.CloseNormalClosure, "bye")

// Subscribe to a room
_ = cli.Subscribe(ctx, "general")

// Make a correlated RPC call with context timeout
resp, err := cli.Call(ctx, "rooms.general.echo", map[string]string{"hello": "world"})
```

### 3. Browser Vanilla JS Client (`RawGoWSClient`)

```html
<script src="/rawgo-ws.js"></script>
<script>
  const client = new RawGoWSClient("ws://localhost:8080/ws");
  await client.connect();
  await client.subscribe("general");

  const ac = new AbortController();
  const res = await client.call("rooms.general.echo", { hello: "browser" }, { signal: ac.signal });
  console.log(res.payload);
</script>
```

---

## Verification Commands

```bash
cd primitives/ws
GOWORK=off go test -race -v ./...
GOWORK=off go test -run=^$ -bench=. -benchmem .
```
