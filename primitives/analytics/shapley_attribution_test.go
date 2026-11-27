package analytics

import "testing"

func TestComputeMultiTouchShapleyAttributionInAnalytics(t *testing.T) {
	ch := []string{"organic", "paid", "referral"}
	v := []float64{0, 10, 20, 40, 30, 50, 60, 100}
	rep := ComputeMultiTouchShapleyAttribution(ch, v)
	if !rep.InCore || rep.EfficiencyError > 1e-12 || rep.TotalConversion != 100.0 {
		t.Fatalf("unexpected multi-touch Shapley attribution: %+v", rep)
	}
}
