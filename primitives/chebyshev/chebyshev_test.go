package chebyshev

import "testing"

func TestChebyshevHelmholtz1D2DRungeAndEigenvalues(t *testing.T) {
	// 1. 1D Advection-Diffusion-Reaction non-polynomial analytic BVP
	res1, err := Solve(BuildHelmholtzSpectralBenchmark())
	if err != nil {
		t.Fatalf("helmholtz_1d failed: %v", err)
	}
	if !res1.NullspaceZeroRowSumVerified || !res1.QuadratureExactnessVerified || !res1.BarycentricConsistencyVerified || !res1.SpectralExponentialDecayVerified {
		t.Fatalf("expected all 1D Chebyshev spectral certificates verified, got %+v", res1)
	}
	if res1.FineDegreeErrorLInf > 1e-9 {
		t.Fatalf("expected < 1e-9 spectral error at N=24, got %g", res1.FineDegreeErrorLInf)
	}

	// 2. 2D Kronecker-sum elliptic Helmholtz PDE on [0,1]^2 at N=12
	res2, err := Solve(SolveRequest{
		Problem: "helmholtz_2d",
		DegreeN: 12,
		DomainA: 0.0,
		DomainB: 1.0,
		Alpha:   1.0,
		Kappa:   2.0,
	})
	if err != nil {
		t.Fatalf("helmholtz_2d failed: %v", err)
	}
	if !res2.SpectralExponentialDecayVerified || res2.FineDegreeErrorLInf > 1e-10 {
		t.Fatalf("expected machine-precision 2D spectral error at N=12, got %+v", res2)
	}

	// 3. Runge phenomenon barycentric interpolation + Clenshaw-Curtis quadrature
	res3, err := Solve(SolveRequest{
		Problem: "runge_interp",
		DegreeN: 32,
		DomainA: -1.0,
		DomainB: 1.0,
	})
	if err != nil {
		t.Fatalf("runge_interp failed: %v", err)
	}
	if !res3.SpectralExponentialDecayVerified || res3.QuadratureAbsError > 1e-5 {
		t.Fatalf("unexpected runge_interp accuracy: %+v", res3)
	}

	// 4. Sturm-Liouville Dirichlet eigenvalues on [0, pi] => 1, 4, 9, 16
	res4, err := Solve(SolveRequest{
		Problem:  "sturm_liouville_eig",
		DegreeN:  24,
		NumModes: 4,
	})
	if err != nil {
		t.Fatalf("sturm_liouville_eig failed: %v", err)
	}
	if !res4.SpectralExponentialDecayVerified || res4.FineDegreeErrorLInf > 1e-8 {
		t.Fatalf("unexpected Sturm-Liouville eigenvalue error: %+v", res4)
	}
}
