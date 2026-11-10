package workflow

import (
	"math"
	"testing"
)

func TestAnalyzeCyclicWorkflowMaxPlusThroughputInWorkflow(t *testing.T) {
	deps := []CyclicStageDependency{
		{FromStage: 0, ToStage: 1, LatencyMs: 10},
		{FromStage: 1, ToStage: 0, LatencyMs: 10}, // mean 10ms
		{FromStage: 1, ToStage: 2, LatencyMs: 30},
		{FromStage: 2, ToStage: 1, LatencyMs: 20}, // mean 25ms => 40 Hz
	}
	rep, err := AnalyzeCyclicWorkflowMaxPlusThroughput(3, deps)
	if err != nil {
		t.Fatalf("AnalyzeCyclicWorkflowMaxPlusThroughput failed: %v", err)
	}
	if math.Abs(rep.CriticalCyclePeriodMs-25.0) > 1e-6 || math.Abs(rep.SteadyStateHz-40.0) > 1e-6 {
		t.Fatalf("expected critical cycle period 25ms (40 Hz), got %+v", rep)
	}
}
