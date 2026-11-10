package grobner

import "testing"

func TestComputeReducedGrobnerBasisAndIdealMembership(t *testing.T) {
	// Generators in Q[x, y] with lex order x > y:
	// f1 = x^2 + y - 1
	// f2 = x - y^2
	// Reduced Grobner basis must be { x - y^2, y^4 + y - 1 },
	// and p = x^2 - y^4 = (x + y^2)(x - y^2) must reduce to 0 (in ideal).
	f1 := Polynomial{Terms: []Term{
		{Coeff: 1, Exps: []int{2, 0}},
		{Coeff: 1, Exps: []int{0, 1}},
		{Coeff: -1, Exps: []int{0, 0}},
	}}
	f2 := Polynomial{Terms: []Term{
		{Coeff: 1, Exps: []int{1, 0}},
		{Coeff: -1, Exps: []int{0, 2}},
	}}
	testP := Polynomial{Terms: []Term{
		{Coeff: 1, Exps: []int{2, 0}},
		{Coeff: -1, Exps: []int{0, 4}},
	}}

	res, err := ComputeReducedGrobnerBasis(Config{
		NumVars:        2,
		Order:          "lex",
		Generators:     []Polynomial{f1, f2},
		TestPolynomial: &testP,
	})
	if err != nil {
		t.Fatalf("ComputeReducedGrobnerBasis failed: %v", err)
	}
	if len(res.ReducedBasis) != 2 {
		t.Fatalf("expected 2 basis polynomials, got %d (%+v)", len(res.ReducedBasis), res.ReducedBasis)
	}
	if !res.InIdeal || len(res.TestRemainder.Terms) != 0 {
		t.Fatalf("expected x^2 - y^4 to belong to ideal, got rem=%+v", res.TestRemainder)
	}
}
