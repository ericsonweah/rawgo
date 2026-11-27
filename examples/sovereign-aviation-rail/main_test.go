package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAviationRailWorkflowAndEndpoints(t *testing.T) {
	rep, err := RunAviationRailWorkflow()
	if err != nil {
		t.Fatalf("RunAviationRailWorkflow failed: %v", err)
	}

	// Pairing 0 ($42k) + Pairing 1 ($58k) = $100k covers all 3 sectors (vs Pairing 2 $74k + Pairing 3 $39k = $113k)
	if rep.MILPCrewPairingOptimalCost != 100.0 || len(rep.MILPSelectedPairings) != 2 {
		t.Fatalf("expected optimal MILP crew pairing cost 100.0 with 2 pairings, got cost=%.2f pairings=%v",
			rep.MILPCrewPairingOptimalCost, rep.MILPSelectedPairings)
	}
	// Optimal diagonal assignment: 18 + 16 + 19 + 21 = 74.0
	if rep.HungarianFleetMinCost != 74.0 || len(rep.HungarianTailAssignments) != 4 {
		t.Fatalf("expected Hungarian fleet minimum cost 74.0, got %.2f (%v)",
			rep.HungarianFleetMinCost, rep.HungarianTailAssignments)
	}
	if rep.IROPSWorkflowStatus != "completed" || rep.IROPSRebookedPassengers != 318 {
		t.Fatalf("unexpected IROPS workflow result: status=%s pax=%d",
			rep.IROPSWorkflowStatus, rep.IROPSRebookedPassengers)
	}
	if rep.EventSourceStreamVersion != 3 || rep.EventSourceSnapshotVersion != 2 || rep.EventSourceFinalDelayMin != 15.0 {
		t.Fatalf("unexpected event-source replay metrics: ver=%d snap=%d delay=%.1f",
			rep.EventSourceStreamVersion, rep.EventSourceSnapshotVersion, rep.EventSourceFinalDelayMin)
	}
	if rep.CRDTTotalNetworkPassengers != 1295 || rep.LiveStreamRenderedFrames != 3 {
		t.Fatalf("unexpected CRDT/LiveStream metrics: pax=%d frames=%d",
			rep.CRDTTotalNetworkPassengers, rep.LiveStreamRenderedFrames)
	}

	srv, err := NewAviationRailServer()
	if err != nil {
		t.Fatalf("NewAviationRailServer failed: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/occ/report", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/v1/occ/report, got %d", rec.Code)
	}
	var decoded AviationRailReport
	if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("failed to decode JSON report: %v", err)
	}
	if decoded.MILPCrewPairingOptimalCost != 100.0 || decoded.HungarianFleetMinCost != 74.0 {
		t.Fatalf("unexpected decoded report metrics")
	}

	reqHTML := httptest.NewRequest(http.MethodGet, "/", nil)
	recHTML := httptest.NewRecorder()
	srv.ServeHTTP(recHTML, reqHTML)
	if recHTML.Code != http.StatusOK || !strings.Contains(recHTML.Body.String(), "Global Aviation") {
		t.Fatalf("unexpected HTML response: code=%d", recHTML.Code)
	}
}
