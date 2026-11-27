package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildChowLiuTreeReport(t *testing.T) {
	rep, err := BuildChowLiuTreeReport()
	if err != nil {
		t.Fatalf("BuildChowLiuTreeReport failed: %v", err)
	}
	if rep.FlagshipNumber != 113 || rep.PrimitivesCount != 7 {
		t.Fatalf("expected FlagshipNumber=113 and PrimitivesCount=7, got %d / %d", rep.FlagshipNumber, rep.PrimitivesCount)
	}
	if !rep.ClinicalDiagnosticTree.MutualInfoNonNegativeVerified ||
		!rep.ClinicalDiagnosticTree.SpanningTreeAcyclicConnectedVerified ||
		!rep.ClinicalDiagnosticTree.ChowLiuKLDecompositionVerified ||
		!rep.ClinicalDiagnosticTree.GlobalMinKLCayleyTreeVerified ||
		!rep.ClinicalDiagnosticTree.ExactPearlBeliefPropagationVerified {
		t.Fatalf("expected all Chow-Liu & Pearl BP certificates true: %+v", rep.ClinicalDiagnosticTree)
	}
	if !rep.PGMCompanionMatch {
		t.Fatalf("expected PGM Chow-Liu companion parity match")
	}
	if rep.MarginalSinkhornOT.SharpTransportCost <= 0 || rep.SurrogateNystromKRR.NumLandmarks != 5 {
		t.Fatalf("expected positive Sinkhorn OT cost and Nyström KRR surrogate")
	}
	if !rep.HistoryCanUndo || !rep.HistoryCanRedo || rep.HistoryActiveIndex == "" {
		t.Fatalf("expected Exosphere undo/redo active index 1, got idx=%q undo=%v redo=%v", rep.HistoryActiveIndex, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ShortcutAttr, "Alt+C") || !strings.Contains(rep.HeatmapSVG, "<svg") || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) {
		t.Fatalf("expected Thermosphere v0.9 ShortcutAttr, HeatmapSVG, and SplitPaneHTML")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") {
		t.Fatalf("expected WCAG AA a11y pass and sha256 CSP hash, got a11y=%+v hash=%q", rep.A11yAudit, rep.ImportMapCSPHash)
	}
}

func TestChowLiuTreeHTTPServer(t *testing.T) {
	h, err := NewChowLiuTreeRouter()
	if err != nil {
		t.Fatalf("NewChowLiuTreeRouter failed: %v", err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()

	res, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("GET / failed: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on /, got %d", res.StatusCode)
	}

	apiRes, err := http.Get(srv.URL + "/api/chowliu-tree")
	if err != nil {
		t.Fatalf("GET /api/chowliu-tree failed: %v", err)
	}
	defer apiRes.Body.Close()
	if apiRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/chowliu-tree, got %d", apiRes.StatusCode)
	}
	var decoded ChowLiuTreeReport
	if err := json.NewDecoder(apiRes.Body).Decode(&decoded); err != nil {
		t.Fatalf("json decode failed: %v", err)
	}
	if !decoded.ClinicalDiagnosticTree.GlobalMinKLCayleyTreeVerified || !decoded.PGMCompanionMatch {
		t.Fatalf("unexpected decoded report: %+v", decoded)
	}
}
