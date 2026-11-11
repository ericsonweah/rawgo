package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildPushRelabelCutReport(t *testing.T) {
	rep, err := BuildPushRelabelCutReport()
	if err != nil {
		t.Fatalf("BuildPushRelabelCutReport error: %v", err)
	}
	if rep.Platform != "sovereign-pushrelabel-cut" || rep.PrimitivesCount != 7 {
		t.Fatalf("unexpected platform=%s count=%d", rep.Platform, rep.PrimitivesCount)
	}
	if rep.SubseaPushRelabel.MaxFlow != 23 || rep.SubseaPushRelabel.MinCutCapacity != 23 || !rep.SubseaPushRelabel.MaxFlowMinCutDualityValid {
		t.Fatalf("expected Goldberg-Tarjan MaxFlow == MinCutCapacity == 23, got %+v", rep.SubseaPushRelabel)
	}
	if rep.GraphMatrixCutBridge.MaxFlow != 23 || !rep.GraphMatrixCutBridge.MaxFlowMinCutDualityValid {
		t.Fatalf("expected Graph PushRelabel bridge MaxFlow == 23, got %+v", rep.GraphMatrixCutBridge)
	}
	if rep.MinCostDisasterReroute.MaxFlow != 20 || !rep.MinCostDisasterReroute.ComplementarySlacknessVerified {
		t.Fatalf("expected MinCostMaxFlow MaxFlow == 20 and optimal slackness, got %+v", rep.MinCostDisasterReroute)
	}
	if rep.BackboneTutteReliability.SpanningTrees != 8 || rep.BackboneTutteReliability.AllTerminalReliability < 0.95 {
		t.Fatalf("unexpected Tutte analysis: %+v", rep.BackboneTutteReliability)
	}
	if rep.HistoryActiveTopology != "PACIFIC_RING_ISOLATION" || !rep.HistoryCanUndo || !rep.HistoryCanRedo {
		t.Fatalf("unexpected LiveHistory state: %s", rep.HistoryActiveTopology)
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.SparklineSVG, "<svg") {
		t.Fatalf("expected passed A11y audit and valid SVG sparkline")
	}
}

func TestPushRelabelCutHTTPServer(t *testing.T) {
	srv := NewServer()
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/pushrelabel-cut/audit", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", rec.Code)
	}
	var rep PushRelabelCutReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if rep.Status != "PUSHRELABEL_GAP_MINCUT_GRAPH_MINCOSTFLOW_TUTTE_EXOSPHERE_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}
}
