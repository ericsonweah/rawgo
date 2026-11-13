# `rawgo-monitor` (`github.com/ericsonweah/rawgo/primitives/monitor` `v0.2.0`)

**Production-Grade Monitoring, Diagnostics & Operational Intelligence for Go**

`rawgo-monitor` (`github.com/ericsonweah/rawgo/primitives/monitor` `v0.2.0`) is RawGo's standalone, zero-third-party-dependency monitoring, application performance monitoring (APM), distributed tracing, runtime diagnostics, multi-tier health checking, SLO/error-budget tracking, alerting, and operational dashboard primitive.

Built strictly with the Go standard library (`net/http`, `runtime`, `runtime/metrics`, `runtime/pprof`, `runtime/trace`, `log/slog`, `sync/atomic`, `crypto/hmac`, `crypto/sha256`, `encoding/json`) and RawGo-owned code, `rawgo-monitor` works directly in any ordinary Go application and integrates into RawGo MVC through its public API.

---

## Core Capabilities

1. **Dimensional Metrics Engine & Cardinality Guard (`metrics.go`)**:
   - Lock-free atomic `Counter` (`Inc`, `Add`), `Gauge` (`Set`, `Inc`, `Dec`, `Add`), and bounded-bucket `Histogram` (`Observe`, `Snapshot` with interpolated `P50`, `P90`, `P95`, `P99` percentiles).
   - Dimensional `Labels` (`map[string]string`) with canonical sorting, automatic sensitive key/value redaction (`password`, `secret`, `token`, `api_key`, `authorization`, `cookie`, `jwt`, `bearer` -> `[REDACTED]`), and configurable `MaxSeriesPerMetric` / `MaxTotalSeries` overflow protection (`__overflow__="true"` + `monitor_cardinality_overflow_total`).
   - Native OpenMetrics / Prometheus text exposition (`Registry.PrometheusText()`, `Registry.PrometheusHandler()`) and structured JSON snapshots (`Registry.Snapshot()`, `Registry.JSONHandler()`).
2. **Application Performance Monitoring (APM) & Distributed Tracing (`apm_and_tracing.go`)**:
   - W3C Trace Context (`traceparent` / `tracestate`) parsing, validation, and outbound HTTP request injection (`ParseTraceparent`, `InjectHTTPHeaders`).
   - Pluggable `Sampler` policies: `AlwaysSample()`, `NeverSample()`, `ProbabilitySampler(ratio)`, and `RateLimitingSampler(maxPerSec)` with parent-sampled flag preservation.
   - `Tracer` & `Span` lifecycle (`StartSpan`, `SetAttribute`, `AddEvent`, `RecordError`, `End`) with bounded ring buffers for recent and slow spans (`SlowOperationThreshold`).
   - `NormalizeRoutePath` (`:id`, `:uuid`, `:token`) to prevent dynamic URL segments from causing metric cardinality explosions.
   - `Monitor.HTTPMiddleware`, `Monitor.TrackOperation(ctx, category, operation, fn)`, `Monitor.TrackJob(ctx, queue, jobType, fn)`, and `CorrelateSlogHandler` (injecting `trace_id`, `span_id`, and `correlation_id` into `log/slog` records).
3. **Runtime / Process Telemetry, Multi-Tier Health & Native Profiling (`runtime_and_health.go`)**:
   - `RuntimeMonitor` combining `runtime.ReadMemStats` and Go's `runtime/metrics` (`/cpu/classes/...`) with allocation rate calculation (`AllocRateBytesPerSec`), GC pause P95/max tracking, and bounded historical trend retention.
   - `HealthManager` supporting `ProbeKindLiveness`, `ProbeKindReadiness`, and `ProbeKindStartup` with per-probe timeouts, `CriticalityRequired` (HTTP `503` on failure) vs `CriticalityDegraded` (HTTP `200` with `"status": "degraded"`), and automatic DSN/URL credential sanitization (`SanitizeDiagnosticError`).
   - Opt-in `DiagnosticProfiler` (disabled by default) wrapping `runtime/pprof` and `runtime/trace` with optional `Authorizer` hook.
4. **SLO / Error-Budget Tracking, Alerting, Exporters & Operational Dashboard (`alerts_exporter_and_dashboard.go`)**:
   - `SLOTracker` computing real-time compliance ratios, remaining error budgets, and burn rates across availability and latency objectives.
   - `AlertEngine` evaluating threshold and anomaly rules (`AlertRule`) with hold durations (`ForDuration`), deduplication, cooldown suppression (`Cooldown`), and recovery notifications (`StateResolved`).
   - Bounded non-blocking `EnqueueExport` pipeline with backpressure drop counting (`ExportDropped`) and built-in `MemoryExporter`, `JSONLinesExporter`, and `HTTPWebhookExporter` (with `X-RawGo-Signature` HMAC-SHA256 signing).
   - Self-contained vanilla HTML/CSS/JS operational dashboard (`Monitor.DashboardHandler()`).

---

## Standalone Usage (`GOWORK=off`)

```go
package main

import (
	"context"
	"net/http"
	"time"

	"github.com/ericsonweah/rawgo/primitives/monitor"
)

func main() {
	mon := monitor.New(monitor.Config{
		ServiceName:            "billing-api",
		Environment:            "production",
		Sampler:                monitor.ProbabilitySampler(0.25),
		SlowOperationThreshold: 100 * time.Millisecond,
	})

	mon.Health.RegisterProbe(monitor.ProbeConfig{
		Name:        "postgres",
		Kind:        monitor.ProbeKindReadiness,
		Criticality: monitor.CriticalityRequired,
		Check: func(ctx context.Context) error {
			return nil
		},
	})

	mon.SLOs.Register(monitor.SLODefinition{
		Name:               "api_availability",
		TargetRatio:        0.999,
		LatencyThresholdMs: 250.0,
	})

	ctx := context.Background()
	_ = mon.Start(ctx)
	defer mon.Shutdown(ctx)

	mux := http.NewServeMux()
	mux.Handle("/livez", mon.Health.Handler(monitor.ProbeKindLiveness, false))
	mux.Handle("/readyz", mon.Health.Handler(monitor.ProbeKindReadiness, false))
	mux.Handle("/metrics", mon.Metrics.PrometheusHandler())
	mux.Handle("/_monitor", mon.DashboardHandler())

	handler := mon.HTTPMiddleware(monitor.HTTPMiddlewareOptions{
		SLOName: "api_availability",
	})(mux)

	_ = http.ListenAndServe(":8080", handler)
}
```

---

## RawGo MVC Integration

When using `github.com/ericsonweah/rawgo/mvc`, `app.Monitor` (`*monitor.Monitor`) and `app.MonitorExporter` (`*monitor.MemoryExporter`) are pre-configured automatically:
- **HTTP Middleware**: Mounted on `app.Router` with `SLOName: "http_availability"` and route normalization.
- **Health Endpoints**: `/livez` (liveness) and `/readyz` (readiness backed by `app.DB`, `app.Cache`, and `app.Redis`).
- **Authenticated Dashboard**: `/_monitor` protected by `security.RequireAuthMiddleware("/login")`.
- **Event Bus Bridge**: Alert transitions (`firing`, `resolved`) publish `monitor.alert.firing` / `monitor.alert.resolved` events onto `app.Events`.
- **Reusable Operations**: `"monitor.snapshot"`, `"monitor.health"`, and `"monitor.evaluate_alerts"` registered for HTTP controllers, CLI commands, and background jobs.

---

## Verification Commands

```bash
cd primitives/monitor
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -race ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -bench=. -benchmem -run=^$ ./...
```
