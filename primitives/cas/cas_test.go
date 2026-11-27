package cas

import (
	"math"
	"testing"
)

func TestSymbolicDifferentiationTaylorSeriesAndBuchbergerGroebnerBasis(t *testing.T) {
	// 1. Symbolic differentiation of f(x) = x^3 + sin(2*x)
	// f'(x) = 3*x^2 + 2*cos(2*x)
	// At x = 0: f'(0) = 0 + 2*cos(0) = 2.0
	x := Var("x")
	fx := Add(Pow(x, Const(3)), Sin(Mul(Const(2), x)))
	dfx := Diff(fx, "x")

	v0, err := dfx.Eval(map[string]float64{"x": 0.0})
	if err != nil {
		t.Fatalf("Eval dfx failed: %v", err)
	}
	if math.Abs(v0-2.0) > 1e-9 {
		t.Fatalf("expected f'(0) = 2.0, got %.6f (expr=%s)", v0, dfx.String())
	}

	// 2. Taylor series coefficients of exp(x) at x = 0 up to order 4: [1, 1, 1/2, 1/6, 1/24]
	coeffs, err := TaylorCoefficients(Exp(x), "x", 0.0, 4)
	if err != nil {
		t.Fatalf("TaylorCoefficients failed: %v", err)
	}
	expected := []float64{1.0, 1.0, 0.5, 1.0 / 6.0, 1.0 / 24.0}
	for i, want := range expected {
		if math.Abs(coeffs[i]-want) > 1e-9 {
			t.Fatalf("Taylor coeff %d mismatch: got %.8f, want %.8f", i, coeffs[i], want)
		}
	}

	// 3. Buchberger's Reduced Groebner Basis for nonlinear algebraic system in Q[x, y]:
	// f1 = x^2 + y^2 - 5 = 0
	// f2 = x - 2*y = 0
	// Substituting x = 2*y into f1 gives 4*y^2 + y^2 - 5 = 5*y^2 - 5 = 0 => y^2 - 1 = 0!
	// So the canonical monic Reduced Groebner Basis in Lex(x > y) is:
	// g0 = y^2 - 1  (univariate elimination polynomial in y!)
	// g1 = x - 2*y
	f1 := NewMultiPoly(2, []Term{
		{Coeff: 1, Exponents: []int{2, 0}},
		{Coeff: 1, Exponents: []int{0, 2}},
		{Coeff: -5, Exponents: []int{0, 0}},
	})
	f2 := NewMultiPoly(2, []Term{
		{Coeff: 1, Exponents: []int{1, 0}},
		{Coeff: -2, Exponents: []int{0, 1}},
	})

	gb, err := ComputeReducedGroebnerBasis([]MultiPoly{f1, f2})
	if err != nil {
		t.Fatalf("ComputeReducedGroebnerBasis failed: %v", err)
	}
	if len(gb) != 2 {
		t.Fatalf("expected 2 generators in Reduced Groebner Basis, got %d", len(gb))
	}

	// Verify g0 = y^2 - 1
	ySqMinus1 := NewMultiPoly(2, []Term{
		{Coeff: 1, Exponents: []int{0, 2}},
		{Coeff: -1, Exponents: []int{0, 0}},
	})
	if !IdealContains(gb, ySqMinus1) {
		t.Fatalf("expected ideal to contain elimination polynomial y^2 - 1")
	}
	// Verify x^2 - 4 is also in the ideal (since y^2 = 1 and x = 2y => x^2 = 4)
	xSqMinus4 := NewMultiPoly(2, []Term{
		{Coeff: 1, Exponents: []int{2, 0}},
		{Coeff: -4, Exponents: []int{0, 0}},
	})
	if !IdealContains(gb, xSqMinus4) {
		t.Fatalf("expected ideal to contain x^2 - 4")
	}
}
