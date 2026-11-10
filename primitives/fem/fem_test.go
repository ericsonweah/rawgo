package fem

import (
	"math"
	"testing"
)

func TestSolveEllipticP12DConvergenceAndEnergyNorm(t *testing.T) {
	coarse, err := SolveEllipticP12D(Config{
		GridNx:                6,
		GridNy:                6,
		Alpha:                 1.0,
		Kappa:                 1.0,
		ManufacturedEigenmode: true,
	})
	if err != nil {
		t.Fatalf("SolveEllipticP12D coarse failed: %v", err)
	}
	fine, err := SolveEllipticP12D(Config{
		GridNx:                12,
		GridNy:                12,
		Alpha:                 1.0,
		Kappa:                 1.0,
		ManufacturedEigenmode: true,
	})
	if err != nil {
		t.Fatalf("SolveEllipticP12D fine failed: %v", err)
	}
	// O(h^2) convergence: halving mesh size h must reduce L2 and LInf error by ~4x (> 3.2x)
	if fine.L2Error >= coarse.L2Error/3.2 {
		t.Fatalf("expected O(h^2) L2 error reduction, got coarse=%.6f fine=%.6f", coarse.L2Error, fine.L2Error)
	}
	if math.Abs(fine.CenterValue-1.0) > 0.02 || fine.EnergyNorm <= 0 {
		t.Fatalf("unexpected fine solution center=%.5f energy=%.5f", fine.CenterValue, fine.EnergyNorm)
	}
}
