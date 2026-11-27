# rawgo-proxy (`github.com/ericsonweah/rawgo/primitives/proxy`)

`rawgo-proxy` is a standalone, zero-third-party-dependency HTTP/1.1, HTTPS, and HTTP/2 reverse-proxy primitive for Go. It extends `net/http`, `net/http/httputil.ReverseProxy`, and `http.Transport` with multi-pool backend selection, deterministic host/path/method/header routing, active and passive health checks, generation-fenced updates, connection draining across streaming bodies and upgraded tunnels, SSRF and DNS-rebinding defenses, opt-in budgeted retries, and structured operational visibility.

- **Module Path**: `github.com/ericsonweah/rawgo/primitives/proxy` (local first-party coordinate prior to public module path assignment)
- **Version**: `0.2.0` (`proxy.Version == "0.2.0"`)
- **Supported Go Versions**: Go `1.27+` (verified on `go1.27.3`; compatible with standard-library `net/http` `1.22+` APIs)
- **Dependencies**: 100% Go standard library (`0` third-party packages, `0` `golang.org/x/...` modules, `0` sibling RawGo primitive imports)

---

## 1. Installation & Standalone Guarantee

`rawgo-proxy` is an independent Go module. Importing `github.com/ericsonweah/rawgo/primitives/proxy` never starts background workers, opens sockets, registers global HTTP handlers, or mutates `http.DefaultTransport`.

```bash
cd primitives/proxy
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0 go test -v ./...
```

In a consuming application before external module publication, add a module dependency and local `replace` directive:

```go
require github.com/ericsonweah/rawgo/primitives/proxy v0.2.0
replace github.com/ericsonweah/rawgo/primitives/proxy => ../../primitives/proxy
```

---

## 2. Quickstart: Minimal Single-Target Reverse Proxy

```go
package main

import (
	"context"
	"log"
	"net/http"
	"time"

	"github.com/ericsonweah/rawgo/primitives/proxy"
)

func main() {
	cfg, err := proxy.SingleTargetConfig("http://127.0.0.1:8081")
	if err != nil {
		log.Fatal(err)
	}

	px, err := proxy.New(cfg)
	if err != nil {
		log.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = px.Shutdown(ctx)
	}()

	srv := &http.Server{
		Addr:              ":8080",
		Handler:           px,
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Fatal(srv.ListenAndServe())
}
```

---

## 3. Protocol Scope & Matrix (`go1.27.3`)

| Feature / Protocol | Inbound (`Server -> Proxy`) | Outbound (`Proxy -> Backend`) | Notes & Verification |
| :--- | :--- | :--- | :--- |
| **HTTP/1.1** | Supported | Supported | Full-duplex body streaming enabled via `http.ResponseController.EnableFullDuplex()`. |
| **HTTPS (TLS 1.2 / 1.3)** | Supported via `http.Server` | Supported via per-backend `*http.Transport` | Enforces TLS `>= 1.2`, hostname verification, custom Root CAs, and mTLS client certificates. |
| **HTTP/2 (`h2` over TLS)** | Supported (`net/http` stdlib) | Supported (`ForceAttemptHTTP2: true` by default on HTTPS backends unless `PoolConfig.DisableHTTP2: true`) | Verified end-to-end (`r.ProtoMajor == 2`) in `TestHTTP1AndHTTPSAndHTTP2Matrix`. |
| **Chunked & Duplex Streaming** | Supported | Supported | Streaming uploads and downloads flush immediately (`FlushInterval: -1` on SSE/streams) without buffering entire bodies. |
| **Server-Sent Events (`text/event-stream`)** | Supported | Supported | Automatically switches from `RequestTimeout` to `StreamTimeout` (`1h` default) and flushes event frames immediately. |
| **HTTP/1.1 WebSocket (`101 Switching Protocols`)** | Supported (when `RouteConfig.AllowWebSocket: true`) | Supported (`http://` and `https://` upstreams) | Raw bidirectional byte tunnel via `trackedUpgradeConn`; tracks active tunnel lifetimes and idle timeouts without parsing WebSocket frames. |
| **HTTP Trailers, `1xx`, `HEAD`, `204`/`304`** | Supported | Supported | Preserves multi-value headers, `Set-Cookie`, trailers, `100-Continue`/`103 Early Hints`, and bodyless semantics. |

### Explicit Protocol Non-Claims (Limitations)

In accordance with RawGo's zero-dependency standard-library boundary:
- **No Unencrypted HTTP/2 (`h2c`)**: Standard-library `net/http` in `go1.27` does not negotiate cleartext `h2c` upgrade/prior-knowledge without external framing packages.
- **No Native gRPC Framing or HTTP/3 (QUIC)**: `rawgo-proxy` does not parse gRPC protobuf frames or implement QUIC/HTTP/3.
- **No Extended `CONNECT` (RFC 8441), Raw TCP/UDP, or TLS Passthrough**: `rawgo-proxy` is an L7 HTTP/HTTPS reverse proxy. Inbound `CONNECT` requests are rejected (`405 Method Not Allowed`) so the proxy can never act as an open forward tunnel.
- **No Application-Layer WebSocket Frame Inspection**: WebSocket upgrades (`101 Switching Protocols`) tunnel raw bytes after handshake verification and respect `StreamIdleTimeout`, `StreamTimeout`, and `DrainTimeout`.

---

## 4. Routing & Deterministic Rewriting

### Matching Precedence
Routes are validated (`ValidateConfig`) before activation and ordered deterministically:
1. Higher explicit `RouteConfig.Priority` wins first.
2. **Host specificity**: Exact host (`api.example.com`) > Wildcard host (`*.example.com`, requiring at least one subdomain label and never matching bare `example.com`) > Catch-all (`""` or `"*"`).
3. **Path specificity**: `PathExact` > `PathPrefix`, then longer match pattern length.
4. **Constraint specificity**: Routes specifying `Methods`, `Headers`, or `Predicate` rank ahead of unconstrained routes at the same host/path tier.

Ambiguous routes with identical host, path kind, path pattern, methods, headers, and priority (without a custom `Predicate`) are rejected at validation time with `ErrRouteConflict`.

### Explicit Path, Query, Host, and Header Rewriting
- **Segment-Boundary Prefix Matching**: `PathPrefix: "/api"` matches `/api`, `/api/`, and `/api/v1`, and never matches `/apiv2`.
- **Escaped Path & Trailing-Slash Preservation**: `StripPrefix` and `ReplacePrefix` rewrite both `URL.Path` and `URL.RawPath` (when valid) without collapsing `%2F` (`/` encoded inside a path segment) or dropping trailing slashes. Requests containing path-traversal segments (`..`) or control characters (`\x00`, `\r`, `\n`) are rejected with `400 Bad Request`.
- **Query Preservation**: Existing query parameters, duplicate keys (`?tag=a&tag=b`), and key order are preserved; `AddQuery`, `SetQuery`, and `RemoveQuery` apply deterministically.
- **Host Header Policy**: By default (`PreserveHost: false`), outbound `Request.Host` is set to the selected backend's authority. Setting `PreserveHost: true` retains the validated downstream `Host`, or `RewriteConfig.HostHeader` sets an explicit authority.

---

## 5. Backend Pools & Load-Balancing Strategies

Each `PoolConfig` manages a set of `BackendConfig` targets with stable IDs and isolated `*http.Transport` instances:
- `BalancerRoundRobin`: Lock-free atomic cursor across eligible backends.
- `BalancerWeighted`: Smooth Weighted Round-Robin (`current_weight += effective_weight`, decrementing the winner by `total_weight`) under a per-pool mutex for deterministic distribution without bursty clustering.
- `BalancerLeastInFlight`: Selects the eligible backend with the lowest active `InFlight` count, breaking ties via the round-robin cursor.
  - **What `InFlight` Measures**: An ordinary request remains `InFlight` from atomic admission until its response body EOF/close completes. An SSE stream or `101 Switching Protocols` WebSocket tunnel remains `InFlight` until the stream or hijacked connection closes.
- `BalancerConsistentHash`: FNV-1a consistent hashing across cookie (`AffinityCookie`), header (`AffinityHeader`), query (`AffinityQuery`), or client IP, automatically falling back to healthy backends when the primary target is unhealthy, draining, or at capacity.
- `BalanceMaglev` (`MaglevTable`, `BuildMaglevTable`): Google's Eisenbud et al. (NSDI 2016) $O(1)$ consistent-hashing lookup table over configurable prime `MaglevTableSize` (default `65537`), using dual independent 64-bit hashes `(offset, skip)`, weighted round-robin `[]uint16` slot population, zero-allocation `Lookup(key)` (`< 20 ns/op`, `0 B/op`, `0 allocs/op`), $\le 2\%$ load skew, minimal disruption ($< 1/N + \varepsilon$) on backend removal, and configurable `HashKeyHeader` / `HashKeyCookie` / client IP fallback.
- `BalancerCustom`: User-supplied `Selector` interface.
  - **Callback Contract**: `Selector.Select` and `RouteConfig.Predicate` must be safe for concurrent invocation, must not mutate the passed slice, and must not block on network I/O.

### Atomic Selection & Admission Boundary
`selectBackend` evaluates eligibility (`State == BackendHealthy && !draining`) and increments `inFlight` via a compare-and-swap loop (`tryAdmit`) against `BackendConfig.MaxInFlight`. A removed, unhealthy, draining, or full backend is never selected. When no eligible backend exists:
- **Default (`FailOpen: false`)**: Returns `503 Service Unavailable` (`ErrNoHealthyBackends`).
- **Explicit (`FailOpen: true`)**: Permits fallback only to passive-unhealthy backends that are still in the pool, not draining, and below `MaxInFlight`.

---

## 6. Active & Passive Health Management, Atomic Updates, and Draining

### Active Probing (`HealthCheckConfig`)
- Opt-in (`px.StartHealthChecks(ctx)` or `Config.AutoStartHealthChecks: true`).
- Bounded worker concurrency (`MaxConcurrency`, default `8`), bounded response-body read (`MaxBodyBytes`, default `4 KiB`), deterministic jitter (`Jitter`), and redirect blocking (probes never follow `3xx` redirects).
- Configurable `FailureThreshold` and `SuccessThreshold` prevent single-probe flapping.
- **Stale Probe Fencing**: Every manual override (`SetBackendHealth`), drain transition (`DrainBackend`), or configuration replacement increments the backend's atomic `stateGen`. If an in-flight probe started under an older generation finishes late, its result is discarded and counted in `Snapshot().StaleProbesIgnoredTotal`.

### Passive Health Observation (`PassiveHealthConfig`) & Statistical Outlier Detection (`OutlierDetector`)
- Observes live traffic outcomes. Dial errors, TLS handshake errors, response-header timeouts, and configurable gateway status codes (`502`, `503`, `504` by default) increment consecutive failures.
- **Envoy-Style Passive Outlier Detection (`OutlierDetector`, `OutlierDetectionConfig`)**: Tracks per-backend rolling outcome windows (`RecordOutcome`), ejecting both consecutive-5xx (`Consecutive5xxThreshold`) and statistical Z-score success-rate outliers (`rate < mean - SuccessRateStdevFactor * stdev` across `SuccessRateMinHosts` with `SuccessRateRequestVolume`). Ejection penalties escalate as `k * BaseEjectionTime` capped at `MaxEjectionTime`, strictly enforce `MaxEjectionPercent` (e.g. `50%`) panic-threshold protection during cascading upstream failures, and automatically uneject backends once their penalty expires.
- **Bounded Non-Blocking Shadow Traffic Mirroring (`ShadowMirror`, `ShadowMirrorConfig`)**: Basis-point sampled (`SampleRateBps` `0..10000`) fire-and-forget shadow HTTP mirroring via `WrapHandler` or `RouteConfig.ShadowMirror` / `Config.ShadowMirror`. Buffers request bodies up to `MaxBodyBytes` without breaking primary `r.Body` streams, clones headers (stripping `Cookie`/`Authorization` when `RedactCredentials: true`), dispatches asynchronously onto a bounded worker pool (`QueueSize`, `Workers`, `MirrorTimeout`, non-blocking drop counted in `DroppedFullCount()`), and drains cleanly on `Shutdown(ctx)`.
- **Distinguishing Non-Backend Failures**: Downstream client cancellation (`context.Canceled` on the incoming request), policy rejections (`400`/`403`/`413`/`429`), and ordinary application responses (`4xx`, `500 Internal Server Error`) **never** mark a backend unhealthy.
- Unhealthy backends automatically recover after `UnhealthyCooldown` (`15s` default) or via active health probes.

### Atomic Configuration Updates & Connection Draining
All dynamic mutations (`UpdateConfig`, `UpsertPool`, `UpdatePoolBackends`, `DrainBackend`, `UndrainBackend`, `SetBackendHealth`, `RemoveBackend`, `UpsertRoute`, `RemoveRoute`) validate the full candidate configuration first; invalid updates return an error and leave the active state untouched.

When a backend is drained or removed:
1. It immediately stops accepting new requests or retry attempts.
2. In-flight response bodies, SSE streams, and hijacked WebSocket tunnels continue up to `Timeouts.DrainTimeout` (`15s` default).
3. If `DrainTimeout` expires while streams remain open, the backend cancels its per-backend drain context and force-closes tracked hijacked connections, incrementing `DrainForcedCloses` and firing `Hooks.OnDrainComplete(..., timedOut=true)`.
4. Owned `*http.Transport` idle connections are closed once draining finishes. Caller-supplied `BackendConfig.Transport` (`http.RoundTripper`) instances are **never** closed by `rawgo-proxy`.

---

## 7. Retries, Replayable Bodies, and Uncertain Outcomes

Retries (`RetryPolicy`) are **disabled by default** (`Enabled: false`, `MaxAttempts: 1`). When enabled:
- Only idempotent methods (`GET`, `HEAD`, `OPTIONS`, `TRACE` by default) or requests carrying `IdempotencyKeyHeader` when `AllowIdempotencyKeyRetries: true` are eligible.
  - **Important**: An idempotency-key header only permits proxy-side replay if the upstream service itself deduplicates side effects; `rawgo-proxy` never claims exactly-once execution.
- Request bodies are buffered up to `MaxReplayBodyBytes` (`64 KiB` default). Requests whose body exceeds `MaxReplayBodyBytes` are streamed once and never retried.
- Retries are governed by a per-pool token-bucket `RetryBudget` (`TokensPerSecond`, `Burst`) to prevent retry storms.
- **No Retry After Response Commitment**: Once status headers or body bytes have been written to the client, or a connection has been hijacked for WebSocket upgrade, no retry is ever attempted.
- **Uncertain Outcomes**: If a connection fails after request bytes may have been transmitted (`response header timeout`, `EOF` after write), `RequestEvent.UncertainOutcome` is set to `true` and `Snapshot().UncertainOutcomesTotal` is incremented.
- **Wire vs Proxy Attempts**: `RetryPolicy.MaxAttempts` counts proxy-level attempts (`px.ServeHTTP` dispatch loops). Standard-library `http.Transport` may internally retry a stale keep-alive socket before bytes are written; custom `http.RoundTripper` implementations control their own internal wire retries.

---

## 8. Resource Sizing & Timeout Reference

| Parameter | Default | Purpose |
| :--- | :--- | :--- |
| `Timeouts.DialTimeout` | `5s` | TCP dial deadline per upstream connection attempt. |
| `Timeouts.TLSHandshakeTimeout` | `5s` | Outbound TLS handshake deadline. |
| `Timeouts.ResponseHeaderTimeout` | `15s` | Maximum wait for upstream status & headers after request transmission. |
| `Timeouts.RequestTimeout` | `30s` | Total deadline for ordinary HTTP requests (automatically disarmed once SSE or `101` upgrade commits). |
| `Timeouts.StreamTimeout` | `1h` | Maximum lifetime for SSE (`text/event-stream`) or WebSocket tunnels. |
| `Timeouts.StreamIdleTimeout` | `2m` | Per-read/write inactivity deadline on hijacked WebSocket tunnels. |
| `Timeouts.DrainTimeout` | `15s` | Grace period for in-flight bodies and tunnels before forced termination on backend removal/shutdown. |
| `Limits.MaxActiveRequests` | `0` (unbounded) | Maximum concurrent requests across the proxy (`0` = unlimited). |
| `Limits.MaxQueuedRequests` | `0` | Optional bounded FIFO wait queue when `MaxActiveRequests` is full (`QueueTimeout` default `2s`). |
| `Limits.MaxRequestBodyBytes` | `32 MiB` | Maximum downstream request body size before `413 Payload Too Large`. |
| `Limits.ReadBufferSize` / `WriteBufferSize` | `32 KiB` | Per-transport HTTP read/write buffer sizes and copy buffer pool size. |

---

## 9. Operational Visibility: Hooks, Snapshots, and Handlers

- `px.Snapshot()` returns a point-in-time `ProxySnapshot` containing totals (`RequestsTotal`, `ActiveRequests`, `QueuedRequests`, `RejectedOverloadTotal`, `RejectedPolicyTotal`, `RoutingMissesTotal`, `NoHealthyBackendsTotal`, `RetriesTotal`, `RetryBudgetExhaustedTotal`, `UncertainOutcomesTotal`, `UpgradesActive`, `StaleProbesIgnoredTotal`), latency buckets (`<=1ms`, `<=5ms`, `<=25ms`, `<=100ms`, `<=500ms`, `<=2.5s`, `+Inf`), and per-pool/per-backend counters (`InFlight`, `ActiveStreams`, `TotalRequests`, `BytesIn`, `BytesOut`, `ConsecutiveFailures`, `LastProbeLatency`, `LastError`).
- `Config.Hooks` provides structured, allocation-conscious callbacks: `OnRequestComplete(RequestEvent)`, `OnRetry(RetryEvent)`, `OnHealthChange(HealthChangeEvent)`, `OnProbeResult(ProbeEvent)`, `OnDrainStart`, `OnDrainComplete`, and `OnConfigUpdate`.
- Optional `http.Handler` endpoints (never mounted automatically):
  - `px.LivenessHandler()`: `200 OK` (`{"status":"alive"}`) while running, `503` when closed.
  - `px.ReadinessHandler()`: `200 OK` (`{"status":"ready"}`) when running and all pools have at least one healthy backend (or no pools configured), `503` otherwise.
  - `px.SnapshotHandler()`: JSON-serialized `ProxySnapshot` with redacted backend URLs.
