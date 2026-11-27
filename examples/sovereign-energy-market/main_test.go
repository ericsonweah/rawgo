package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEnergyMarketReport(t *testing.T) {
	rep, err := BuildEnergyMarketReport()
	if err != nil {
		t.Fatalf("BuildEnergyMarketReport failed: %v", err)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}
	// Hydro {0,1} (180) + Wind {2,3,4} (240) = 420 > 380 ({1,2}+{0,3,4}) > 370 (all items)
	// Without Hydro: max is {1,2}+{0,3,4} = 195 + 185 = 380 -> Hydro pays 380 - 240 = 140
	// Without Wind: max is {1,2}+{0,3,4} = 195 + 185 = 380 -> Wind pays 380 - 180 = 200
	// Total Clarke VCG revenue = 140 + 200 = 340
	if rep.DayAheadVCG.OptimalSocialWelfare != 420.0 || rep.DayAheadVCG.TotalVCGRevenue != 340.0 || !rep.DayAheadVCG.IndividuallyRational {
		t.Fatalf("expected welfare 420.0, Clarke revenue 340.0, and IR=true, got %+v", rep.DayAheadVCG)
	}
	if rep.CarbonBlockVCG.OptimalWelfare != 210.0 || !rep.CarbonBlockVCG.IndividuallyRational {
		t.Fatalf("expected carbon block welfare 210.0 (95+115), got %+v", rep.CarbonBlockVCG)
	}
	if !rep.HVDCShapley.ShapleyInCore || rep.SubstationErlangC.Utilization != 0.75 || rep.ISOClosedMVA.BottleneckIndex != 1 {
		t.Fatalf("unexpected Shapley/Queueing metrics: shapley=%+v mmc=%+v mva=%+v", rep.HVDCShapley, rep.SubstationErlangC, rep.ISOClosedMVA)
	}
	if len(rep.KanbanLanes[1].Items) != 2 || !rep.A11yAudit.Passed {
		t.Fatalf("expected 2 dispatched items in Kanban lane and passed A11y audit")
	}
}

func TestEnergyMarketHTTPServer(t *testing.T) {
	srv := NewServer()

	req := httptest.NewRequest(http.MethodGet, "/api/energy-market/audit", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/energy-market/audit, got %d: %s", rec.Code, rec.Body.String())
	}
	var rep EnergyMarketReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
	if rep.Status != "TRANSACTIVE_ENERGY_VCG_SHAPLEY_MVA_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqHTML := httptest.NewRequest(http.MethodGet, "/", nil)
	recHTML := httptest.NewRecorder()
	srv.ServeHTTP(recHTML, reqHTML)
	if recHTML.Code != http.StatusOK || !strings.Contains(recHTML.Body.String(), "<svg") {
		t.Fatalf("expected HTML dashboard with SVG sparkline, got code=%d", recHTML.Code)
	}
}
