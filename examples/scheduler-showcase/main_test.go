package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/scheduler"
)

func TestStandaloneSchedulerShowcaseWorkflows(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	start := time.Date(2026, time.March, 8, 1, 0, 0, 0, time.UTC)
	clock := scheduler.NewManualClock(start)

	svc, err := NewShowcaseService(ctx, dataDir, clock)
	if err != nil {
		t.Fatalf("NewShowcaseService: %v", err)
	}

	// 1. Advance 6 hours across the 2026-03-08 America/New_York DST spring-forward boundary (07:00 UTC == 03:00 EDT):
	//    - ny.market_open ("30 2 * * *") coalesces its nonexistent 02:30 local slot to 03:00 EDT
	//    - heartbeat.fixed_rate (5m interval) coalesces 72 missed slots into 1 recovery run
	//    - settlement.hourly_export dispatches 1 job into rawgo-queue
	svc.Scheduler.Tick(ctx, clock.Advance(6*time.Hour), false)

	// Process the dispatched job on the application's queue
	if ran, err := svc.Queue.ProcessNext(ctx); err != nil || !ran {
		t.Fatalf("Queue.ProcessNext: ran=%v, err=%v", ran, err)
	}

	execLog := svc.ExecutionLog()
	if len(execLog) != 2 {
		t.Fatalf("execLog = %v, want 2 entries", execLog)
	}
	dispLog := svc.DispatchedLog()
	if len(dispLog) != 1 || dispLog[0] != "settlement.hourly_export:sched:settlement.hourly_export:seq:1" {
		t.Fatalf("dispLog = %v", dispLog)
	}

	// 2. Verify HTTP inspection & manual trigger endpoints
	h := svc.Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/schedules", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "ny.market_open") {
		t.Fatalf("GET /schedules status=%d body=%s", rec.Code, rec.Body.String())
	}

	trigRec := httptest.NewRecorder()
	h.ServeHTTP(trigRec, httptest.NewRequest(http.MethodPost, "/schedules/trigger?id=ny.market_open", nil))
	if trigRec.Code != http.StatusOK {
		t.Fatalf("POST /schedules/trigger status=%d body=%s", trigRec.Code, trigRec.Body.String())
	}
	var trigOcc scheduler.Occurrence
	if err := json.Unmarshal(trigRec.Body.Bytes(), &trigOcc); err != nil || trigOcc.TriggerSource != scheduler.TriggerManual {
		t.Fatalf("unexpected trigger response: %+v, err=%v", trigOcc, err)
	}

	// 3. Shut down and reopen from durable storage to verify restart recovery
	if err := svc.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	svc2, err := NewShowcaseService(ctx, dataDir, clock)
	if err != nil {
		t.Fatalf("reopen NewShowcaseService: %v", err)
	}
	defer func() { _ = svc2.Shutdown(ctx) }()

	rep := svc2.Scheduler.RecoveryReport()
	if rep.RestoredSchedules != 3 {
		t.Fatalf("RecoveryReport.RestoredSchedules = %d, want 3", rep.RestoredSchedules)
	}
}
