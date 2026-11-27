package main

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/monitor"
)

func TestRunShowcase(t *testing.T) {
	rep, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if rep.HealthStatus != monitor.StatusDegraded {
		t.Fatalf("expected StatusDegraded (required primary healthy + optional replica degraded), got %s", rep.HealthStatus)
	}
	if rep.TotalHTTPRequests != 3 || !rep.NormalizedRouteFound || rep.ActiveAlertCount < 1 {
		t.Fatalf("unexpected showcase report: %+v", rep)
	}
	if rep.ExportedBatchCount < 1 || !rep.PrometheusRendered || !rep.DashboardRendered {
		t.Fatalf("expected exported batches, prometheus output, and dashboard HTML: %+v", rep)
	}
}
