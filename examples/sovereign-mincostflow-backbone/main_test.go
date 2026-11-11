package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMinCostFlowBackboneReport(t *testing.T) {
	rep, err := BuildMinCostFlowBackboneReport()
	if err != nil {
		t.Fatalf("BuildMinCostFlowBackboneReport failed: %v", err)
	}
	if rep.PrimitivesCount != 6 {
		t.Fatalf("expected 6 primitives, got %d", rep.PrimitivesCount)
	}
	if rep.BackboneMinCostFlow.MaxFlow != 70 || !rep.BackboneMinCostFlow.FlowConservationVerified || !rep.BackboneMinCostFlow.ComplementarySlacknessVerified {
		t.Fatalf("expected MaxFlow=70 with flow conservation and complementary slackness verified, got %+v", rep.BackboneMinCostFlow)
	}
	if rep.ShardRebalanceSchedule.TotalShardsMoved != 20 || !rep.ShardRebalanceSchedule.ComplementarySlacknessVerified {
		t.Fatalf("expected 20 shards rebalanced with complementary slackness verified, got %+v", rep.ShardRebalanceSchedule)
	}
	if rep.OpticalTutteAnalysis.SpanningTrees != 21 || rep.OpticalTutteAnalysis.AllTerminalReliability < 0.99 {
		t.Fatalf("expected 21 spanning trees and R_G(0.97) > 0.99, got %+v", rep.OpticalTutteAnalysis)
	}
	if rep.HistoryActivePlan != "MinCostFlow-Johnson-Potentials-70Gbps" || !rep.HistoryCanUndo || !rep.HistoryCanRedo || !rep.A11yAudit.Passed {
		t.Fatalf("expected Exosphere v0.8 Undo/Redo state and passed A11y audit")
	}
}

func TestMinCostFlowBackboneHTTPServer(t *testing.T) {
	srv := NewServer()

	req := httptest.NewRequest(http.MethodGet, "/api/mincostflow-backbone/audit", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/mincostflow-backbone/audit, got %d: %s", rec.Code, rec.Body.String())
	}
	var rep MinCostFlowBackboneReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
	if rep.Status != "MINCOSTFLOW_JOHNSON_SHARDING_TUTTE_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqHTML := httptest.NewRequest(http.MethodGet, "/", nil)
	recHTML := httptest.NewRecorder()
	srv.ServeHTTP(recHTML, reqHTML)
	if recHTML.Code != http.StatusOK || !strings.Contains(recHTML.Body.String(), "<svg") {
		t.Fatalf("expected HTML dashboard with SVG sparkline, got code=%d", recHTML.Code)
	}
}
