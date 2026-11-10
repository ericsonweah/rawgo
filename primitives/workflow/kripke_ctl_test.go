package workflow

import "testing"

func TestVerifyWorkflowKripkeCTL(t *testing.T) {
	rep, err := VerifyWorkflowKripkeCTL(
		[]WorkflowKripkeState{
			{ID: "init", Initial: true, Labels: []string{"pending"}},
			{ID: "validating", Labels: []string{"pending"}},
			{ID: "committed", Labels: []string{"committed", "done"}},
			{ID: "aborted", Labels: []string{"hazard", "done"}},
		},
		[][2]string{
			{"init", "validating"},
			{"validating", "committed"},
			{"validating", "aborted"},
			{"committed", "committed"},
			{"aborted", "aborted"},
		},
		"hazard", "committed", "pending", "done",
	)
	if err != nil {
		t.Fatalf("VerifyWorkflowKripkeCTL failed: %v", err)
	}
	if !rep.SafetyAGNotHazardAndCommit || !rep.LivenessAGPendingImpliesAFDone || !rep.DeMorganDualitiesVerified {
		t.Fatalf("expected safety, liveness, and De Morgan dualities to hold, got %+v", rep)
	}
}
