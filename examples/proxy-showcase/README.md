# Standalone Reverse-Proxy Showcase (`examples/proxy-showcase`)

Demonstrates consuming `github.com/ericsonweah/rawgo/primitives/proxy` directly inside a plain Go application without RawGo MVC or any sibling primitive imports.

## Capabilities Demonstrated
- Weighted Round-Robin pool (`3:1`) with active health checks (`/healthz`) and prefix stripping (`/api` -> `/`).
- Least-In-Flight realtime pool handling Server-Sent Events (`text/event-stream`) and HTTP/1.1 WebSocket (`101 Switching Protocols`) bidirectional byte tunnels.
- Live backend draining (`px.DrainBackend("api-pool", "api-primary")`) and point-in-time snapshot inspection (`px.Snapshot()`).

## Verification

```bash
cd examples/proxy-showcase
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=1 go test -v -race ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0 go run .
```
