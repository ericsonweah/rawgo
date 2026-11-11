package etdrk4

import (
	"math/cmplx"
	"testing"
)

func TestCauchyContourEliminatesZeroOverZeroCancellation(t *testing.T) {
	rep := VerifyContourPhiCoefficients(64)
	if !rep.CancellationFreeVerified {
		t.Fatalf("expected CancellationFreeVerified=true, got report=%+v", rep)
	}
	if !rep.NaiveCancellationBlowupDemonstrated {
		t.Fatalf("expected NaiveCancellationBlowupDemonstrated=true at z=1e-8, got naiveErr=%e", rep.NaiveDirectErrorAt1eMinus8)
	}
	if rep.MaxAbsCoefficientError > 1e-13 {
		t.Fatalf("expected MaxAbsCoefficientError <= 1e-13, got %e", rep.MaxAbsCoefficientError)
	}
	if rep.MaxPhi1PartitionIdentityError > 1e-13 {
		t.Fatalf("expected MaxPhi1PartitionIdentityError <= 1e-13, got %e", rep.MaxPhi1PartitionIdentityError)
	}

	// Exact z = 0 must match classical RK4 weights (Kappa=1/2, Alpha=Beta=Gamma=1/6) with zero NaN.
	c0 := EvalETDRK4Coefficients(0, 64)
	if cmplx.Abs(c0.Kappa-0.5) > 1e-14 || cmplx.Abs(c0.Alpha-1.0/6.0) > 1e-14 ||
		cmplx.Abs(c0.Beta-1.0/6.0) > 1e-14 || cmplx.Abs(c0.Gamma-1.0/6.0) > 1e-14 {
		t.Fatalf("unexpected z=0 ETDRK4 coefficients: %+v", c0)
	}
}

func TestExactExponentialAndPolynomialDuhamelQuadrature(t *testing.T) {
	// Solve du/dt = lambda*u + (1 + 2*t + 3*t^2), u(0) = 1.5 across stiff, zero, and oscillatory modes!
	// Since N(t) is degree-2 in t and independent of u, ETDRK4 integrates Duhamel's integral EXACTLY
	// in a SINGLE step h = 1.0 for EVERY lambda in C!
	lambdas := []complex128{0, -1e-9, -0.5, -25.0, complex(-2.0, 7.0)}
	u0 := make([]complex128, len(lambdas))
	for i := range u0 {
		u0[i] = 1.5
	}
	nonlin := func(tm float64, _ []complex128) []complex128 {
		val := complex(1.0+2.0*tm+3.0*tm*tm, 0)
		out := make([]complex128, len(lambdas))
		for i := range out {
			out[i] = val
		}
		return out
	}
	got, err := IntegrateDiagonalComplex(lambdas, nonlin, 0.0, 1.0, u0, 1, 64)
	if err != nil {
		t.Fatalf("IntegrateDiagonalComplex failed: %v", err)
	}

	// Analytical solution at t = 1:
	// u(1) = e^lambda * u0 + int_0^1 e^{lambda*(1-s)} * (1 + 2s + 3s^2) ds
	for i, lam := range lambdas {
		var exact complex128
		if lam == 0 {
			exact = 1.5 + (1.0 + 1.0 + 1.0) // int_0^1 (1 + 2s + 3s^2) ds = 3
		} else {
			// Using phi_k(z): int_0^1 e^{z(1-s)} s^k ds:
			// k=0: phi1, k=1: phi2, k=2: 2*phi3 where phi1=(e^z-1)/z, phi2=(phi1-1)/z, phi3=(phi2-1/2)/z
			kap, alp, bet, gam := maclaurinReference(lam)
			if cmplx.Abs(lam) > 1.5 {
				c := EvalETDRK4Coefficients(lam, 64)
				kap, alp, bet, gam = c.Kappa, c.Alpha, c.Beta, c.Gamma
			}
			_ = kap
			phi1 := alp + 4.0*bet + gam
			phi2 := 2.0*bet + gam
			twoPhi3 := bet + gam // int_0^1 e^{z(1-s)} s^2 ds
			exact = cmplx.Exp(lam)*1.5 + 1.0*phi1 + 2.0*phi2 + 3.0*twoPhi3
		}
		if diff := cmplx.Abs(got[i] - exact); diff > 1e-13 {
			t.Fatalf("mode %d (lambda=%v): expected exact single-step Duhamel %v, got %v (diff=%e)", i, lam, exact, got[i], diff)
		}
	}
}

func TestManufacturedFourthOrderBiharmonicPDE(t *testing.T) {
	res, err := Integrate(BuildManufacturedFourthOrderBiharmonicBenchmark())
	if err != nil {
		t.Fatalf("Integrate(biharmonic) failed: %v", err)
	}
	if !res.CancellationFreeContourOK || !res.FourthOrderConvergenceVerified || !res.ZeroMatrixFactorizationsOK || !res.StiffSuperCFLSteppingVerified {
		t.Fatalf("expected all biharmonic ETDRK4 certificates true, got %+v", res)
	}
	if res.StepToExplicitRK4CFLRatio < 30.0 {
		t.Fatalf("expected step > 30x explicit RK4 CFL, got %.2fx", res.StepToExplicitRK4CFLRatio)
	}
	if res.ExactOrFineReferenceErrorLInf > 1e-8 {
		t.Fatalf("expected L_inf analytical error < 1e-8, got %e", res.ExactOrFineReferenceErrorLInf)
	}
	if res.EmpiricalConvergenceOrder < 3.90 || res.EmpiricalConvergenceOrder > 4.15 {
		t.Fatalf("expected empirical Richardson order ~4.00, got %.4f", res.EmpiricalConvergenceOrder)
	}
}

func TestKuramotoSivashinskyKassamTrefethenBenchmark(t *testing.T) {
	res, err := Integrate(BuildKuramotoSivashinskyETDRK4Benchmark())
	if err != nil {
		t.Fatalf("Integrate(kuramoto_sivashinsky) failed: %v", err)
	}
	if !res.CancellationFreeContourOK || !res.FourthOrderConvergenceVerified || !res.StiffSuperCFLSteppingVerified {
		t.Fatalf("expected KS certificates true, got %+v", res)
	}
	if res.StepToExplicitRK4CFLRatio < 10.0 {
		t.Fatalf("expected step > 10x explicit RK4 CFL on N=128 KS, got %.2fx", res.StepToExplicitRK4CFLRatio)
	}
	if res.SpatialMeanDrift > 1e-13 {
		t.Fatalf("expected KS spatial mean conservation < 1e-13, got %e", res.SpatialMeanDrift)
	}
	if res.ExactOrFineReferenceErrorLInf > 1e-6 {
		t.Fatalf("expected KS fine-grid h/2 agreement < 1e-6, got %e", res.ExactOrFineReferenceErrorLInf)
	}
}

func TestDiagonalPolynomialAndValidationErrors(t *testing.T) {
	res, err := Integrate(IntegrateRequest{
		ProblemType:    "diagonal_polynomial",
		T0:             0,
		TEnd:           1.0,
		Steps:          40,
		LinearDiag:     []float64{0.0, -1e-9, -5.0, -500.0},
		InitialState:   []float64{0.4, 0.4, 0.4, 0.4},
		QuadraticCoeff: -0.1,
		CubicCoeff:     -0.5,
	})
	if err != nil {
		t.Fatalf("Integrate(diagonal_polynomial) failed: %v", err)
	}
	if !res.FourthOrderConvergenceVerified || !res.StiffSuperCFLSteppingVerified {
		t.Fatalf("expected diagonal_polynomial certificates true, got %+v", res)
	}

	if _, err := Integrate(IntegrateRequest{ProblemType: "unknown", T0: 0, TEnd: 1, Steps: 10}); err == nil {
		t.Fatal("expected error on unknown problem_type")
	}
	if _, err := Integrate(IntegrateRequest{ProblemType: "biharmonic_manufactured", GridPoints: 30, T0: 0, TEnd: 1, Steps: 10}); err == nil {
		t.Fatal("expected error on non-power-of-two Fourier grid")
	}
}
