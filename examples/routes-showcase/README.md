# `examples/routes-showcase` — Standalone Polymorphic Routing Showcase

This standalone Go module demonstrates **`rawgo-routes`** (`rawgo.local/primitives/router`) operating completely independently of RawGo MVC or any sibling primitive, using **only the Go standard library + `primitives/router`**.

## Demonstrated Routing Modes

1. **Idiomatic Native Go HTTP + `http.ServeMux` Interop**:
   - Mounts a standard `http.ServeMux` under `/legacy` via `MountStrip("/legacy", legacyMux)`.
   - Uses Go 1.22+ brace syntax (`/native/nodes/{nodeID}`), `r.PathValue("nodeID")`, and standard `func(http.Handler) http.Handler` middleware without casts.
2. **Laravel-Inspired Expressive HTTP Routing**:
   - `AliasMiddleware("token")`, `MiddlewareGroup("api", ...)`, `Group("/api/v1").WithMiddleware("api", "token").NamePrefix("v1.")`, `APIResource("clusters", ...)`, regex constraints, and reverse URL generation (`rt.URL(...)`).
3. **WebSocket Handshake + Event & Binary Opcode Routing (`WSRouter`)**:
   - Mounted at `GET /ws/clusters/:clusterID`, enforcing same-origin checks, pre-upgrade `AuthHook`, subprotocol negotiation (`rawgo.telemetry.v1`), structured event routing (`cluster.:action`), and binary opcode frames (`0x0101`).
4. **TCP Framed Byte-Stream Command Routing (`TCPRouter`)**:
   - Line-framed control plane (`PING`, `AUTH :token`, `CLUSTER STATUS :id *status`, `CLUSTER GET :id`) with bounded `MaxFrameBytes`, connection state bag, and `IdleTimeout`.
5. **UDP Stateless Datagram Dispatch (`UDPRouter`)**:
   - Pooled-buffer telemetry ingestion (`METRIC :clusterID/:metric *value`) and anti-amplification guarded `PING :seq`.

## Verification

```bash
cd examples/routes-showcase
GOWORK=off go test -race -v ./...
GOWORK=off go run ./cmd/routes-showcase
```
