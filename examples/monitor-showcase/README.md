# `examples/monitor-showcase` — Standalone `rawgo-monitor` Consumer Proof

This standalone Go module demonstrates using `github.com/ericsonweah/rawgo/primitives/monitor` (`rawgo-monitor` `v0.2.0`) directly in an ordinary Go `net/http` application **without** RawGo MVC or any sibling primitive.

## What It Demonstrates

1. **Multi-Tier Health Probes (`Required` vs `Degraded`)**:
   - `postgres_primary` (`CriticalityRequired`) + `analytics_replica` (`CriticalityDegraded`), reporting overall `StatusDegraded` while sanitizing embedded connection-string credentials.
2. **APM HTTP Instrumentation & Route Normalization**:
   - Normalizes `/api/v1/orders/1001` -> `/api/v1/orders/:id` to prevent metric cardinality explosion.
3. **SLO Error-Budget Tracking & Alerting Engine**:
   - Evaluates a 99% availability SLO (`checkout_slo`) and triggers `checkout_slo_breach` (`SeverityCritical`).
4. **Telemetry Exporter, Prometheus Exposition & Vanilla Web Dashboard**:
   - `MemoryExporter`, `PrometheusText()`, and `DashboardHandler()`.

## Verification Commands

```sh
cd examples/monitor-showcase
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -v ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go run .
```
