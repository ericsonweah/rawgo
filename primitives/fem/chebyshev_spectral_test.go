package fem

import "testing"

func TestSolveHelmholtzChebyshevSpectral2DVsP1FEM(t *testing.T) {
	p1Sol, err := SolveEllipticP12D(Config{
		GridNx:                12,
		GridNy:                12,
		Alpha:                 1.0,
		Kappa:                 2.0,
		ManufacturedEigenmode: true,
	})
	if err != nil {
		t.Fatalf("SolveEllipticP12D failed: %v", err)
	}

	specSol, err := SolveHelmholtzChebyshevSpectral2D(12, 1.0, 2.0)
	if err != nil {
		t.Fatalf("SolveHelmholtzChebyshevSpectral2D failed: %v", err)
	}
	if !specSol.NullspaceZeroRowSumVerified || !specSol.SpectralAccuracyVerified {
		t.Fatalf("expected spectral certificates verified, got %+v", specSol)
	}
	if specSol.LInfError > 1e-11 || specSol.LInfError >= p1Sol.LInfError*1e-8 {
		t.Fatalf("expected Chebyshev spectral N=12 (%g) to beat P1 FEM N=12 (%g) by >8 orders of magnitude", specSol.LInfError, p1Sol.LInfError)
	}
}
