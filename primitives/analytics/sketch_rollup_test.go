package analytics

import "testing"

func TestComputeTableSketchSummary(t *testing.T) {
	eng := NewEngine()
	for i := 1; i <= 50; i++ {
		if err := eng.Upsert("events", map[string]any{
			"id":      i,
			"user_id": i % 10,
			"latency": float64(i * 10),
		}); err != nil {
			t.Fatalf("Upsert failed: %v", err)
		}
	}
	sum, err := eng.ComputeTableSketchSummary("events", "user_id", "latency")
	if err != nil {
		t.Fatalf("ComputeTableSketchSummary failed: %v", err)
	}
	if sum.ApproxDistinct < 9 || sum.ApproxDistinct > 11 || sum.P95 < 450 {
		t.Fatalf("unexpected sketch rollup summary: %+v", sum)
	}
}
