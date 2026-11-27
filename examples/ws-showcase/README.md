# RawGo WebSocket Standalone Showcase (`examples/ws-showcase`)

Demonstrates direct standalone consumption of `github.com/ericsonweah/rawgo/primitives/ws` (`package rawws`) in an ordinary Go application without MVC.

## Capabilities Demonstrated

- RFC 6455 WebSocket upgrade & RFC 7692 `permessage-deflate` negotiation
- Hierarchical route group registration (`rooms.:roomId.post`, `system.presence`)
- Bidirectional RPC (`Client.Call` -> Server handler -> `Session.Call` back to Client -> Server reply)
- Multi-tenant room subscriptions, presence snapshots, and bounded room fan-out
- Serving the zero-dependency vanilla JavaScript browser client at `/rawgo-ws.js`

## Verification

```bash
cd examples/ws-showcase
GOWORK=off go test -race -v ./...
GOWORK=off go run .
```
