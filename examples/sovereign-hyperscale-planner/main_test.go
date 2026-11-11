package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHyperscalePlannerPipeline(t *testing.T) {
	rep, err := RunHyperscalePlannerPipeline()
	if err != nil {
		t.Fatalf("RunHyperscalePlannerPipeline failed: %v", err)
	}
	if rep.RecommendedWorkerPoolSize < 8 {
		t.Fatalf("expected >= 8 workers for lambda=180, mu=25, got %d", rep.RecommendedWorkerPoolSize)
	}
	if rep.ErlangCQueueWaitSec > 0.015 {
		t.Fatalf("expected Erlang-C wait <= 0.015s, got %f", rep.ErlangCQueueWaitSec)
	}
	if rep.BottleneckTierIndex != 2 {
		t.Fatalf("expected bottleneck tier 2 (storage-shard with demand 0.025s), got %d", rep.BottleneckTierIndex)
	}
	if rep.PBOODelayReductionPct <= 0 {
		t.Fatalf("expected positive PBOO delay reduction percentage, got %f", rep.PBOODelayReductionPct)
	}
	if rep.MeshSelectedEndpointID != "shard-node-a" {
		t.Fatalf("expected Peak-EWMA P2C to select lower-latency shard-node-a, got %s", rep.MeshSelectedEndpointID)
	}
	if !rep.LatticeLLLLovaszSatisfied {
		t.Fatalf("expected LLL Lovasz condition to be satisfied")
	}
	if !rep.AccessGrantedBeforeRevoke || !rep.AccessSurvivingAfterRevoke {
		t.Fatalf("expected SRE lead access to be granted and survive single-token breakglass revocation")
	}
	if len(rep.DependencyBlastRadiusVictims) == 0 {
		t.Fatalf("expected KMS outage counterfactual to invalidate dependent SLO facts")
	}
}

func TestHyperscalePlannerHTTP(t *testing.T) {
	r := NewHyperscalePlannerRouter()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/hyperscale/plan", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}
	var rep HyperscalePlannerReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
	if rep.ClusterName != "HYPERSCALE-US-WEST-PROD-01" {
		t.Fatalf("unexpected cluster name: %s", rep.ClusterName)
	}

	reqDash := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	recDash := httptest.NewRecorder()
	r.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for /dashboard, got %d", recDash.Code)
	}
	if !strings.Contains(recDash.Body.String(), "HYPERSCALE-US-WEST-PROD-01") {
		t.Fatalf("expected cluster name in dashboard HTML")
	}
}
