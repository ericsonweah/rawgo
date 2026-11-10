package spatial

import "testing"

func TestSolveSpatialThermalPoissonFEM2D(t *testing.T) {
	rep, err := SolveSpatialThermalPoissonFEM2D(8, 1.0, 10.0)
	if err != nil {
		t.Fatalf("SolveSpatialThermalPoissonFEM2D failed: %v", err)
	}
	if rep.PeakValue <= 0 || rep.CenterValue <= 0 || rep.EnergyNorm <= 0 {
		t.Fatalf("unexpected spatial FEM report: %+v", rep)
	}
}
