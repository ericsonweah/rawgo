package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildTarjanConnectivityReport(t *testing.T) {
	rep, err := BuildTarjanConnectivityReport()
	if err != nil {
		t.Fatalf("BuildTarjanConnectivityReport failed: %v", err)
	}
	if rep.Platform != "sovereign-tarjan-connectivity" || rep.FlagshipNumber != 99 || rep.PrimitivesCount != 7 {
		t.Fatalf("unexpected flagship metadata: %+v", rep)
	}
	if !rep.TarjanAnalysis.GabowSCCEquivalenceVerified || !rep.TarjanAnalysis.CondensationDAGVerified || !rep.TarjanAnalysis.ArticulationDeletionVerified || !rep.TarjanAnalysis.BridgeDeletionVerified {
		t.Fatalf("expected Tarjan SCC/Condensation/Articulation/Bridge certificates: %+v", rep.TarjanAnalysis)
	}
	if rep.TarjanAnalysis.TwoSAT == nil || !rep.TarjanAnalysis.TwoSAT.Satisfiable || !rep.TarjanAnalysis.TwoSAT.ClausesVerified {
		t.Fatalf("expected satisfied 2-SAT implication assignment: %+v", rep.TarjanAnalysis.TwoSAT)
	}
	if !rep.BridgeSCCMatchOK || !rep.DominatorSSACrossCheck.DominatorTreeCrossVerified || !rep.DominatorSSACrossCheck.SSAPhiPlacementMinimalVerified || !rep.CDCLGeneralSATCheck.Satisfiable {
		t.Fatalf("companion Graph / Dominator SSA / CDCL checks failed")
	}
	if !strings.Contains(rep.HeatmapSVG, `role="img"`) || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.ShortcutAttr, `aria-keyshortcuts="Alt+T"`) {
		t.Fatalf("expected Thermosphere v0.9 heatmap, split pane, and shortcut attributes")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestTarjanConnectivityHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-tarjan-connectivity") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqDash := httptest.NewRequest(http.MethodGet, "/", nil)
	recDash := httptest.NewRecorder()
	srv.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), "<svg") {
		t.Fatalf("unexpected dashboard response (%d): %s", recDash.Code, recDash.Body.String())
	}

	reqAPI := httptest.NewRequest(http.MethodGet, "/api/tarjan/audit", nil)
	recAPI := httptest.NewRecorder()
	srv.ServeHTTP(recAPI, reqAPI)
	if recAPI.Code != http.StatusOK {
		t.Fatalf("expected 200 from /api/tarjan/audit, got %d", recAPI.Code)
	}
	var payload TarjanConnectivityReport
	if err := json.Unmarshal(recAPI.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode JSON audit payload: %v", err)
	}
	if payload.Status != "TARJAN_SCC_BLOCKCUT_2SAT_DOMINATOR_CDCL_THERMOSPHERE_VERIFIED" {
		t.Fatalf("unexpected JSON audit status: %s", payload.Status)
	}
}
