package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildSinkhornTransportReport(t *testing.T) {
	rep, err := BuildSinkhornTransportReport()
	if err != nil {
		t.Fatalf("BuildSinkhornTransportReport failed: %v", err)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives composed, got %d", rep.PrimitivesCount)
	}
	if !rep.EntropicSinkhornOT.RowColMarginalsVerified || !rep.EntropicSinkhornOT.StrongDualityGapVerified || !rep.EntropicSinkhornOT.BarycenterNormalizedVerified {
		t.Fatalf("expected Sinkhorn marginals, strong duality, and barycenter verified: %+v", rep.EntropicSinkhornOT)
	}
	if math.Abs(rep.EntropicSinkhornOT.SharpTransportCost-rep.InfoGeoSinkhornBridge.SharpTransportCost) > 1e-6 {
		t.Fatalf("expected Sinkhorn and InfoGeo bridge parity: %.6f vs %.6f", rep.EntropicSinkhornOT.SharpTransportCost, rep.InfoGeoSinkhornBridge.SharpTransportCost)
	}
	exactLP := float64(rep.DiscreteMinCostFlowCheck.MinCost) / 100.0
	if rep.EntropicSinkhornOT.SharpTransportCost+1e-9 < exactLP {
		t.Fatalf("expected entropic sharp transport cost %.6f >= exact LP min-cost %.6f", rep.EntropicSinkhornOT.SharpTransportCost, exactLP)
	}
	if rep.JointMarginalsCopulaFit.Summary.KendallsTau <= 0.8 {
		t.Fatalf("expected positive Kendall's tau > 0.8, got %f", rep.JointMarginalsCopulaFit.Summary.KendallsTau)
	}
	if !strings.Contains(rep.HeatmapSVG, `data-live-chart="heatmap"`) || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) {
		t.Fatalf("expected Thermosphere v0.9 heatmap and split-pane markup")
	}
	if !rep.A11yAudit.Passed || rep.A11yAudit.Score < 100 {
		t.Fatalf("expected WCAG 2.2 AA pass, got %+v", rep.A11yAudit)
	}
}

func TestSinkhornTransportHTTPServer(t *testing.T) {
	srv := httptest.NewServer(NewServer())
	defer srv.Close()

	res, err := http.Get(srv.URL + "/api/sinkhorn-transport/audit")
	if err != nil {
		t.Fatalf("GET /api/sinkhorn-transport/audit: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", res.StatusCode)
	}
	var decoded SinkhornTransportReport
	if err := json.NewDecoder(res.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode JSON: %v", err)
	}
	if decoded.Status != "SINKHORN_OT_BARYCENTER_MINCOSTFLOW_COPULA_THERMOSPHERE_V9_VERIFIED" {
		t.Fatalf("unexpected status: %q", decoded.Status)
	}
}
