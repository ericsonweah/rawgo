package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/nexosjs"
)

func TestAutonomousSmartGridActorMeshSTMAndEventSourcing(t *testing.T) {
	platform, err := NewEnergyGridPlatform()
	if err != nil {
		t.Fatalf("NewEnergyGridPlatform failed: %v", err)
	}

	srv := httptest.NewServer(platform.Handler())
	defer srv.Close()

	// 1. Verify Smart-Grid status endpoint across all 7 primitives
	resp, err := http.Get(srv.URL + "/api/grid/status")
	if err != nil {
		t.Fatalf("GET /api/grid/status failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}

	var report EnergyGridReport
	if err := json.NewDecoder(resp.Body).Decode(&report); err != nil {
		t.Fatalf("decode report: %v", err)
	}

	if report.SubstationGrainMW != 325 {
		t.Fatalf("expected SubstationGrainMW=325, got %d", report.SubstationGrainMW)
	}
	if report.SupervisorRestarts < 1 {
		t.Fatalf("expected SupervisorRestarts >= 1, got %d", report.SupervisorRestarts)
	}
	if report.DeadLetterCount < 1 {
		t.Fatalf("expected DeadLetterCount >= 1, got %d", report.DeadLetterCount)
	}
	if report.STMConservedTotalMW != 1000 {
		t.Fatalf("expected STMConservedTotalMW=1000, got %d", report.STMConservedTotalMW)
	}
	if report.STMBackupBatteryMW != 350 {
		t.Fatalf("expected STMBackupBatteryMW=350 after OrElse fallback, got %d", report.STMBackupBatteryMW)
	}
	if report.EventSourceVersion != 3 || report.SnapshotUsedVer != 2 {
		t.Fatalf("expected EventSource v3 with snapshot v2, got v%d (snap v%d)", report.EventSourceVersion, report.SnapshotUsedVer)
	}
	if report.CounterfactualGridMW != 650.0 {
		t.Fatalf("expected CounterfactualGridMW=650.0, got %.1f", report.CounterfactualGridMW)
	}
	if report.ServiceMeshVersion != "scada-mesh-v1" || report.SelectedEndpoint != "pmu-collector-fast" {
		t.Fatalf("expected scada-mesh-v1 / pmu-collector-fast, got %s / %s", report.ServiceMeshVersion, report.SelectedEndpoint)
	}
	if report.ShadowMirroredEvents < 1 {
		t.Fatalf("expected ShadowMirroredEvents >= 1, got %d", report.ShadowMirroredEvents)
	}
	if report.HLLSmartMeterCount < 1100 || report.HLLSmartMeterCount > 1300 {
		t.Fatalf("expected HLLSmartMeterCount near 1200, got %d", report.HLLSmartMeterCount)
	}
	if report.ZeroCopySubstationID != "SUB-PACIFIC-500KV" || report.ZeroCopyTelemetrySeq != 20260911 {
		t.Fatalf("unexpected zero-copy telemetry: id=%q seq=%d", report.ZeroCopySubstationID, report.ZeroCopyTelemetrySeq)
	}
	if report.SchemaIssuesCount != 0 {
		t.Fatalf("expected 0 schema compatibility issues, got %d", report.SchemaIssuesCount)
	}

	// 2. Verify NexosJS v0.2.0 SSR & Partial Sub-Layout Leaf Diffing
	ssrResp, err := http.Get(srv.URL + "/grids/WECC-01/substations")
	if err != nil {
		t.Fatalf("GET /grids/WECC-01/substations failed: %v", err)
	}
	defer ssrResp.Body.Close()
	if ssrResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on SSR route, got %d", ssrResp.StatusCode)
	}

	gen := platform.nexosSrv.Recovery().Current()
	diffReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/grids/WECC-01/servicemesh", nil)
	diffReq.Header.Set("Accept", "application/vnd.nexos.page+json")
	diffReq.Header.Set(nexosjs.HeaderNexosFromPath, "/grids/WECC-01/substations")
	diffReq.Header.Set(nexosjs.HeaderNexosBuild, gen.BuildID)
	diffReq.Header.Set(nexosjs.HeaderNexosRuntime, gen.RuntimeID)
	diffReq.Header.Set(nexosjs.HeaderNexosEpoch, gen.Epoch)
	diffResp, err := http.DefaultClient.Do(diffReq)
	if err != nil {
		t.Fatalf("RSC partial diff request failed: %v", err)
	}
	defer diffResp.Body.Close()
	if diffResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on RSC partial diff, got %d", diffResp.StatusCode)
	}
	var navPayload map[string]any
	if err := json.NewDecoder(diffResp.Body).Decode(&navPayload); err != nil {
		t.Fatalf("decode navPayload: %v", err)
	}
	layoutDiff, _ := navPayload["layoutDiff"].(map[string]any)
	if layoutDiff["pivotLayoutId"] != "grid-shell" {
		t.Fatalf("expected pivotLayoutId=grid-shell, got %+v", layoutDiff)
	}
}
