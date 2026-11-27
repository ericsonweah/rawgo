package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildCYKPCFGReport(t *testing.T) {
	rep, err := BuildCYKPCFGReport()
	if err != nil {
		t.Fatalf("BuildCYKPCFGReport error: %v", err)
	}
	if rep.Platform != "sovereign-cyk-pcfg" {
		t.Fatalf("unexpected platform: %s", rep.Platform)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}

	// 1. CYK PCFG CNF + Viterbi + Inside-Outside Certificates
	if !rep.TelemetryCYKParse.Recognized || rep.TelemetryCYKParse.ParseTreeCount != 2 {
		t.Fatalf("expected recognized ambiguous sentence with 2 trees, got %+v", rep.TelemetryCYKParse)
	}
	if !rep.TelemetryCYKParse.ViterbiLeqInsideVerified || !rep.TelemetryCYKParse.InsideMatchesTreeSumVerified || !rep.TelemetryCYKParse.OutsideSpanInvariantVerified {
		t.Fatalf("expected all CYK probability semiring invariants verified, got %+v", rep.TelemetryCYKParse)
	}

	// 2. HTML Template CYK Bridge, Earley Cross-Check & Ukkonen Suffix Tree
	if !rep.HTMLTemplateCYKBridge.Recognized || !rep.HTMLTemplateCYKBridge.ViterbiLeqInsideVerified || !rep.HTMLTemplateCYKBridge.OutsideSpanInvariantVerified {
		t.Fatalf("expected HTML CYK template bridge verified, got %+v", rep.HTMLTemplateCYKBridge)
	}
	if rep.EarleyForestCrossCheck.ParseTreeCount != rep.TelemetryCYKParse.ParseTreeCount {
		t.Fatalf("expected Earley tree count (%d) to match CYK tree count (%d)", rep.EarleyForestCrossCheck.ParseTreeCount, rep.TelemetryCYKParse.ParseTreeCount)
	}
	if rep.DistinctTreeSubstrings < 20 {
		t.Fatalf("expected non-trivial Ukkonen substring count on bracketed Viterbi tree, got %d", rep.DistinctTreeSubstrings)
	}

	// 3. Exosphere v0.8 & Stratosphere v0.7
	if rep.HistoryActiveSemiring != "INSIDE_OUTSIDE_MARGINAL" || !rep.HistoryCanUndo || !rep.HistoryCanRedo {
		t.Fatalf("unexpected LiveHistory state: semiring=%s undo=%v redo=%v", rep.HistoryActiveSemiring, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ViewTransitionAttr, "cyk-triangular-chart-canvas") {
		t.Fatalf("missing view transition attr: %s", rep.ViewTransitionAttr)
	}
	if !strings.Contains(rep.IntersectAttr, "inspect_inside_outside_span_posteriors") {
		t.Fatalf("missing intersect attr: %s", rep.IntersectAttr)
	}
	if rep.DataGridView.TotalAll != 4 || !strings.Contains(rep.SparklineSVG, "<svg") {
		t.Fatalf("expected 4 datagrid rows and valid SVG sparkline")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestCYKPCFGHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-cyk-pcfg") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqAudit := httptest.NewRequest(http.MethodGet, "/api/cyk-pcfg/audit", nil)
	recAudit := httptest.NewRecorder()
	srv.ServeHTTP(recAudit, reqAudit)
	if recAudit.Code != http.StatusOK {
		t.Fatalf("audit endpoint failed: code=%d", recAudit.Code)
	}
	var rep CYKPCFGReport
	if err := json.Unmarshal(recAudit.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON audit report: %v", err)
	}
	if rep.Status != "CYK_CNF_VITERBI_INSIDE_OUTSIDE_HTML_EARLEY_EXOSPHERE_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqIndex := httptest.NewRequest(http.MethodGet, "/", nil)
	recIndex := httptest.NewRecorder()
	srv.ServeHTTP(recIndex, reqIndex)
	if recIndex.Code != http.StatusOK || !strings.Contains(recIndex.Body.String(), "<svg") {
		t.Fatalf("index HTML failed: code=%d", recIndex.Code)
	}
}
