package workflow

import (
	"testing"
)

func TestAuditWorkflowConformanceTokenReplayInWorkflow(t *testing.T) {
	causes := map[string][]string{
		"Authorize": {"Init"},
		"Capture":   {"Authorize"},
		"Complete":  {"Capture"},
	}
	good := []WorkflowAuditTrace{
		{RunID: "run-1", Steps: []string{"Init", "Authorize", "Capture", "Complete"}},
	}
	resGood := AuditWorkflowConformanceTokenReplay(causes, "Init", "Complete", good)
	if resGood.Fitness != 1.0 || len(resGood.NonConforming) != 0 {
		t.Fatalf("expected 1.0 fitness for valid workflow trace, got %+v", resGood)
	}

	bad := []WorkflowAuditTrace{
		{RunID: "run-bypass", Steps: []string{"Init", "Capture", "Complete"}},
	}
	resBad := AuditWorkflowConformanceTokenReplay(causes, "Init", "Complete", bad)
	if resBad.Fitness >= 0.9 || resBad.MissingTokens == 0 || len(resBad.NonConforming) != 1 {
		t.Fatalf("expected non-conforming trace detection when Authorize is bypassed, got %+v", resBad)
	}
}
