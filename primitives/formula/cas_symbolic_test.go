package formula

import (
	"math"
	"testing"
)

func TestAnalyzeSymbolicSensitivityInFormula(t *testing.T) {
	// p(x) = x^3 - 2*x - 5; at x = 2: p(2) = -1, p'(x) = 3*x^2 - 2 => p'(2) = 10, p''(2) = 12
	rep := AnalyzeSymbolicSensitivity([]PolynomialTerm{
		{Coeff: 1, Power: 3},
		{Coeff: -2, Power: 1},
		{Coeff: -5, Power: 0},
	}, 2.0)
	if math.Abs(rep.ValueAtX - -1.0) > 1e-9 || math.Abs(rep.FirstDerivative-10.0) > 1e-9 || math.Abs(rep.SecondDerivative-12.0) > 1e-9 {
		t.Fatalf("unexpected symbolic sensitivity report: %+v", rep)
	}
	// Verify Newton-Raphson converged to root of x^3 - 2x - 5 = 0 (x ≈ 2.09455148)
	if math.Abs(rep.NearestRoot-2.09455148) > 1e-5 {
		t.Fatalf("expected root near 2.09455148, got %.8f", rep.NearestRoot)
	}
}
