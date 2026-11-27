package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildFrankWolfeSparseReport(t *testing.T) {
	rep, err := BuildFrankWolfeSparseReport()
	if err != nil {
		t.Fatalf("BuildFrankWolfeSparseReport failed: %v", err)
	}
	if rep.Platform != "sovereign-frankwolfe-sparse" || rep.FlagshipNumber != 96 || rep.PrimitivesCount != 7 {
		t.Fatalf("unexpected flagship metadata: %+v", rep)
	}
	if !rep.AwayStepSimplexFW.DomainFeasibilityVerified || !rep.AwayStepSimplexFW.LinearOracleExactnessVerified || !rep.AwayStepSimplexFW.JaggiDualityGapVerified || rep.AwayStepSimplexFW.FrankWolfeGap > 1e-7 {
		t.Fatalf("expected Frank-Wolfe feasibility, exact LMO, and Jaggi gap <= 1e-7: %+v", rep.AwayStepSimplexFW)
	}
	if !rep.BridgeJaggiGapVerified || !rep.ADMMLassoCrossCheck.SubdifferentialKKTVerified || !rep.RPCACovarianceCleanse.StrongDualityCertificateVerified {
		t.Fatalf("companion Opt / ADMM / RPCA checks failed")
	}
	if !strings.Contains(rep.HeatmapSVG, `role="img"`) || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.ShortcutAttr, `aria-keyshortcuts="Alt+F"`) {
		t.Fatalf("expected Thermosphere v0.9 heatmap, split pane, and shortcut attributes")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestFrankWolfeSparseHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-frankwolfe-sparse") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqDash := httptest.NewRequest(http.MethodGet, "/", nil)
	recDash := httptest.NewRecorder()
	srv.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), "<svg") {
		t.Fatalf("unexpected dashboard response (%d): %s", recDash.Code, recDash.Body.String())
	}

	reqAPI := httptest.NewRequest(http.MethodGet, "/api/frankwolfe/audit", nil)
	recAPI := httptest.NewRecorder()
	srv.ServeHTTP(recAPI, reqAPI)
	if recAPI.Code != http.StatusOK {
		t.Fatalf("expected 200 from /api/frankwolfe/audit, got %d", recAPI.Code)
	}
	var payload FrankWolfeSparseReport
	if err := json.Unmarshal(recAPI.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode JSON audit payload: %v", err)
	}
	if payload.Status != "FRANKWOLFE_AWAY_STEP_JAGGI_ADMM_RPCA_THERMOSPHERE_VERIFIED" {
		t.Fatalf("unexpected JSON audit status: %s", payload.Status)
	}
}
