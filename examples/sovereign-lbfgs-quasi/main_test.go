package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildLBFGSQuasiReport(t *testing.T) {
	rep, err := BuildLBFGSQuasiReport()
	if err != nil {
		t.Fatalf("BuildLBFGSQuasiReport failed: %v", err)
	}
	if rep.Platform != "sovereign-lbfgs-quasi" || rep.FlagshipNumber != 100 || rep.PrimitivesCount != 7 {
		t.Fatalf("unexpected Centennial flagship metadata: %+v", rep)
	}
	if rep.Milestone != "100_SOVEREIGN_FLAGSHIP_APPLICATIONS_CENTENNIAL_MILESTONE" {
		t.Fatalf("unexpected milestone tag: %s", rep.Milestone)
	}
	if !rep.UnconstrainedLBFGS.Converged || !rep.UnconstrainedLBFGS.SecantCurvatureVerified || !rep.UnconstrainedLBFGS.StrongWolfeVerified || !rep.UnconstrainedLBFGS.KKTStationarityVerified || rep.UnconstrainedLBFGS.FinalObjective > 1e-13 {
		t.Fatalf("unconstrained L-BFGS certificates failed: %+v", rep.UnconstrainedLBFGS)
	}
	if !rep.BoxConstrainedLBFGSB.Converged || !rep.BoxConstrainedLBFGSB.BoxFeasibilityVerified || !rep.BoxConstrainedLBFGSB.KKTStationarityVerified || rep.BoxConstrainedLBFGSB.ActiveUpperBoundsCount == 0 {
		t.Fatalf("box-constrained L-BFGS-B certificates failed: %+v", rep.BoxConstrainedLBFGSB)
	}
	if !rep.OptBridgeStationaryOK {
		t.Fatalf("expected opt.MinimizeChainedRosenbrockLBFGS bridge stationarity check to pass")
	}
	if !rep.SimplexFrankWolfe.DomainFeasibilityVerified || !rep.SimplexFrankWolfe.JaggiDualityGapVerified || !rep.SimplexFrankWolfe.LinearOracleExactnessVerified {
		t.Fatalf("simplex Frank-Wolfe failed: %+v", rep.SimplexFrankWolfe)
	}
	if !rep.NystromSurrogateKRR.LOOCVShortcutIdentityVerified || !rep.NystromSurrogateKRR.LeverageSumMatchesEffDim {
		t.Fatalf("Nyström KRR surrogate failed: %+v", rep.NystromSurrogateKRR)
	}
	if !strings.Contains(rep.HeatmapSVG, `role="img"`) || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.ShortcutAttr, `aria-keyshortcuts="Alt+L"`) {
		t.Fatalf("expected Thermosphere v0.9 heatmap, split pane, and Alt+L shortcut attributes")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestLBFGSQuasiHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "100_SOVEREIGN_FLAGSHIP_APPLICATIONS_CENTENNIAL_MILESTONE") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqDash := httptest.NewRequest(http.MethodGet, "/", nil)
	recDash := httptest.NewRecorder()
	srv.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), "<svg") {
		t.Fatalf("unexpected dashboard response (%d): %s", recDash.Code, recDash.Body.String())
	}

	reqAPI := httptest.NewRequest(http.MethodGet, "/api/lbfgs/audit", nil)
	recAPI := httptest.NewRecorder()
	srv.ServeHTTP(recAPI, reqAPI)
	if recAPI.Code != http.StatusOK {
		t.Fatalf("expected 200 from /api/lbfgs/audit, got %d", recAPI.Code)
	}
	var payload LBFGSQuasiReport
	if err := json.Unmarshal(recAPI.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode JSON audit payload: %v", err)
	}
	if payload.Status != "CENTENNIAL_100_LBFGS_STRONG_WOLFE_FRANKWOLFE_NYSTROM_THERMOSPHERE_VERIFIED" {
		t.Fatalf("unexpected JSON audit status: %s", payload.Status)
	}
}
