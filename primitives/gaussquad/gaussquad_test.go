package gaussquad

import "testing"

func TestGolubWelschOrthogonalFamiliesAndCertificates(t *testing.T) {
	rep, err := BuildGolubWelschOrthogonalFamiliesBenchmark()
	if err != nil {
		t.Fatalf("BuildGolubWelschOrthogonalFamiliesBenchmark failed: %v", err)
	}
	if !rep.PositiveWeightsAndSortedNodesVerified ||
		!rep.ExactPolynomialDegree2NMinus1Verified ||
		!rep.OrthogonalityGramIdentityVerified {
		t.Fatalf("expected all Golub-Welsch certificates verified, got %+v", rep)
	}
	if rep.LegendreExpIntegralAbsError > 1e-14 || rep.HermiteGaussianCosIntegralAbsError > 1e-13 ||
		rep.LaguerreDecayIntegralAbsError > 1e-7 {
		t.Fatalf("unexpected transcendental quadrature errors: leg=%.3e herm=%.3e lag=%.3e",
			rep.LegendreExpIntegralAbsError, rep.HermiteGaussianCosIntegralAbsError, rep.LaguerreDecayIntegralAbsError)
	}
}

func TestAdaptiveGaussKronrodG7K15OscillatoryAndCusps(t *testing.T) {
	rep, err := BuildAdaptiveGaussKronrodOscillatoryCuspsBenchmark()
	if err != nil {
		t.Fatalf("BuildAdaptiveGaussKronrodOscillatoryCuspsBenchmark failed: %v", err)
	}
	if !rep.PositiveWeightsAndSortedNodesVerified ||
		!rep.ExactPolynomialDegree2NMinus1Verified ||
		!rep.KronrodAdaptiveToleranceVerified {
		t.Fatalf("expected all adaptive Gauss-Kronrod certificates verified, got %+v", rep)
	}
}
