package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSystemicContagionPipeline(t *testing.T) {
	rep, err := RunSystemicContagionAudit()
	if err != nil {
		t.Fatalf("RunSystemicContagionAudit failed: %v", err)
	}
	if rep.CopulaFit.Summary.KendallsTau < 0.90 {
		t.Fatalf("expected strong rank correlation tau >= 0.90, got %.4f", rep.CopulaFit.Summary.KendallsTau)
	}
	if rep.CopulaFit.Gumbel.UpperTailDependence <= 0.70 {
		t.Fatalf("expected Gumbel upper tail dependence > 0.70, got %.4f", rep.CopulaFit.Gumbel.UpperTailDependence)
	}
	if rep.CopulaFit.Gumbel.TailRiskAmplifier <= 5.0 {
		t.Fatalf("expected tail risk amplifier > 5x over independence, got %.2f", rep.CopulaFit.Gumbel.TailRiskAmplifier)
	}
	if rep.JointSLATelemetry.RiskAmplification <= 5.0 {
		t.Fatalf("expected monitor joint SLA amplification > 5x, got %.2f", rep.JointSLATelemetry.RiskAmplification)
	}
	if !rep.InterbankTreeDecomp.ValidRunningIntersection || rep.InterbankTreeDecomp.Width > 2 {
		t.Fatalf("expected valid tree decomposition of width <= 2, got width=%d valid=%v",
			rep.InterbankTreeDecomp.Width, rep.InterbankTreeDecomp.ValidRunningIntersection)
	}
	if !rep.FirewallRingFence.IsIndependent || rep.FirewallRingFence.TotalWeight < 400.0 {
		t.Fatalf("expected independent firewall ring-fence with weight >= 400B, got %.2f (indep=%v)",
			rep.FirewallRingFence.TotalWeight, rep.FirewallRingFence.IsIndependent)
	}
	if rep.MoralElimination.InducedTreewidth != 2 {
		t.Fatalf("expected moralized elimination treewidth 2, got %d", rep.MoralElimination.InducedTreewidth)
	}
	if rep.MarginCallEVT.ExpectedShortfall <= rep.MarginCallEVT.VaR {
		t.Fatalf("expected ES (%.2f) > VaR (%.2f)", rep.MarginCallEVT.ExpectedShortfall, rep.MarginCallEVT.VaR)
	}
}

func TestSystemicContagionHTTP(t *testing.T) {
	r := BuildRouter()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/contagion/audit", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from JSON endpoint, got %d", w.Code)
	}
	var rep SystemicContagionReport
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
	if rep.Status != "MACROPRUDENTIAL_CONTAGION_RINGFENCE_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqHTML := httptest.NewRequest(http.MethodGet, "/", nil)
	wHTML := httptest.NewRecorder()
	r.ServeHTTP(wHTML, reqHTML)
	if wHTML.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from HTML dashboard, got %d", wHTML.Code)
	}
	body := wHTML.Body.String()
	if !strings.Contains(body, "Sovereign Systemic Contagion") || !strings.Contains(body, "BIS-FSB-CONTAGION-CORE-2026") {
		t.Fatalf("HTML dashboard missing expected content")
	}
}
