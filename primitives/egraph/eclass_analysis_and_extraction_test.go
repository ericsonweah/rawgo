package egraph

import (
	"testing"
)

func TestVersionV030(t *testing.T) {
	if Version != "v0.3.0" {
		t.Fatalf("expected Version == \"v0.3.0\", got %q", Version)
	}
}

func TestEggLatticeConstantAndIntervalAnalysisConditionalRewrites(t *testing.T) {
	analysis := NewConstantAndIntervalAnalysis()
	// Declare x in [2, 10] (strictly positive -> DefinitelyNonZero) and z in [-4, 4] (straddles 0).
	analysis.SetVarInterval("x", 2, 10)
	analysis.SetVarInterval("z", -4, 4)

	g := NewAnalyzedEGraph[ConstIntervalData](analysis)

	// 1. Exact rational intermediate folding: (* (/ 3 2) 4) -> 6 on the fly via Make + Modify!
	ratExpr, err := ParseExpr("(* (/ 3 2) 4)")
	if err != nil {
		t.Fatalf("ParseExpr failed: %v", err)
	}
	ratRoot := g.AddExpr(ratExpr)
	g.Rebuild()
	ratData := g.Data(ratRoot)
	if !ratData.HasConst || !ratData.IsExactInt || ratData.IntConst != 6 {
		t.Fatalf("expected exact folded constant 6, got %+v", ratData)
	}
	optRat, _, err := g.ExtractOptimalAST(ratRoot, DefaultCostModel())
	if err != nil || optRat.String() != "6" {
		t.Fatalf("expected pruned constant leaf '6', got %v (err=%v)", optRat, err)
	}

	// 2. Conditional algebraic simplification combining:
	//    - (/ (+ x 3) (+ x 3)) => 1 because (+ x 3) has interval [5, 13] -> DefinitelyNonZero() == true!
	//    - (* z 0) => 0 pruned on the fly!
	//    - (/ (<< y 1) 2) => y!
	//    Full expression: (+ (* (/ (+ x 3) (+ x 3)) (/ (<< y 1) 2)) (* z 0)) => y
	complexExpr, err := ParseExpr("(+ (* (/ (+ x 3) (+ x 3)) (/ (<< y 1) 2)) (* z 0))")
	if err != nil {
		t.Fatalf("ParseExpr complex failed: %v", err)
	}
	root := g.AddExpr(complexExpr)
	sat := g.SaturateConditional(StandardConditionalAlgebraicRules(), 15, 3000)
	if sat.Iterations == 0 {
		t.Fatalf("expected saturation iterations > 0")
	}

	opt, cost, err := g.ExtractOptimalAST(root, DefaultCostModel())
	if err != nil {
		t.Fatalf("ExtractOptimalAST failed: %v", err)
	}
	if opt.String() != "y" || cost != 1.0 {
		t.Fatalf("expected conditional saturation to simplify expression to 'y' (cost 1.0), got %q (cost %.2f)", opt.String(), cost)
	}

	// 3. Soundness check: z in [-4, 4] MAY be 0, so (/ z z) MUST NOT rewrite to 1!
	unsafeDivExpr, _ := ParseExpr("(/ z z)")
	unsafeRoot := g.AddExpr(unsafeDivExpr)
	g.SaturateConditional(StandardConditionalAlgebraicRules(), 10, 2000)
	oneID := g.Add(ENode{Op: "1"})
	if g.Find(unsafeRoot) == g.Find(oneID) {
		t.Fatalf("unsound rewrite: (/ z z) merged with 1 despite 0 in [-4, 4]!")
	}
}

func TestAnalyzedEGraphMergeAndCongruenceLatticePropagation(t *testing.T) {
	analysis := NewConstantAndIntervalAnalysis()
	analysis.SetVarInterval("a", 0, 20)
	analysis.SetVarInterval("b", 5, 8)

	g := NewAnalyzedEGraph[ConstIntervalData](analysis)
	e1, _ := ParseExpr("(+ a 1)")
	e2, _ := ParseExpr("(+ b 1)")
	idA := g.Add(ENode{Op: "a"})
	idB := g.Add(ENode{Op: "b"})
	idE1 := g.AddExpr(e1)
	idE2 := g.AddExpr(e2)

	// Merge a and b: lattice join intersects [0, 20] and [5, 8] -> [5, 8],
	// and Rebuild merges (+ a 1) with (+ b 1) by upward congruence closure and tightens interval to [6, 9]!
	g.Merge(idA, idB)
	g.Rebuild()

	if g.Find(idE1) != g.Find(idE2) {
		t.Fatalf("expected congruence closure to merge (+ a 1) and (+ b 1)")
	}
	d := g.Data(idE1)
	if d.Lo != 6 || d.Hi != 9 || !d.DefinitelyNonZero() {
		t.Fatalf("expected propagated interval [6, 9] and DefinitelyNonZero, got %+v", d)
	}
}

func TestMultiPatternEMatchingAndConditionalMultiRule(t *testing.T) {
	analysis := NewConstantAndIntervalAnalysis()
	analysis.SetVarInterval("k", 1, 50)
	g := NewAnalyzedEGraph[ConstIntervalData](analysis)

	// Insert two distinct expressions sharing ?x = k:
	//   c1 = (* k u)
	//   c2 = (* k v)
	//   sum = (+ (* k u) (* k v))
	sumExpr, _ := ParseExpr("(+ (* k u) (* k v))")
	root := g.AddExpr(sumExpr)
	g.Rebuild()

	mp, err := ParseMultiPattern("?m1 = (* ?x ?u)", "?m2 = (* ?x ?v)", "?s = (+ ?m1 ?m2)")
	if err != nil {
		t.Fatalf("ParseMultiPattern failed: %v", err)
	}
	matches := g.EMatchMulti(mp)
	if len(matches) == 0 {
		t.Fatalf("expected multi-pattern match on shared factor ?x")
	}

	// Factoring rule via MultiPattern: (+ (* ?x ?u) (* ?x ?v)) => (* ?x (+ ?u ?v)) when ?x != 0
	factorRule, err := MakeMultiPatternRule(
		"factor-shared-nonzero",
		[]string{"?m1 = (* ?x ?u)", "?m2 = (* ?x ?v)", "?s = (+ ?m1 ?m2)"},
		"?s",
		"(* ?x (+ ?u ?v))",
		func(eg *AnalyzedEGraph[ConstIntervalData], subst map[string]EClassID) bool {
			return eg.Data(subst["?x"]).DefinitelyNonZero()
		},
	)
	if err != nil {
		t.Fatalf("MakeMultiPatternRule failed: %v", err)
	}

	g.SaturateConditional([]ConditionalRewriteRule[ConstIntervalData]{factorRule}, 5, 1000)
	opt, cost, err := g.ExtractOptimalAST(root, DefaultCostModel())
	if err != nil {
		t.Fatalf("ExtractOptimalAST failed: %v", err)
	}
	// Unfactored cost: + (3) + * (10+1+1) + * (10+1+1) = 27
	// Factored cost:   * (10) + k (1) + + (3+1+1)       = 16
	if opt.String() != "(* k (+ u v))" || cost != 16.0 {
		t.Fatalf("expected factored AST '(* k (+ u v))' with cost 16.0, got %q (cost %.2f)", opt.String(), cost)
	}
}

func TestExtractOptimalASTZeroCostCycleConvergenceAndDAGSharedSchedule(t *testing.T) {
	eg := NewEGraph()

	// Create self-loops and zero-cost identity wrappers to verify guaranteed cycle-free convergence.
	xID := eg.Add(ENode{Op: "x"})
	wrapID := eg.Add(ENode{Op: "noop", Children: []EClassID{xID}})
	eg.Union(xID, wrapID)

	// Build a shared-CSE expression:
	//   root class has TWO equivalent alternatives:
	//     Candidate A: (+ (expensive x) (expensive x))
	//       - LocalOpCost: x=1, expensive=12, +=3
	//       - Tree cost = 3 + (12+1) + (12+1) = 29
	//       - DAG cost  = 1 (x) + 12 (expensive x, evaluated ONCE!) + 3 (+) = 16!
	//     Candidate B: (medium_alt x)
	//       - LocalOpCost: x=1, medium_alt=20
	//       - Tree cost = 21, DAG cost = 21
	expID := eg.Add(ENode{Op: "expensive", Children: []EClassID{xID}})
	candAID := eg.Add(ENode{Op: "+", Children: []EClassID{expID, expID}})
	candBID := eg.Add(ENode{Op: "medium_alt", Children: []EClassID{xID}})
	rootID, _ := eg.Union(candAID, candBID)
	eg.Rebuild()

	cm := DefaultCostModel()
	cm.OpWeights["noop"] = 0.0
	cm.OpWeights["expensive"] = 12.0
	cm.OpWeights["medium_alt"] = 20.0
	cm.OpWeights["+"] = 3.0

	// 1. Tree-optimal AST must pick (medium_alt x) with cost 21.0 (since 21.0 < 29.0) and avoid noop self-cycle!
	ast, astCost, err := ExtractOptimalAST(eg, rootID, cm)
	if err != nil {
		t.Fatalf("ExtractOptimalAST failed: %v", err)
	}
	if ast.String() != "(medium_alt x)" || astCost != 21.0 {
		t.Fatalf("expected tree-optimal '(medium_alt x)' (cost 21.0), got %q (cost %.2f)", ast.String(), astCost)
	}

	// 2. DAG-shared schedule must exploit CSE on (expensive x), picking (+ (expensive x) (expensive x))
	//    with TotalDAGCost == 16.0 < 21.0 (while EquivalentTreeCost == 29.0)!
	sched, err := ExtractDAGSharedSchedule(eg, []EClassID{rootID}, cm)
	if err != nil {
		t.Fatalf("ExtractDAGSharedSchedule failed: %v", err)
	}
	if !sched.VerifyTopologicalAndAcyclic() {
		t.Fatalf("expected valid acyclic topological DAGSchedule, got %+v", sched)
	}
	if sched.TotalDAGCost != 16.0 || sched.EquivalentTreeCost != 29.0 || sched.SharedClasses != 1 {
		t.Fatalf("expected TotalDAGCost=16.0, EquivalentTreeCost=29.0, SharedClasses=1; got %+v", sched)
	}
	if got := sched.ToExpr(0).String(); got != "(+ (expensive x) (expensive x))" {
		t.Fatalf("expected unfolded DAG expr '(+ (expensive x) (expensive x))', got %q", got)
	}
}

func BenchmarkConditionalIntervalSaturationAndDAGExtraction(b *testing.B) {
	rules := StandardConditionalAlgebraicRules()
	cm := DefaultCostModel()
	expr, err := ParseExpr("(+ (* (/ (+ x 3) (+ x 3)) (/ (<< y 1) 2)) (* (/ (+ x 3) (+ x 3)) (/ (<< y 1) 2)))")
	if err != nil {
		b.Fatalf("ParseExpr failed: %v", err)
	}

	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		analysis := NewConstantAndIntervalAnalysis()
		analysis.SetVarInterval("x", 1, 100)
		g := NewAnalyzedEGraph[ConstIntervalData](analysis)
		root := g.AddExpr(expr)
		g.SaturateConditional(rules, 10, 2000)
		sched, err := g.ExtractDAGSharedSchedule([]EClassID{root}, cm)
		if err != nil || !sched.VerifyTopologicalAndAcyclic() {
			b.Fatalf("benchmark failed: err=%v sched=%+v", err, sched)
		}
	}
}
