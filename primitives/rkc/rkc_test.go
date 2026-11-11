package rkc

import (
	"errors"
	"testing"
)

func TestVerifyChebyshevPolynomialAcrossStages(t *testing.T) {
	for _, s := range []int{2, 5, 12, 25, 50} {
		ver, err := VerifyChebyshevStabilityPolynomial(s, 2.0/13.0)
		if err != nil {
			t.Fatalf("VerifyChebyshevStabilityPolynomial(%d) failed: %v", s, err)
		}
		if !ver.SecondOrderConsistencyVerif || !ver.RealAxisDampedStableVerif || !ver.QuadraticStabilityScaleVerf {
			t.Fatalf("unexpected RKC2 polynomial verification at s=%d: %+v", s, ver)
		}
	}
}

func Test2DAnisotropicHeatDiffusion256StatesZeroLU(t *testing.T) {
	req := Build2DAnisotropicHeatDiffusionRKCBenchmark()
	res, err := Integrate(req)
	if err != nil {
		t.Fatalf("Integrate(heat_2d_periodic) failed: %v", err)
	}
	if res.Dimension != 256 || res.MatrixFactorizations != 0 ||
		!res.ZeroMatrixFactorizationsVerified || !res.ChebyshevOrderAndDampingVerified ||
		!res.SuperEulerStepAmplificationVerified || !res.TargetAccuracyVerified {
		t.Fatalf("unexpected 2D heat RKC2 result: %+v", res)
	}
	if res.MeanStepToEulerCFLRatio < 3.0 {
		t.Fatalf("expected RKC2 step size > 3x explicit Euler CFL limit, got %.2fx", res.MeanStepToEulerCFLRatio)
	}
}

func TestFisherKPPNonlinearReactionDiffusion(t *testing.T) {
	req := BuildFisherKPPReactionDiffusionRKCBenchmark()
	res, err := Integrate(req)
	if err != nil {
		t.Fatalf("Integrate(fisher_kpp_1d) failed: %v", err)
	}
	if !res.ZeroMatrixFactorizationsVerified || !res.ChebyshevOrderAndDampingVerified ||
		!res.SuperEulerStepAmplificationVerified || !res.TargetAccuracyVerified {
		t.Fatalf("unexpected Fisher-KPP RKC2 result: %+v", res)
	}
}

func TestRKCValidationErrors(t *testing.T) {
	if _, err := VerifyChebyshevStabilityPolynomial(1, 0.15); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for s=1, got %v", err)
	}
	if _, err := Integrate(IntegrateRequest{System: "unknown_pde", T0: 0, TEnd: 1, Y0: []float64{1}}); !errors.Is(err, ErrUnsupportedModel) {
		t.Fatalf("expected ErrUnsupportedModel, got %v", err)
	}
}
