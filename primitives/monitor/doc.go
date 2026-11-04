// Package monitor provides RawGo's zero-dependency, self-contained application
// performance monitoring (APM), dimensional metrics, distributed tracing,
// runtime/resource telemetry, multi-tier health diagnostics, SLO & alerting engine,
// safe on-demand profiling, telemetry export, and optional vanilla web dashboard
// primitive (`rawgo-monitor`).
//
// Importing this package never starts background goroutines, opens network sockets,
// or registers global HTTP handlers. All background collection, alert evaluation,
// and telemetry export workers start explicitly via `Monitor.Start(ctx)` and
// terminate deterministically via `Monitor.Shutdown(ctx)`.
package monitor
