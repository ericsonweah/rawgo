package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAutonomousCloudAuditAndHTTP(t *testing.T) {
	orch := NewAutonomousCloudOrchestrator()
	rep, err := orch.RunAudit(context.Background())
	if err != nil {
		t.Fatalf("RunAudit: %v", err)
	}
	if rep.RaftLeaderNode != "ctrl-eu-1" || rep.RaftFencingToken == 0 {
		t.Fatalf("unexpected raft state: %+v", rep)
	}
	if !strings.HasPrefix(rep.OCIManifestDigest, "sha256:") || len(rep.OCIAssembledFiles) != 4 {
		t.Fatalf("expected sha256 OCI manifest digest and 4 assembled files, got %s (%v)", rep.OCIManifestDigest, rep.OCIAssembledFiles)
	}
	if rep.ReconcileReadyReplicas != 3 || !rep.ReconcileDriftHealed || !rep.ReconcileCleanShutdown {
		t.Fatalf("unexpected reconcile state: %+v", rep)
	}
	if rep.DiscoveryActiveEndpoints != 2 || !rep.DiscoveryStaleFenceRejected {
		t.Fatalf("expected 2 active endpoints and stale fence rejection: %+v", rep)
	}
	if !rep.ResilienceUncertainRefused || !rep.ResilienceDedupConverged {
		t.Fatalf("expected resilience uncertain-outcome refusal and dedup convergence: %+v", rep)
	}
	if rep.TelemetryWaterfallSpans != 3 || rep.FlamegraphFoldedStacks == 0 || rep.OTLPExportBytes == 0 {
		t.Fatalf("unexpected telemetry state: %+v", rep)
	}

	h := orch.NewHTTPHandler()

	reqDash := httptest.NewRequest(http.MethodGet, "/", nil)
	recDash := httptest.NewRecorder()
	h.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), "Self-Healing Sovereign Cloud Orchestrator") {
		t.Fatalf("unexpected dashboard response: %d", recDash.Code)
	}

	reqAudit := httptest.NewRequest(http.MethodGet, "/api/cloud/audit", nil)
	recAudit := httptest.NewRecorder()
	h.ServeHTTP(recAudit, reqAudit)
	if recAudit.Code != http.StatusOK {
		t.Fatalf("audit status: %d", recAudit.Code)
	}
	var decoded AutonomousCloudAuditReport
	if err := json.Unmarshal(recAudit.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("decode audit: %v", err)
	}
	if decoded.ClusterID != orch.ClusterID {
		t.Fatalf("cluster id mismatch: %s", decoded.ClusterID)
	}
}
