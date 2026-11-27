package resilience

import "testing"

func TestSimBulkheadCapacityAdvisorInResilience(t *testing.T) {
	rec, err := RecommendBulkheadCapacity(80.0, 25.0, 4, 0.05)
	if err != nil {
		t.Fatalf("RecommendBulkheadCapacity failed: %v", err)
	}
	if rec.Utilization != 0.8 || rec.ErlangCWaitProb <= 0 || rec.RecommendedQueue < 4 {
		t.Fatalf("unexpected bulkhead recommendation: %+v", rec)
	}
}
