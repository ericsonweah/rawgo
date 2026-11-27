package anomaly

import (
	"math"
	"testing"
)

func TestDetectTakensTopologicalRegimeInAnomaly(t *testing.T) {
	series := make([]float64, 18)
	for i := range series {
		series[i] = math.Sin(2.0 * math.Pi * float64(i) / 10.0)
	}
	rep, err := DetectTakensTopologicalRegime(series, 2, 1.8)
	if err != nil {
		t.Fatalf("DetectTakensTopologicalRegime failed: %v", err)
	}
	if !rep.IsPeriodicAttractor || rep.MaxH1Persistence < 0.35 {
		t.Fatalf("expected periodic attractor detection, got %+v", rep)
	}
}
