# Security Policy & Threat Mitigations — `rawgo-monitor` (`v0.2.0`)

`rawgo-monitor` is designed so that observability and diagnostic tooling never become a vector for secret leakage, memory exhaustion, or denial-of-service.

## 1. Automatic Sensitive Label & Attribute Redaction
- Both `metrics.Registry` and `Tracer` automatically inspect label and span attribute keys and values using `RedactLabels` / `IsSensitiveKey`.
- Any key matching `password`, `passwd`, `secret`, `token`, `api_key`, `apikey`, `authorization`, `cookie`, `set_cookie`, `private_key`, `client_secret`, `access_key`, `session_id`, or `credential` has its value replaced with `[REDACTED]`.
- Any value containing `Bearer `, `Basic `, or raw JWT header prefixes (`eyJ...`) is automatically replaced with `[REDACTED]`.

## 2. Diagnostic Error Credential Sanitization
- Health probes often return errors from database or cache drivers that embed connection URLs (e.g., `postgres://admin:supersecret@db.internal:5432/app`).
- `SanitizeDiagnosticError` strips embedded `user:password@` credentials from URLs (`postgres://[REDACTED]@db.internal:5432/app`) and redacts inline `password=...`, `secret=...`, or `token=...` parameters before storing or serializing health reports.
- Furthermore, `HealthManager.Handler(kind, verbose)` omits error detail strings when `verbose == false`, allowing public load-balancer probes to check status codes without exposing internal topology.

## 3. Metric Cardinality & Memory Bounds
- Unbounded dynamic labels (such as raw request URLs or user IDs) can exhaust process memory.
- `NormalizeRoutePath` canonicalizes numeric IDs (`:id`), UUIDs (`:uuid`), and hex tokens (`:token`) before recording HTTP metrics.
- `Registry` enforces `MaxSeriesPerMetric` (default `500`) and `MaxTotalSeries` (default `10,000`). Series exceeding the cap are routed to a single bounded `__overflow__="true"` series and counted in `monitor_cardinality_overflow_total`.
- `Tracer` retains spans in fixed-capacity ring buffers (`MaxRecentSpans`, `MaxSlowSpans`), and `Monitor` uses a bounded non-blocking export channel (`ExportQueueSize`) that drops batches under backpressure (`monitor_export_dropped_total`) rather than blocking application goroutines.

## 4. Opt-In & Authorized Runtime Profiling
- `DiagnosticProfiler` (`runtime/pprof` and `runtime/trace`) is **disabled by default** (`EnableProfiling: false`).
- When enabled, every request is checked against `ProfilerAuthorizer func(*http.Request) bool` (returning `403 Forbidden` when unauthorized) and profile collection duration is capped (`maxSeconds <= 30`).
