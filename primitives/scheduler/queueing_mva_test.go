package scheduler

import "testing"

func TestMVACapacityPlannerInScheduler(t *testing.T) {
	plan := PlanWorkerPoolMVACapacity(12.0, 4.0, 0.05, []float64{0.2, 0.5, 0.1}, 10)
	if plan.RecommendedWorkers <= 3 {
		t.Fatalf("expected > 3 workers for offered load 3.0, got %d", plan.RecommendedWorkers)
	}
	if plan.ExpectedMeanWaitSec > 0.05 {
		t.Fatalf("expected mean wait <= 0.05s, got %.4f", plan.ExpectedMeanWaitSec)
	}
	if plan.BottleneckStageIndex != 1 || plan.ClosedMVAThroughput <= 0 {
		t.Fatalf("unexpected MVA plan: %+v", plan)
	}
}
