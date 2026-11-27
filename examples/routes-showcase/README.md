# `examples/routes-showcase` — Standalone HTTP Routing & Message Dispatch Showcase

This standalone Go module demonstrates **`rawgo-routes`** (`github.com/ericsonweah/rawgo/primitives/router v0.2.0`) operating independently of RawGo MVC or any sibling primitive, using **only the Go standard library + `primitives/router`**.

## Architectural Ownership Boundary

`rawgo-routes` owns pure HTTP routing (`router.Router`) and synchronous, zero-I/O message/command dispatch (`router.Dispatcher[M]`). Network listeners, connection lifecycles, and wire framing remain explicitly owned by the caller (`showcase.Service` in this standalone example, or `primitives/{http,ws,tcp,udp}` when composed in `mvc`):

1. **Conventional Go `net/http` + `http.ServeMux` Interop**:
   - Mounts a standard `http.ServeMux` under `/legacy` via `MountStrip("/legacy", legacyMux)`.
   - Uses Go 1.22+ brace syntax (`/native/nodes/{nodeID}`), `r.PathValue("nodeID")`, and standard `func(http.Handler) http.Handler` middleware without casts.
2. **Expressive HTTP Routing**:
   - `AliasMiddleware("token")`, `MiddlewareGroup("api", ...)`, `Group("/api/v1").WithMiddleware("api", "token").NamePrefix("v1.")`, `APIResource("clusters", ...)`, regex constraints, and safe reverse URL generation (`rt.URL(...)`).
3. **WebSocket Upgrade vs Post-Upgrade Message Dispatch (`Dispatcher[*WSMessage]`)**:
   - `GET /ws/clusters/:clusterID` handles HTTP upgrade negotiation and `http.Hijacker` socket handoff, while complete decoded JSON envelopes dispatch synchronously through `WSDispatch` (`cluster.:action`).
4. **Framed TCP Stream Command Dispatch (`Dispatcher[*TCPCommand]`)**:
   - Caller-owned `bufio.Scanner` line framing extracts complete lines from `net.Conn` before dispatching tokenized commands (`PING`, `AUTH :token`, `CLUSTER STATUS :id *status`, `CLUSTER GET :id`) through `TCPDispatch`.
5. **Decoded UDP Datagram Dispatch (`Dispatcher[*UDPDatagram]`)**:
   - Caller-owned `net.PacketConn` loop decodes datagrams before dispatching `PING :seq` and `METRIC :clusterID/:metric *value` through `UDPDispatch`.

## Verification

```bash
cd examples/routes-showcase
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off go test -race -v ./...
```
