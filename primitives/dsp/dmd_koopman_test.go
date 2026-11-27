package dsp

import (
	"math"
	"testing"
)

func TestAnalyzeSignalKoopmanDMDCompanion(t *testing.T) {
	omega := 2.0 * math.Pi * 1.25
	dt := 0.05
	snapshots := make([][]float64, 4)
	for i := range snapshots {
		snapshots[i] = make([]float64, 20)
		for step := 0; step < 20; step++ {
			tm := float64(step) * dt
			snapshots[i][step] = math.Exp(-0.08*tm) * math.Cos(omega*tm+float64(i)*0.4)
		}
	}
	rep, err := AnalyzeSignalKoopmanDMD(snapshots, dt)
	if err != nil {
		t.Fatalf("AnalyzeSignalKoopmanDMD failed: %v", err)
	}
	if !rep.SpectralInvariantsValid || math.Abs(rep.DominantFrequencyHz-1.25) > 1e-6 {
		t.Fatalf("unexpected companion report: %+v", rep)
	}
}
