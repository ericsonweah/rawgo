package mvc

import (
	"context"
	"errors"
	"net/http"
	"time"

	"rawgo.local/primitives/event"
	"rawgo.local/primitives/monitor"
	"rawgo.local/primitives/security"
)

func (app *App) configureMonitorIntegration() error {
	memExp := monitor.NewMemoryExporter(64)
	isProd := app.Config.String("APP_ENV", "") == "production"

	mon := monitor.New(monitor.Config{
		ServiceName:            app.Config.String("APP_NAME", "RawGo Application"),
		Environment:            app.Config.String("APP_ENV", "development"),
		Sampler:                monitor.AlwaysSample(),
		SlowOperationThreshold: 250 * time.Millisecond,
		HealthTimeout:          2 * time.Second,
		EnableProfiling:        !isProd,
		ProfilerAuthorizer: func(r *http.Request) bool {
			p, ok := security.PrincipalFromContext(r.Context())
			return ok && p != nil && p.HasRole("admin")
		},
		CollectionInterval: 5 * time.Second,
		Exporter:           memExp,
	})

	// Register readiness probes backed by the MVC application's stateful subsystems
	if app.DB != nil {
		mon.Health.RegisterProbe(monitor.ProbeConfig{
			Name:        "store",
			Kind:        monitor.ProbeKindReadiness,
			Criticality: monitor.CriticalityRequired,
			Check:       app.DB.Ping,
		})
	}
	if app.Cache != nil {
		mon.Health.RegisterProbe(monitor.ProbeConfig{
			Name:        "cache",
			Kind:        monitor.ProbeKindReadiness,
			Criticality: monitor.CriticalityRequired,
			Check:       app.Cache.HealthCheck,
		})
	}
	if app.Redis != nil {
		mon.Health.RegisterProbe(monitor.ProbeConfig{
			Name:        "redis_engine",
			Kind:        monitor.ProbeKindReadiness,
			Criticality: monitor.CriticalityDegraded,
			Check: func(ctx context.Context) error {
				if res := app.Redis.Execute(ctx, "PING"); res.Str != "PONG" {
					return errors.New("redis engine ping failed")
				}
				return nil
			},
		})
	}

	// Register default HTTP availability SLO
	mon.SLOs.Register(monitor.SLODefinition{
		Name:               "http_availability",
		TargetRatio:        0.999,
		LatencyThresholdMs: 500.0,
	})

	// Forward alert transitions onto the MVC Event Bus and MetricsRegistry
	mon.Alerts.OnAlert(func(evt monitor.AlertEvent) {
		app.Metrics.Counter("rawgo_monitor_alerts_total").Inc()
		meta := map[string]any{
			"rule_name": evt.RuleName,
			"severity":  string(evt.Severity),
			"state":     string(evt.State),
			"value":     evt.Value,
			"summary":   evt.Summary,
		}
		_ = app.Events.Publish(context.Background(), event.Event{
			Name:     "monitor.alert." + string(evt.State),
			Source:   "monitor",
			Payload:  evt,
			Metadata: meta,
		})
	})

	app.Monitor = mon
	app.MonitorExporter = memExp

	// Register reusable MVC operations for HTTP, CLI, and background jobs
	app.RegisterOperation("monitor.snapshot", func(ctx context.Context, a *App, _ map[string]any) (any, error) {
		return a.Monitor.Snapshot(ctx), nil
	})
	app.RegisterOperation("monitor.health", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		kindStr, _ := input["kind"].(string)
		rep, _ := a.Monitor.Health.Evaluate(ctx, monitor.ProbeKind(kindStr), true)
		return rep, nil
	})
	app.RegisterOperation("monitor.evaluate_alerts", func(ctx context.Context, a *App, _ map[string]any) (any, error) {
		snap := a.Monitor.Snapshot(ctx)
		return a.Monitor.Alerts.Evaluate(snap), nil
	})

	return nil
}

// TrackMonitoredOperation executes fn inside a monitored span and records operation metrics on both
// app.Monitor and app.Metrics.
func (app *App) TrackMonitoredOperation(ctx context.Context, category, name string, fn func(context.Context) error) error {
	if app.Monitor == nil {
		return fn(ctx)
	}
	return app.Monitor.TrackOperation(ctx, category, name, fn)
}
