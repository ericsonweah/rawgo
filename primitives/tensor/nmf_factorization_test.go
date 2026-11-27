package tensor

import "testing"

func TestFactorizeNonNegativeMatrixLeeSeung(t *testing.T) {
	V := [][]float64{
		{3.04, 1.18, 4.06, 0.82, 2.46},
		{2.35, 1.55, 3.15, 1.35, 2.30},
		{0.81, 3.54, 1.14, 3.84, 2.67},
		{0.59, 4.22, 0.86, 4.64, 2.97},
	}
	rep, err := FactorizeNonNegativeMatrixLeeSeung(V, 2, 400)
	if err != nil {
		t.Fatalf("FactorizeNonNegativeMatrixLeeSeung failed: %v", err)
	}
	if !rep.NonNegativityVerified || !rep.MonotonicDescentVerified || !rep.KKTComplementarySlacknessVerified {
		t.Fatalf("expected tensor NMF invariants verified, got %+v", rep)
	}
	if rep.RelativeFrobeniusError > 0.02 {
		t.Fatalf("expected relative Frobenius error <= 0.02, got %f", rep.RelativeFrobeniusError)
	}
}
