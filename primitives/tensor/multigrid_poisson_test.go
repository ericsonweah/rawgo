package tensor

import "testing"

func TestSolveTensorPoissonMultigridVCycle(t *testing.T) {
	rep, err := SolveTensorPoissonMultigridVCycle(5, 8)
	if err != nil {
		t.Fatalf("SolveTensorPoissonMultigridVCycle failed: %v", err)
	}
	if rep.AverageConvergenceFactor >= 0.18 || rep.ManufacturedL2Error > 0.002 || rep.CenterValue < 0.99 {
		t.Fatalf("unexpected tensor multigrid report: %+v", rep)
	}
}
