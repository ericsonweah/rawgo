package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestVCGSpectrumReport(t *testing.T) {
	rep, err := BuildVCGSpectrumReport()
	if err != nil {
		t.Fatalf("BuildVCGSpectrumReport failed: %v", err)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}
	// Disjoint packages {0,1} (140) + {2,3,4} (190) = 330 > 295 (all items by carrier-echo)
	if rep.CombinatorialVCG.OptimalSocialWelfare != 330.0 || !rep.CombinatorialVCG.IndividuallyRational {
		t.Fatalf("expected optimal social welfare 330.0 and individual rationality, got %+v", rep.CombinatorialVCG)
	}
	if rep.CombinatorialVCG.TotalVCGRevenue != 310.0 || rep.CombinatorialVCG.MyersonOptimalReserve != 150.0 {
		t.Fatalf("expected Clarke VCG revenue 310.0 (130 + 180) and Myerson reserve 150.0, got rev=%f res=%f",
			rep.CombinatorialVCG.TotalVCGRevenue, rep.CombinatorialVCG.MyersonOptimalReserve)
	}
	// Verify Orderbook Block VCG bridge (110 + 130 = 240)
	if rep.BlockOrderbookVCG.OptimalWelfare != 240.0 || !rep.BlockOrderbookVCG.IndividuallyRational {
		t.Fatalf("unexpected block orderbook VCG report: %+v", rep.BlockOrderbookVCG)
	}
	// Verify Shapley Core stability and Blossom perfect matching
	if !rep.CoalitionShapley.ShapleyInCore || !rep.DuplexBlossomMatching.IsPerfect {
		t.Fatalf("expected Shapley in Core and perfect Blossom matching")
	}
	// Verify Stratosphere v0.7 SortableBoard Kanban movement (both items moved to "cleared" lane)
	if len(rep.KanbanLanes[0].Items) != 0 || len(rep.KanbanLanes[1].Items) != 2 || !rep.A11yAudit.Passed {
		t.Fatalf("expected 2 items in cleared Kanban lane and passed A11y audit")
	}
}

func TestVCGSpectrumHTTPServer(t *testing.T) {
	srv := NewServer()

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on /healthz, got %d", w.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/vcg-spectrum/report", nil)
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/v1/vcg-spectrum/report, got %d", w.Code)
	}
	var rep VCGSpectrumReport
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal report failed: %v", err)
	}
	if rep.Status != "VERIFIED_COMBINATORIAL_VCG_AND_CLARKE_PIVOT_OK" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	req = httptest.NewRequest(http.MethodGet, "/", nil)
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Sovereign Combinatorial VCG") {
		t.Fatalf("expected HTML dashboard on /, got code=%d", w.Code)
	}
}
