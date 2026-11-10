package monitor

import "testing"

func TestDetectSLOLatencyChangepointsPELT(t *testing.T) {
	lat := []float64{10, 11, 10, 10, 11, 45, 46, 44, 45, 46}
	rep, err := DetectSLOLatencyChangepointsPELT(lat, 5.0, 2)
	if err != nil {
		t.Fatalf("DetectSLOLatencyChangepointsPELT failed: %v", err)
	}
	if len(rep.Changepoints) != 1 || rep.Changepoints[0] != 5 {
		t.Fatalf("expected changepoint at index 5, got %v", rep.Changepoints)
	}
}
