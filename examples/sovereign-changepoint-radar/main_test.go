package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestChangepointRadarReport(t *testing.T) {
	rep, err := BuildChangepointRadarReport()
	if err != nil {
		t.Fatalf("BuildChangepointRadarReport failed: %v", err)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}
	// Verify PELT exact changepoint recovery at indices [8, 16] and 3 segments
	if len(rep.ChangepointAnalysis.Changepoints) != 2 ||
		rep.ChangepointAnalysis.Changepoints[0] != 8 ||
		rep.ChangepointAnalysis.Changepoints[1] != 16 {
		t.Fatalf("expected PELT changepoints [8, 16], got %v", rep.ChangepointAnalysis.Changepoints)
	}
	if len(rep.ChangepointAnalysis.Segments) != 3 || rep.ChangepointAnalysis.CandidatesPrunedByPELT <= 0 {
		t.Fatalf("expected 3 segments and positive PELT pruning, got %+v", rep.ChangepointAnalysis)
	}
	// Verify BOCPD spike at t=8 and CUSUM alarms
	if rep.ChangepointAnalysis.BOCPDChangeProbs[8] < 0.5 || len(rep.ChangepointAnalysis.CUSUMAlarmIndices) == 0 {
		t.Fatalf("expected BOCPD change probability > 0.5 at t=8 and CUSUM alarms, got prob=%f alarms=%v",
			rep.ChangepointAnalysis.BOCPDChangeProbs[8], rep.ChangepointAnalysis.CUSUMAlarmIndices)
	}
	// Verify Monitor PELT bridge matches standalone changepoint
	if len(rep.MonitorSLOPELT.Changepoints) != 2 || rep.MonitorSLOPELT.Changepoints[0] != 8 {
		t.Fatalf("unexpected monitor PELT report: %+v", rep.MonitorSLOPELT)
	}
	// Verify SMC and RTS smoother
	if rep.SMCPostBreakTracker.Steps != 24 || rep.RTSSmoothedSignal.VarianceReductionPc <= 0 {
		t.Fatalf("expected 24 SMC steps and positive RTS variance reduction")
	}
	if !rep.A11yAudit.Passed {
		t.Fatalf("expected passed A11y audit, got %+v", rep.A11yAudit)
	}
}

func TestChangepointRadarHTTPServer(t *testing.T) {
	srv := NewServer()

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on /healthz, got %d", w.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/changepoint-radar/report", nil)
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/v1/changepoint-radar/report, got %d", w.Code)
	}
	var rep ChangepointRadarReport
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal report failed: %v", err)
	}
	if rep.Status != "VERIFIED_PELT_BOCPD_CUSUM_AND_RTS_RADAR_OK" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	req = httptest.NewRequest(http.MethodGet, "/", nil)
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Sovereign PELT Structural Break") {
		t.Fatalf("expected HTML dashboard on /, got code=%d", w.Code)
	}
}
