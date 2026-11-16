# Changelog (`rawgo-proxy`)

All notable changes to `github.com/ericsonweah/rawgo/primitives/proxy` are documented in this file.

## [v0.2.0] - 2026-11-16

### Added
- **Google Maglev $O(1)$ Consistent-Hashing Lookup Table (`MaglevTable`, `BuildMaglevTable`, `BalanceMaglev`)**:
  - Implemented Eisenbud et al. (NSDI 2016) Maglev consistent hashing over prime table size $M$ (`DefaultMaglevTableSize = 65537`, configurable via `PoolConfig.MaglevTableSize`), dual independent 64-bit hashes `(offset, skip)`, weighted round-robin `[]uint16` slot population, and zero-allocation $O(1)$ `Lookup(key)` (`< 20 ns/op`, `0 B/op`, `0 allocs/op`, $\le 2\%$ skew, $< 1/N + \varepsilon$ disruption).
  - Wired `BalanceMaglev` with `HashKeyHeader`, `HashKeyCookie`, and client IP fallback directly into `PoolConfig` and dynamic pool selection.
- **Envoy-Style Statistical Passive Outlier Detection & Panic Protection (`OutlierDetector`, `OutlierDetectionConfig`)**:
  - Rolling per-backend outcome window (`RecordOutcome`) supporting consecutive-5xx (`Consecutive5xxThreshold`) and statistical Z-score (`rate < mean - SuccessRateStdevFactor * stdev`) ejection, escalating penalty `k * BaseEjectionTime` capped at `MaxEjectionTime`, strict `MaxEjectionPercent` panic-threshold protection, and automatic recovery upon penalty expiry.
- **Bounded Non-Blocking Shadow Traffic Mirror (`ShadowMirror`, `ShadowMirrorConfig`)**:
  - Equidistributed basis-point sampled (`SampleRateBps` `0..10000`) asynchronous HTTP mirroring (`WrapHandler`, `RouteConfig.ShadowMirror`, `Config.ShadowMirror`) with bounded request body replay (`MaxBodyBytes`) that preserves full primary `r.Body` streams, optional credential stripping (`RedactCredentials`), non-blocking drop telemetry (`DroppedFullCount`), and clean worker pool `Shutdown(ctx)`.

## [v0.1.0] - 2026-11-06

### Added
- **Standalone Reverse-Proxy Primitive (`github.com/ericsonweah/rawgo/primitives/proxy`)**:
  - Built on `net/http`, `net/http/httputil.ReverseProxy` (`Rewrite`), and per-backend `*http.Transport` with zero third-party dependencies.
  - Full protocol coverage for HTTP/1.1, HTTPS (TLS 1.2/1.3, custom Root CAs, mTLS), HTTP/2 (`h2`), full-duplex streaming uploads/downloads, Server-Sent Events (`text/event-stream`), HTTP/1.1 WebSocket `101 Switching Protocols` raw byte tunneling, HTTP trailers, `1xx` responses, `HEAD`, and bodyless responses.
- **Deterministic Routing & Rewriting**:
  - Host matching (exact, `*.domain` wildcard with strict label boundary, catch-all), path matching (`PathExact`, segment-bounded `PathPrefix`), HTTP method, header, and custom `Predicate` matching with conflict detection (`ErrRouteConflict`).
  - Explicit path (`StripPrefix`, `ReplacePrefix`), query (`AddQuery`, `SetQuery`, `RemoveQuery`), `Host`, and header rewrites preserving escaped `%2F` segments, trailing slashes, and duplicate query parameter ordering.
- **Backend Pools & Atomic Admission**:
  - `BalancerRoundRobin`, `BalancerWeighted` (Smooth Weighted Round-Robin), `BalancerLeastInFlight`, `BalancerConsistentHash` (cookie/header/query/client-IP affinity with automatic fallback), and `BalancerCustom` (`Selector`).
  - Atomic selection/admission boundary (`tryAdmit`) enforcing health, drain state, and `MaxInFlight`; fail-closed (`503`) by default with explicit `FailOpen: true` option.
- **Active & Passive Health Management and Connection Draining**:
  - Active HTTP/HTTPS health prober with bounded concurrency, bounded body reads, jitter, redirect blocking, `FailureThreshold`/`SuccessThreshold`, and generation-fenced stale probe rejection.
  - Passive failure observation distinguishing transport/gateway errors from client cancellation, policy rejections, and application `4xx`/`500` errors.
  - Live atomic updates (`UpdateConfig`, `UpsertPool`, `UpdatePoolBackends`, `DrainBackend`, `UndrainBackend`, `SetBackendHealth`, `RemoveBackend`, `UpsertRoute`, `RemoveRoute`) and deadline-bounded draining (`DrainTimeout`) across response bodies, SSE streams, and hijacked WebSocket connections without closing caller-owned transports.
- **Security, Bounded Retries, and Visibility**:
  - SSRF & dial-time DNS-rebinding protection (`DestinationPolicy`), RFC 7230 hop-by-hop and `Connection`-nominated header stripping, `TrustedProxyPolicy` (`X-Forwarded-*` / `Forwarded`), and credential/query/header redaction.
  - Opt-in retries with token-bucket `RetryBudget`, bounded body replay (`MaxReplayBodyBytes`), `AllowIdempotencyKeyRetries`, no retry after response commitment, and `UncertainOutcome` reporting.
  - Structured `Hooks`, point-in-time `Snapshot()`, and optional `LivenessHandler()`, `ReadinessHandler()`, and `SnapshotHandler()`.
