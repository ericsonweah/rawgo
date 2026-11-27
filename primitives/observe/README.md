# `github.com/ericsonweah/rawgo/primitives/observe` (`v0.2.0`)

Standalone, zero-dependency observability primitive for Go providing secret-redacting structured logging (`log/slog`), W3C `traceparent` correlation, cardinality-bounded in-process metrics (`Counter`, `Gauge`, `Histogram` with `P50`/`P95`/`P99` quantiles), concurrent liveness/readiness probes with zero-downtime cloud drain, and an in-process developer inspector console.

## Capabilities & Operational Guarantees

- **Automatic Secret Redaction & $O(1)$ Circular Ring Buffer**:
  - Redacts sensitive attribute keys (`password`, `secret`, `token`, `authorization`, `cookie`, `api_key`, `dsn`, `csrf`, `signing_key`, plus custom `ExtraRedactKeys`) across flat and nested `slog.Group` attributes.
  - Pre-allocated circular diagnostic ring buffer (`RecentEntries(limit)`) evicts oldest entries in $O(1)$ without slice shifting.
  - Optional `LoggerOptions.MaxRecordBytes` bounds individual serialized log lines, and `Logger.Stats()` accounts for `EmittedTotal`, `WriteErrorsTotal`, `TruncatedRecordsTotal`, and `RingEvictedTotal` without panicking on sink I/O errors.
- **Cardinality-Bounded Metrics & Tail Percentiles**:
  - `NewBoundedMetricsRegistry(MetricsOptions{MaxSeries: N})` caps distinct metric series against untrusted key explosions, routing excess unseen series to non-nil overflow sinks and reporting `OverflowSeriesTotal()`.
  - `Histogram` maintains zero-allocation fixed buckets plus a 1,024-sample rolling circular window for `P50`, `P95`, and `P99` quantiles in JSON snapshots and Prometheus/OpenMetrics text exposition (`Handler()`).
- **Concurrent Health, Liveness, Readiness & Graceful Drain**:
  - `HealthChecker` executes probes concurrently under per-probe `context.WithTimeout` with panic recovery and error-string redaction (`"unhealthy"`).
  - Separates `RegisterLiveness` (`/livez` via `LivenessHandler()`) from `RegisterReadiness` (`/readyz` via `ReadinessHandler()`).
  - `SetDraining(true)` marks `/readyz` `503 Service Unavailable` (`status: "draining"`) immediately during shutdown so load balancers stop routing new requests while `/livez` stays `200 OK`.

## Canonical Isolated Verification

```sh
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
