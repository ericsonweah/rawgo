package main

import (
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/egraph"
)

func main() {
	g := egraph.NewEGraph()
	expr, err := egraph.ParseExpr("(+ (/ (* a 2) 2) (- b b))")
	if err != nil {
		fmt.Fprintf(os.Stderr, "parse error: %v\n", err)
		os.Exit(1)
	}
	root := g.AddExpr(expr)
	rep := g.Saturate(egraph.StandardAlgebraicRules(), 15, 2000)
	best, cost := g.ExtractOptimal(root, egraph.DefaultAlgebraicCost)
	fmt.Printf("Original: %s -> Optimal: %s (cost=%.1f, classes=%d, nodes=%d)\n",
		expr.String(), best.String(), cost, rep.Classes, rep.Nodes)
}
