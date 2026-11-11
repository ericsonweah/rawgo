package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildChuLiuArborescenceReport(t *testing.T) {
	rep, err := BuildChuLiuArborescenceReport()
	if err != nil {
		t.Fatalf("BuildChuLiuArborescenceReport failed: %v", err)
	}
	if rep.FlagshipNumber != 115 || rep.PrimitivesCount != 7 {
		t.Fatalf("expected FlagshipNumber=115 and PrimitivesCount=7, got %d / %d", rep.FlagshipNumber, rep.PrimitivesCount)
	}
	if !rep.NestedCycleArborescence.SpanningArborescenceVerified ||
		!rep.NestedCycleArborescence.FulkersonDualFeasibilityVerified ||
		!rep.NestedCycleArborescence.FulkersonStrongDualityVerified ||
		!rep.NestedCycleArborescence.BruteForceGlobalOptimumVerified {
		t.Fatalf("expected all Chu-Liu / Edmonds & Fulkerson duality certificates true: %+v", rep.NestedCycleArborescence)
	}
	if !rep.GraphCompanionMatch {
		t.Fatalf("expected Graph Chu-Liu companion parity match")
	}
	if !rep.TopologyTarjanSCC.GabowSCCEquivalenceVerified || !rep.BroadcastDinicFlow.MaxFlowMinCutStrongDualityVerified {
		t.Fatalf("expected Tarjan condensation DAG and Dinic max-flow verified")
	}
	if !rep.HistoryCanUndo || !rep.HistoryCanRedo || rep.HistoryActiveIndex == "" {
		t.Fatalf("expected Exosphere undo/redo active index 1, got idx=%q undo=%v redo=%v", rep.HistoryActiveIndex, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ShortcutAttr, "Alt+U") || !strings.Contains(rep.HeatmapSVG, "<svg") || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) {
		t.Fatalf("expected Thermosphere v0.9 ShortcutAttr, HeatmapSVG, and SplitPaneHTML")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") {
		t.Fatalf("expected WCAG AA a11y pass and sha256 CSP hash, got a11y=%+v hash=%q", rep.A11yAudit, rep.ImportMapCSPHash)
	}
}

func TestChuLiuArborescenceHTTPServer(t *testing.T) {
	h, err := NewChuLiuArborescenceRouter()
	if err != nil {
		t.Fatalf("NewChuLiuArborescenceRouter failed: %v", err)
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

	apiRes, err := http.Get(srv.URL + "/api/chuliu-arborescence")
	if err != nil {
		t.Fatalf("GET /api/chuliu-arborescence failed: %v", err)
	}
	defer apiRes.Body.Close()
	if apiRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/chuliu-arborescence, got %d", apiRes.StatusCode)
	}
	var decoded ChuLiuArborescenceReport
	if err := json.NewDecoder(apiRes.Body).Decode(&decoded); err != nil {
		t.Fatalf("json decode failed: %v", err)
	}
	if !decoded.NestedCycleArborescence.FulkersonStrongDualityVerified || !decoded.GraphCompanionMatch {
		t.Fatalf("unexpected decoded report: %+v", decoded)
	}
}
