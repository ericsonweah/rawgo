package monitor

import (
	"math"
	"testing"
)

func TestEvaluateTailLatencyEVTSLOInMonitor(t *testing.T) {
	lat := make([]float64, 200)
	for i := 0; i < 160; i++ {
		lat[i] = 20.0 + float64(i)*0.2
	}
	for i := 0; i < 40; i++ {
		p := (float64(i) + 0.5) / 40.0
		lat[160+i] = 60.0 + (8.0/0.2)*(math.Pow(1.0-p, -0.2)-1.0)
	}
	rep := EvaluateTailLatencyEVTSLO(lat, 60.0, 120.0)
	if rep.ExceedanceCount != 40 || rep.ExpectedShortfallMs <= rep.VaR999Ms {
		t.Fatalf("unexpected EVT tail SLO report: %+v", rep)
	}
}
