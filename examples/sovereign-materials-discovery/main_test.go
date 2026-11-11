package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMaterialsDiscoveryPipeline(t *testing.T) {
	rep, err := RunMaterialsDiscoveryPipeline()
	if err != nil {
		t.Fatalf("RunMaterialsDiscoveryPipeline failed: %v", err)
	}
	if len(rep.BayesOptRecommendedPoint) != 2 || rep.BayesOptUCBScore <= rep.GPBestObservedConductivity {
		t.Fatalf("unexpected GP BayesOpt recommendation: %+v", rep)
	}
	if rep.TuckerHOSVDCompressionRatio <= 1.5 || rep.TuckerHOSVDRelativeError > 1e-3 {
		t.Fatalf("expected high compression and low relative error for rank-2 HOSVD, got ratio=%f err=%f",
			rep.TuckerHOSVDCompressionRatio, rep.TuckerHOSVDRelativeError)
	}
	if !rep.KilnAutomatonSafeReachable || !rep.WorkflowSLAChainFeasible {
		t.Fatalf("expected Alur-Dill kiln timed automaton and workflow SLA chain to be reachable/feasible")
	}
}

func TestMaterialsDiscoveryHTTP(t *testing.T) {
	r := NewMaterialsDiscoveryRouter()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/materials/campaign", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}
	var rep MaterialsDiscoveryReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
	if rep.CampaignID != "SOLID-STATE-LLZO-2026" || !rep.KilnAutomatonSafeReachable {
		t.Fatalf("unexpected campaign report: %+v", rep)
	}

	reqDash := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	recDash := httptest.NewRecorder()
	r.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for /dashboard, got %d", recDash.Code)
	}
	if !strings.Contains(recDash.Body.String(), "SOLID-STATE-LLZO-2026") {
		t.Fatalf("expected campaign ID in dashboard HTML")
	}
}
