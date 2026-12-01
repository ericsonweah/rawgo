# `primitives/servicemesh` (`v0.2.0`) — Zero-Dependency Service Mesh Sidecar, Networked xDS Control Plane & Lock-Free P2C/EWMA L7 Reverse Proxy

`github.com/ericsonweah/rawgo/primitives/servicemesh` provides a 100% Go-standard-library service mesh control plane and L7 sidecar reverse proxy with zero third-party or sibling-primitive dependencies:

## Core Capabilities (`v0.2.0`)

- **Lock-Free Zero-Allocation Routing & Endpoint Picker (`servicemesh.go`)**:
  - `SidecarProxy` stores compiled immutable routing/cluster state via `atomic.Pointer` and tracks per-endpoint Peak-EWMA latency, active `inFlight` requests, consecutive 5xx counts, and ejection deadlines using lock-free atomics (`0 allocs/op` on both `SelectEndpoint` and non-mirrored `RouteRequest`).
  - Routes are compiled on `ApplySnapshot` in **longest `PathPrefix` first** order (breaking ties by header-matcher specificity, then declaration order) with pre-normalized `http.CanonicalHeaderKey` header matchers.
  - `MirroredEvents()` uses a bounded circular ring buffer (`DefaultMaxMirrorHistory = 256`, configurable via `SetMaxMirrorHistory`) so long-running sidecars never leak memory.
- **Real L7 HTTP/HTTPS Reverse Proxy Data Plane (`proxy_net.go`)**:
  - `SidecarProxy.ServeHTTP` and `SidecarProxy.ProxyHandler(opts ProxyOptions)` forward live HTTP/1.1 & HTTP/2 traffic over a pooled `*http.Transport`, propagating `context.Context` and `RouteSpec.Timeout`, stripping standard and RFC 9110 §7.6.1 `Connection`-nominated hop-by-hop headers (`CopyProxyHeaders`), streaming response bodies via pooled 32 KiB buffers with immediate `http.ResponseController` chunk flushing for SSE/NDJSON/chunked streams, and emitting `X-RawGo-Mesh-Cluster` / `X-RawGo-Mesh-Endpoint` response headers.
  - **Zero-Trust SPIFFE mTLS (`spiffe_mtls.go`) & Standalone CLI (`cmd/rawgo-mesh`)**: `NewMeshTrustCA`, `IssueWorkloadSVID`, `VerifyWorkloadPeerCert`, and `BuildMutualTLSConfig` (reusing pre-parsed `x509.CertPool` across TLS 1.3 handshakes), plus `RunCLI` (`validate`, `ca-init`, `self-test`) and deterministic `Shutdown(ctx)` shadow cancellation.
  - **Cluster Bulkheads**: `ClusterSpec.MaxInFlight` enforces atomic admission control (`ErrClusterOverloaded`, HTTP `503` / `429`).
  - **Safe Idempotent Retry Discipline**: Retries upstream dial errors and `502`/`503`/`504` responses up to `RouteSpec.MaxRetries` **only** for idempotent HTTP methods (`GET`, `HEAD`, `OPTIONS`, `PUT`, `DELETE`) or requests carrying an `Idempotency-Key` header—never blindly retrying unsafe `POST`/`PATCH` mutations.
  - **Bounded Async Shadow Mirroring**: Clones and forwards live shadow requests (`<= MaxShadowBodyBytes`, default 64 KiB) to `RouteSpec.MirrorCluster` through a bounded worker semaphore (dropping overflow cleanly via `ShadowDroppedTotal`) and drains in-flight shadow requests on `SidecarProxy.Close()`.
- **Networked xDS Control Plane, Watch Stream & Active Health Prober (`controlplane_net.go`)**:
  - `ControlPlane.HTTPHandler(secret)` serves `/xds/v1/snapshot` (`ETag` / `304 Not Modified`), `/xds/v1/publish`, `/xds/v1/ack`, `/xds/v1/watch` (SSE `text/event-stream` and long-poll JSON), `/xds/v1/history`, and `/xds/v1/stats` with optional constant-time HMAC-SHA256 `X-Mesh-Signature` authentication (`ComputeMeshSignature`).
  - `SidecarProxy.SyncOnceHTTP` pulls snapshots over HTTP, preserves last-known-good routing on validation failure, and reports `ACK`/`NACK` `DiscoveryResponse` records back to `/xds/v1/ack`.
  - `SidecarProxy.StartActiveHealthProber` actively probes upstream endpoints via HTTP `/healthz` or TCP dial (`Labels["probe"] = "tcp"`), ejecting unhealthy instances and immediately recovering restored endpoints.
  - `SidecarProxy.Stats()` exposes `SidecarStats` (`RequestsTotal`, `UpstreamErrorsTotal`, `RetriesTotal`, `OutlierEjectionsTotal`, `OverloadRejectsTotal`, `ShadowDispatchedTotal`, `ShadowDroppedTotal`, `ActiveVersion`).

## Verification

```sh
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go vet ./...
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -bench=. -benchmem -run=^$ ./...
```
