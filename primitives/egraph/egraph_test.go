package egraph

import (
	"testing"
)

func TestEGraphCongruenceClosureEqualitySaturationAndOptimalExtraction(t *testing.T) {
	// Classic compiler phase-ordering benchmark: (/ (* a 2) 2)
	// A greedy term rewriter that rewrites (* a 2) -> (<< a 1) first gets stuck at (/ (<< a 1) 2).
	// Equality Saturation retains both (* a 2) and (<< a 1) in the same E-class, enabling
	// (/ (* a 2) 2) -> a to fire while also discovering strength reduction when needed!
	g := NewEGraph()
	expr, err := ParseExpr("(/ (* a 2) 2)")
	if err != nil {
		t.Fatalf("ParseExpr failed: %v", err)
	}
	root := g.AddExpr(expr)
	report := g.Saturate(StandardAlgebraicRules(), 15, 2000)
	if report.Iterations == 0 {
		t.Fatalf("expected positive saturation iterations")
	}

	optExpr, optCost := g.ExtractOptimal(root, DefaultAlgebraicCost)
	if optExpr.String() != "a" || optCost != 1.0 {
		t.Fatalf("expected optimal expression 'a' with cost 1.0, got %q (cost %.2f)", optExpr.String(), optCost)
	}

	// Strength reduction test: (+ (* x 2) (- y y)) => (<< x 1)
	g2 := NewEGraph()
	expr2, err := ParseExpr("(+ (* x 2) (- y y))")
	if err != nil {
		t.Fatalf("ParseExpr failed: %v", err)
	}
	root2 := g2.AddExpr(expr2)
	g2.Saturate(StandardAlgebraicRules(), 15, 2000)
	opt2, cost2 := g2.ExtractOptimal(root2, DefaultAlgebraicCost)
	if opt2.String() != "(<< x 1)" || cost2 != 4.0 {
		t.Fatalf("expected strength-reduced '(<< x 1)' with cost 4.0, got %q (cost %.2f)", opt2.String(), cost2)
	}
}
