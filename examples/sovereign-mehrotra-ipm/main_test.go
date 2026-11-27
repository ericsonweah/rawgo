package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildMehrotraIPMReport(t *testing.T) {
	rep, err := BuildMehrotraIPMReport()
	if err != nil {
		t.Fatalf("BuildMehrotraIPMReport failed: %v", err)
	}
	if rep.FlagshipNumber != 116 || rep.PrimitivesCount != 7 {
		t.Fatalf("expected FlagshipNumber=116 and PrimitivesCount=7, got %d / %d", rep.FlagshipNumber, rep.PrimitivesCount)
	}
	if !rep.ResourceAllocationLP.PrimalFeasibilityVerified ||
		!rep.ResourceAllocationLP.DualFeasibilityVerified ||
		!rep.ResourceAllocationLP.ComplementarySlacknessVerified ||
		!rep.ResourceAllocationLP.StrongDualityZeroGapVerified {
		t.Fatalf("expected all Mehrotra LP KKT certificates true: %+v", rep.ResourceAllocationLP)
	}
	if !rep.SeparableConvexQP.ComplementarySlacknessVerified || !rep.SeparableConvexQP.StrongDualityZeroGapVerified {
		t.Fatalf("expected Mehrotra Convex QP KKT certificates true: %+v", rep.SeparableConvexQP)
	}
	if !rep.OptCompanionMatch {
		t.Fatalf("expected Opt Mehrotra companion parity match")
	}
	if !rep.HistoryCanUndo || !rep.HistoryCanRedo || rep.HistoryActiveIndex == "" {
		t.Fatalf("expected Exosphere undo/redo active index non-empty, got idx=%q undo=%v redo=%v", rep.HistoryActiveIndex, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ShortcutAttr, "Alt+P") || !strings.Contains(rep.HeatmapSVG, "<svg") || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) {
		t.Fatalf("expected Thermosphere v0.9 ShortcutAttr, HeatmapSVG, and SplitPaneHTML")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") {
		t.Fatalf("expected WCAG AA a11y pass and sha256 CSP hash, got a11y=%+v hash=%q", rep.A11yAudit, rep.ImportMapCSPHash)
	}
}

func TestMehrotraIPMHTTPServer(t *testing.T) {
	h, err := NewMehrotraIPMRouter()
	if err != nil {
		t.Fatalf("NewMehrotraIPMRouter failed: %v", err)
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

	apiRes, err := http.Get(srv.URL + "/api/mehrotra-ipm")
	if err != nil {
		t.Fatalf("GET /api/mehrotra-ipm failed: %v", err)
	}
	defer apiRes.Body.Close()
	if apiRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/mehrotra-ipm, got %d", apiRes.StatusCode)
	}
	var decoded MehrotraIPMReport
	if err := json.NewDecoder(apiRes.Body).Decode(&decoded); err != nil {
		t.Fatalf("json decode failed: %v", err)
	}
	if !decoded.ResourceAllocationLP.StrongDualityZeroGapVerified || !decoded.OptCompanionMatch {
		t.Fatalf("unexpected decoded report: %+v", decoded)
	}
}
