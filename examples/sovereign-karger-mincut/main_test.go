package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildKargerMinCutReport(t *testing.T) {
	rep, err := BuildKargerMinCutReport()
	if err != nil {
		t.Fatalf("BuildKargerMinCutReport failed: %v", err)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}
	if !rep.KargerSteinGlobalCut.PartitionValidVerified || !rep.KargerSteinGlobalCut.CutCapacityExactVerified || !rep.KargerSteinGlobalCut.StoerWagnerMatchVerified {
		t.Fatalf("expected Karger-Stein certificates true, got %+v", rep.KargerSteinGlobalCut)
	}
	if !rep.GraphKargerSteinBridge.PartitionValidVerified || !rep.GraphKargerSteinBridge.StoerWagnerMatchVerified || math.Abs(rep.GraphKargerSteinBridge.MinCutWeight-rep.KargerSteinGlobalCut.MinCutWeight) > 1e-9 {
		t.Fatalf("unexpected Graph Karger-Stein bridge result: %+v", rep.GraphKargerSteinBridge)
	}
	if !rep.StoerWagnerExactCheck.PhaseCountVerified || float64(rep.StoerWagnerExactCheck.GlobalMinCutWeight) != rep.KargerSteinGlobalCut.MinCutWeight {
		t.Fatalf("expected Stoer-Wagner match, got %+v", rep.StoerWagnerExactCheck)
	}
	if !rep.PushRelabelCrossBridgeFlow.MaxFlowMinCutDualityValid || rep.PushRelabelCrossBridgeFlow.MinCutCapacity != rep.StoerWagnerExactCheck.GlobalMinCutWeight {
		t.Fatalf("expected Push-Relabel min-cut equality across bipartition, got %+v", rep.PushRelabelCrossBridgeFlow)
	}
	if !strings.Contains(rep.HeatmapSVG, `role="img"`) || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.ShortcutAttr, `aria-keyshortcuts="Alt+M"`) {
		t.Fatalf("expected Thermosphere v0.9 heatmap, split pane, and shortcut attributes")
	}
	if !rep.A11yAudit.Passed {
		t.Fatalf("expected WCAG AA audit pass, got violations: %+v", rep.A11yAudit.Violations)
	}
}

func TestKargerMinCutHTTPServer(t *testing.T) {
	srv := NewServer()

	req := httptest.NewRequest(http.MethodGet, "/api/karger-mincut/audit", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}
	var decoded KargerMinCutReport
	if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
	if decoded.Status != "KARGER_STEIN_GRAPH_STOERWAGNER_PUSHRELABEL_THERMOSPHERE_V9_VERIFIED" {
		t.Fatalf("unexpected status: %s", decoded.Status)
	}

	reqRoot := httptest.NewRequest(http.MethodGet, "/", nil)
	recRoot := httptest.NewRecorder()
	srv.ServeHTTP(recRoot, reqRoot)
	if recRoot.Code != http.StatusOK || !strings.Contains(recRoot.Body.String(), "Karger-Stein") {
		t.Fatalf("unexpected root HTML response: %d", recRoot.Code)
	}
}
