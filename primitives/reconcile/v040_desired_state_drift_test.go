package reconcile

import (
	"context"
	"testing"
	"time"
)

func TestEvaluateDesiredStateDriftAndSelfHealPlan(t *testing.T) {
	now := time.Date(2026, 11, 19, 18, 30, 0, 0, time.UTC)
	specs := []ResourceSpec{
		{
			Kind:            "release",
			ResourceID:      "env-prod",
			EnvID:           "env-prod",
			DesiredHash:     "rel-v2",
			DesiredSummary:  "rel-v2",
			ObservedHash:    "rel-v2",
			ObservedSummary: "rel-v2",
			Healthy:         true,
		},
		{
			Kind:            "waf_policy",
			ResourceID:      "wafpol-prod",
			EnvID:           "env-prod",
			DesiredHash:     "enforce:40",
			DesiredSummary:  "enforce (score 40)",
			ObservedHash:    "",
			ObservedSummary: "",
			Healthy:         false,
		},
		{
			Kind:            "resilience_policy",
			ResourceID:      "respol-prod",
			EnvID:           "env-prod",
			DesiredHash:     "bh:64:cb:5",
			DesiredSummary:  "bulkhead 64 / trip 5",
			ObservedHash:    "bh:16:cb:5",
			ObservedSummary: "bulkhead 16 / trip 5",
			Healthy:         true,
		},
	}

	rep := EvaluateDesiredStateDrift(specs, now)
	if rep.Status != "drifted" || rep.InSyncCount != 1 || rep.DriftedCount != 2 {
		t.Fatalf("expected 1 in_sync and 2 drifted resources, got %+v", rep)
	}

	var healedKinds []string
	healed, failed, errs := ExecuteSelfHealPlan(context.Background(), rep.Findings, func(_ context.Context, f DriftFinding) error {
		healedKinds = append(healedKinds, f.Kind)
		return nil
	})
	if healed != 2 || failed != 0 || len(errs) != 0 || len(healedKinds) != 2 {
		t.Fatalf("unexpected self-heal execution: healed=%d failed=%d errs=%v", healed, failed, errs)
	}
}
