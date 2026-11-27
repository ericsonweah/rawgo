# Changelog — `rawgo-monitor`

## `v0.2.0` (2026-11-04)

### Added
- **Dimensional Metrics Engine (`metrics.go`)**:
  - `Counter`, `Gauge`, and `Histogram` with interpolated `P50`, `P90`, `P95`, `P99` percentiles.
  - Dimensional `Labels` with sensitive key/value redaction (`[REDACTED]`) and configurable `MaxSeriesPerMetric` / `MaxTotalSeries` cardinality overflow protection (`__overflow__="true"`).
  - OpenMetrics / Prometheus text exposition (`PrometheusText()`, `PrometheusHandler()`) and JSON `Snapshot()`.
- **APM & Distributed Tracing (`apm_and_tracing.go`)**:
  - W3C `traceparent` / `tracestate` parsing and HTTP header injection (`ParseTraceparent`, `InjectHTTPHeaders`).
  - `AlwaysSample`, `NeverSample`, `ProbabilitySampler`, and `RateLimitingSampler`.
  - `Tracer` & `Span` with bounded recent and slow span ring buffers.
  - `NormalizeRoutePath` (`:id`, `:uuid`, `:token`), `Monitor.HTTPMiddleware`, `Monitor.TrackOperation`, `Monitor.TrackJob`, and `CorrelateSlogHandler`.
- **Runtime Diagnostics, Health Probes & Native Profiling (`runtime_and_health.go`)**:
  - `RuntimeMonitor` collecting goroutines, heap/GC stats, allocation rates, and `runtime/metrics` CPU classes with bounded history.
  - `HealthManager` supporting `liveness`, `readiness`, and `startup` probes, `required` vs `degraded` criticality, per-probe timeouts, and `SanitizeDiagnosticError` URL credential stripping.
  - Opt-in `DiagnosticProfiler` (`runtime/pprof`, `runtime/trace`) with `Authorizer` protection.
- **SLOs, Alerting, Exporters & Operational Dashboard (`alerts_exporter_and_dashboard.go`)**:
  - `SLOTracker` for availability and latency objectives, error budgets, and burn rates.
  - `AlertEngine` with `ForDuration` pending state, deduplication, `Cooldown` suppression, and `StateResolved` recovery events.
  - Non-blocking `EnqueueExport` pipeline with `MemoryExporter`, `JSONLinesExporter`, and HMAC-SHA256 `HTTPWebhookExporter`.
  - Self-contained vanilla HTML/CSS/JS `DashboardHandler`.
