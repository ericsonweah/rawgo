package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/monitor"
)

// ShowcaseReport summarizes the standalone rawgo-monitor workflows demonstrated by this showcase.
type ShowcaseReport struct {
	Service              string                `json:"service"`
	HealthStatus         monitor.HealthStatus  `json:"health_status"`
	TotalHTTPRequests    float64               `json:"total_http_requests"`
	NormalizedRouteFound bool                  `json:"normalized_route_found"`
	SLOCurrentRatio      float64               `json:"slo_current_ratio"`
	ActiveAlertCount     int                   `json:"active_alert_count"`
	ExportedBatchCount   int                   `json:"exported_batch_count"`
	PrometheusRendered   bool                  `json:"prometheus_rendered"`
	DashboardRendered    bool                  `json:"dashboard_rendered"`
}

func runShowcase() (ShowcaseReport, error) {
	ctx := context.Background()
	memExporter := monitor.NewMemoryExporter(16)

	mon := monitor.New(monitor.Config{
		ServiceName:            "checkout-service",
		Environment:            "production",
		Sampler:                monitor.AlwaysSample(),
		SlowOperationThreshold: 5 * time.Millisecond,
		CollectionInterval:     50 * time.Millisecond,
		Exporter:               memExporter,
	})

	// 1. Register multi-tier health probes (Required database + Degraded optional analytics cache)
	mon.Health.RegisterProbe(monitor.ProbeConfig{
		Name:        "postgres_primary",
		Kind:        monitor.ProbeKindReadiness,
		Criticality: monitor.CriticalityRequired,
		Check: func(_ context.Context) error {
			return nil
		},
	})
	mon.Health.RegisterProbe(monitor.ProbeConfig{
		Name:        "analytics_replica",
		Kind:        monitor.ProbeKindReadiness,
		Criticality: monitor.CriticalityDegraded,
		Check: func(_ context.Context) error {
			return fmt.Errorf("replica lag 4.2s on postgres://analytics:secretpass@10.0.1.9:5432")
		},
	})

	// 2. Register Service-Level Objective (99% availability under 250ms)
	mon.SLOs.Register(monitor.SLODefinition{
		Name:               "checkout_slo",
		TargetRatio:        0.99,
		LatencyThresholdMs: 250.0,
	})

	// 3. Register an AlertRule that fires immediately when SLO is breached
	mon.Alerts.RegisterRule(monitor.AlertRule{
		Name:     "checkout_slo_breach",
		Severity: monitor.SeverityCritical,
		Cooldown: time.Minute,
		Condition: func(snap monitor.MonitorSnapshot) (bool, float64, string) {
			for _, slo := range snap.SLOs {
				if slo.Name == "checkout_slo" && slo.Breached {
					return true, slo.CurrentSLI, "checkout SLO breached below 99%"
				}
			}
			return false, 1.0, "checkout SLO healthy"
		},
	})

	if err := mon.Start(ctx); err != nil {
		return ShowcaseReport{}, err
	}
	defer func() { _ = mon.Shutdown(ctx) }()

	// 4. Instrument an HTTP handler with APM middleware
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/orders/", func(w http.ResponseWriter, r *http.Request) {
		_ = mon.TrackOperation(r.Context(), "db", "select_order", func(_ context.Context) error {
			return nil
		})
		if strings.HasSuffix(r.URL.Path, "/error") {
			http.Error(w, "upstream failure", http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"confirmed"}`))
	})
	instrumented := mon.HTTPMiddleware(monitor.HTTPMiddlewareOptions{SLOName: "checkout_slo"})(mux)

	for _, p := range []string{"/api/v1/orders/1001", "/api/v1/orders/1002", "/api/v1/orders/1003/error"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		rec := httptest.NewRecorder()
		instrumented.ServeHTTP(rec, req)
	}

	// 5. Instrument a background job
	_ = mon.TrackJob(ctx, "receipts", "email_receipt", func(_ context.Context) error {
		return nil
	})

	// Evaluate snapshot, alerts, and export
	snap := mon.Snapshot(ctx)
	mon.Alerts.Evaluate(snap)
	mon.EnqueueExport(monitor.TelemetryBatch{
		Service:   mon.ServiceName,
		Timestamp: snap.Timestamp,
		Snapshot:  snap,
	})
	if err := mon.FlushExports(ctx); err != nil {
		return ShowcaseReport{}, err
	}

	promText := mon.Metrics.PrometheusText()
	dashRec := httptest.NewRecorder()
	mon.DashboardHandler().ServeHTTP(dashRec, httptest.NewRequest(http.MethodGet, "/monitor", nil))

	sloStatus, _ := mon.SLOs.Status("checkout_slo")

	return ShowcaseReport{
		Service:              mon.ServiceName,
		HealthStatus:         snap.Health.Status,
		TotalHTTPRequests:    snap.Metrics.Counters["http_requests_total"],
		NormalizedRouteFound: strings.Contains(promText, `route="/api/v1/orders/:id"`),
		SLOCurrentRatio:      sloStatus.CurrentSLI,
		ActiveAlertCount:     len(mon.Alerts.ActiveAlerts()),
		ExportedBatchCount:   len(memExporter.Batches()),
		PrometheusRendered:   strings.Contains(promText, "# TYPE http_requests_total counter"),
		DashboardRendered:    dashRec.Code == http.StatusOK && strings.Contains(dashRec.Body.String(), "checkout-service"),
	}, nil
}

func main() {
	rep, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "monitor-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
