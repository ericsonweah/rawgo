package main

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/egraph"
)

func TestEGraphShowcase(t *testing.T) {
	g := egraph.NewEGraph()
	expr, err := egraph.ParseExpr("(+ (/ (* a 2) 2) (- b b))")
	if err != nil {
		t.Fatalf("ParseExpr failed: %v", err)
	}
	root := g.AddExpr(expr)
	g.Saturate(egraph.StandardAlgebraicRules(), 15, 2000)
	best, cost := g.ExtractOptimal(root, egraph.DefaultAlgebraicCost)
	if best.String() != "a" || cost != 1.0 {
		t.Fatalf("expected 'a' with cost 1.0, got %s (%.1f)", best.String(), cost)
	}
}
