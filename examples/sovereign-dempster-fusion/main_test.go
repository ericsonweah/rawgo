package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDempsterFusionReport(t *testing.T) {
	rep, err := BuildDempsterFusionReport()
	if err != nil {
		t.Fatalf("BuildDempsterFusionReport failed: %v", err)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}
	if !rep.DempsterSensorFusion.ValidMassSum || !rep.DempsterSensorFusion.SubadditiveVerified || rep.DempsterSensorFusion.MostBetPHypothesis != "Autonomous_Drone" {
		t.Fatalf("unexpected Dempster fusion result: %+v", rep.DempsterSensorFusion)
	}
	if !rep.YagerConflictFusion.ValidMassSum || rep.YagerConflictFusion.QueryIntervals[0].Belief >= rep.DempsterSensorFusion.QueryIntervals[0].Belief {
		t.Fatalf("expected Yager belief to be more conservative than normalized Dempster belief")
	}
	if rep.AIMultiAgentFusion.BestHypothesisIndex != 0 || !rep.AIMultiAgentFusion.SubadditiveVerified {
		t.Fatalf("unexpected AI multi-agent Dempster fusion report: %+v", rep.AIMultiAgentFusion)
	}
	if rep.SensorConflictCut.MinHittingSetSize != 2 || rep.TrackVarianceRedPct < 40.0 {
		t.Fatalf("expected Berge min hitting set 2 and RTS variance reduction > 40%%, got cut=%d rts=%.2f",
			rep.SensorConflictCut.MinHittingSetSize, rep.TrackVarianceRedPct)
	}
	if rep.HistoryActiveRule != "dempster" || !rep.HistoryCanUndo || !rep.HistoryCanRedo || !rep.A11yAudit.Passed {
		t.Fatalf("expected Exosphere v0.8 Undo/Redo state 'dempster' and passed A11y audit")
	}
}

func TestDempsterFusionHTTPServer(t *testing.T) {
	srv := NewServer()

	req := httptest.NewRequest(http.MethodGet, "/api/dempster-fusion/audit", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/dempster-fusion/audit, got %d: %s", rec.Code, rec.Body.String())
	}
	var rep DempsterFusionReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
	if rep.Milestone != "60_SOVEREIGN_FLAGSHIP_APPLICATIONS_MILESTONE" {
		t.Fatalf("unexpected milestone: %s", rep.Milestone)
	}

	reqHTML := httptest.NewRequest(http.MethodGet, "/", nil)
	recHTML := httptest.NewRecorder()
	srv.ServeHTTP(recHTML, reqHTML)
	if recHTML.Code != http.StatusOK || !strings.Contains(recHTML.Body.String(), "<svg") {
		t.Fatalf("expected HTML dashboard with SVG sparkline, got code=%d", recHTML.Code)
	}
}
