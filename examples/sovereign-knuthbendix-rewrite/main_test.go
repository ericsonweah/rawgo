package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildKnuthBendixRewriteReport(t *testing.T) {
	rep, err := BuildKnuthBendixRewriteReport()
	if err != nil {
		t.Fatalf("BuildKnuthBendixRewriteReport failed: %v", err)
	}
	if rep.Platform != "sovereign-knuthbendix-rewrite" || rep.FlagshipNumber != 105 || rep.PrimitivesCount != 7 {
		t.Fatalf("unexpected flagship metadata: %+v", rep)
	}
	if rep.GroupTheoryCompletion.CompletedRuleCount != 10 || !rep.GroupTheoryCompletion.TerminationOrderingVerified || !rep.GroupTheoryCompletion.LocalConfluenceNewmanVerified || !rep.GroupTheoryCompletion.InterreducedCanonicalVerified || !rep.GroupTheoryCompletion.WordQueriesVerified {
		t.Fatalf("Knuth-Bendix completion certificates failed: %+v", rep.GroupTheoryCompletion)
	}
	if !rep.EGraphBridgeExactMatch {
		t.Fatalf("expected egraph.CompleteEquationalRulesKB bridge exact rule-count & confluence match")
	}
	if !rep.NormalFormKripkeCTL.AllPropertiesHold || !rep.PrecedenceGuardCDCL.Satisfiable {
		t.Fatalf("Kripke CTL or CDCL guard failed")
	}
	if !strings.Contains(rep.HeatmapSVG, `role="img"`) || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.ShortcutAttr, `aria-keyshortcuts="Alt+R"`) {
		t.Fatalf("expected Thermosphere v0.9 heatmap, split pane, and Alt+R shortcut attributes")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestKnuthBendixRewriteHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-knuthbendix-rewrite") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqDash := httptest.NewRequest(http.MethodGet, "/", nil)
	recDash := httptest.NewRecorder()
	srv.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), "<svg") {
		t.Fatalf("unexpected dashboard response (%d): %s", recDash.Code, recDash.Body.String())
	}

	reqAPI := httptest.NewRequest(http.MethodGet, "/api/knuthbendix/audit", nil)
	recAPI := httptest.NewRecorder()
	srv.ServeHTTP(recAPI, reqAPI)
	if recAPI.Code != http.StatusOK {
		t.Fatalf("expected 200 from /api/knuthbendix/audit, got %d", recAPI.Code)
	}
	var payload KnuthBendixRewriteReport
	if err := json.Unmarshal(recAPI.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode JSON audit payload: %v", err)
	}
	if payload.Status != "KNUTHBENDIX_LPO_NEWMAN_EGRAPH_KRIPKE_CDCL_THERMOSPHERE_VERIFIED" {
		t.Fatalf("unexpected JSON audit status: %s", payload.Status)
	}
}
