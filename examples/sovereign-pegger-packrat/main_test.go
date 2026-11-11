package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildPeggerPackratReport(t *testing.T) {
	rep, err := BuildPeggerPackratReport()
	if err != nil {
		t.Fatalf("BuildPeggerPackratReport failed: %v", err)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}
	if !rep.PackratPEGNonCFG.Matched || !rep.PackratPEGNonCFG.FullInputMatched || rep.PackratPEGNonCFG.ConsumedBytes != 9 {
		t.Fatalf("unexpected Packrat PEG parse result: %+v", rep.PackratPEGNonCFG)
	}
	if !rep.PackratPEGNonCFG.LinearBoundVerified || !rep.PackratPEGNonCFG.UnambiguousChoiceProof {
		t.Fatalf("expected Packrat linear bound and unambiguous choice proofs: %+v", rep.PackratPEGNonCFG)
	}
	if !rep.AnalyzerPackratBridge.Matched || rep.AnalyzerPackratBridge.ConsumedBytes != 9 || !rep.AnalyzerPackratBridge.LinearBoundVerified {
		t.Fatalf("unexpected Analyzer Packrat bridge result: %+v", rep.AnalyzerPackratBridge)
	}
	if !rep.EarleyCFGContrast.Recognized || !rep.EarleyCFGContrast.Ambiguous || rep.EarleyCFGContrast.ParseTreeCount != 2 || !rep.EarleyCFGContrast.TreeYieldsVerified {
		t.Fatalf("expected 2 ambiguous Earley parse trees, got %+v", rep.EarleyCFGContrast)
	}
	if rep.LongestRepeatedSubstring != "aaabbbccc" || rep.PalindromicEertree.DistinctPalindromes != 7 {
		t.Fatalf("unexpected Ukkonen LRS %q or Eertree %+v", rep.LongestRepeatedSubstring, rep.PalindromicEertree)
	}
	if !strings.Contains(rep.HeatmapSVG, `role="img"`) || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.ShortcutAttr, `aria-keyshortcuts="Alt+P"`) {
		t.Fatalf("expected Thermosphere v0.9 heatmap, split pane, and shortcut attributes")
	}
	if !rep.A11yAudit.Passed {
		t.Fatalf("expected WCAG AA audit pass, got violations: %+v", rep.A11yAudit.Violations)
	}
}

func TestPeggerPackratHTTPServer(t *testing.T) {
	srv := NewServer()

	req := httptest.NewRequest(http.MethodGet, "/api/pegger-packrat/audit", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}
	var decoded PeggerPackratReport
	if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
	if decoded.Status != "PACKRAT_PEG_ANALYZER_EARLEY_UKKONEN_THERMOSPHERE_V9_VERIFIED" {
		t.Fatalf("unexpected status: %s", decoded.Status)
	}

	reqRoot := httptest.NewRequest(http.MethodGet, "/", nil)
	recRoot := httptest.NewRecorder()
	srv.ServeHTTP(recRoot, reqRoot)
	if recRoot.Code != http.StatusOK || !strings.Contains(recRoot.Body.String(), "Packrat PEG") {
		t.Fatalf("unexpected root HTML response: %d", recRoot.Code)
	}
}
