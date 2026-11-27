package workflow

import "testing"

func TestVerifyWorkflowStageSLAChainInWorkflow(t *testing.T) {
	stages := []WorkflowStageSLA{
		{StageName: "validate", MinGuard: 2, MaxInvariant: 5, ResetClock: true},
		{StageName: "settle", MinGuard: 3, MaxInvariant: 6, ResetClock: false},
	}
	okRep := VerifyWorkflowStageSLAChain(stages, 10)
	if !okRep.Feasible || okRep.MinTotalElapsed != 5 {
		t.Fatalf("expected feasible SLA chain with min elapsed 5, got %+v", okRep)
	}

	badStages := []WorkflowStageSLA{
		{StageName: "impossible", MinGuard: 8, MaxInvariant: 5, ResetClock: false},
	}
	badRep := VerifyWorkflowStageSLAChain(badStages, 20)
	if badRep.Feasible || badRep.FailedStage != "impossible" {
		t.Fatalf("expected infeasible SLA chain at 'impossible', got %+v", badRep)
	}
}
