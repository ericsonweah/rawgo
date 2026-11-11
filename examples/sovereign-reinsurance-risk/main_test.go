package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReinsuranceRiskPipeline(t *testing.T) {
	rep, err := RunReinsuranceRiskPipeline()
	if err != nil {
		t.Fatalf("RunReinsuranceRiskPipeline failed: %v", err)
	}
	if rep.GPDExpectedShortfallMusd <= rep.GPDVaR995Musd || rep.GPDVaR995Musd <= rep.GPDThresholdMusd {
		t.Fatalf("expected ES > VaR > Threshold, got ES=%f VaR=%f Threshold=%f",
			rep.GPDExpectedShortfallMusd, rep.GPDVaR995Musd, rep.GPDThresholdMusd)
	}
	if rep.GEV100YearReturnLevelMusd <= 200.0 {
		t.Fatalf("expected 100-year GEV return level > 200M, got %f", rep.GEV100YearReturnLevelMusd)
	}
	if !rep.ShapleyInCore || rep.ShapleyEfficiencyError > 1e-6 {
		t.Fatalf("expected convex syndicate game to have Shapley allocation in the Core, got inCore=%v err=%e",
			rep.ShapleyInCore, rep.ShapleyEfficiencyError)
	}
	if rep.FCAConceptCount <= 0 || rep.FCAHasseEdgeCount <= 0 || rep.FCAImplicationCount <= 0 {
		t.Fatalf("expected non-empty FCA concept lattice, got concepts=%d edges=%d impls=%d",
			rep.FCAConceptCount, rep.FCAHasseEdgeCount, rep.FCAImplicationCount)
	}
	if rep.MinedRBACRoleCount != rep.FCAConceptCount {
		t.Fatalf("expected mined RBAC role count (%d) to match FCA concept count (%d)",
			rep.MinedRBACRoleCount, rep.FCAConceptCount)
	}
}

func TestReinsuranceRiskHTTP(t *testing.T) {
	r := NewReinsuranceRiskRouter()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/reinsurance/audit", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}
	var rep ReinsuranceRiskReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
	if rep.TreatyID != "LLOYDS-CAT-RETRO-2026-XL" || !rep.ShapleyInCore {
		t.Fatalf("unexpected report: %+v", rep)
	}

	reqDash := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	recDash := httptest.NewRecorder()
	r.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for /dashboard, got %d", recDash.Code)
	}
	if !strings.Contains(recDash.Body.String(), "LLOYDS-CAT-RETRO-2026-XL") {
		t.Fatalf("expected treaty ID in dashboard HTML")
	}
}
