package egraph

import "testing"

func TestCompleteEquationalRulesKBAndEGraphCongruence(t *testing.T) {
	axioms := [][2]string{
		{"(mul e ?x)", "?x"},
		{"(mul (inv ?x) ?x)", "e"},
		{"(mul (mul ?x ?y) ?z)", "(mul ?x (mul ?y ?z))"},
	}
	rep, err := CompleteEquationalRulesKB(axioms, []string{"inv", "mul", "e"})
	if err != nil {
		t.Fatalf("CompleteEquationalRulesKB failed: %v", err)
	}
	if rep.CompletedRuleCount != 10 {
		t.Fatalf("expected 10 convergent group rules, got %d", rep.CompletedRuleCount)
	}
	if !rep.TerminationOrderingVerified || !rep.LocalConfluenceNewmanVerified {
		t.Fatalf("expected termination and Newman confluence verified, got %+v", rep)
	}

	nl, nr, eq, err := DecideWordProblemKB("(inv (mul a b))", "(mul (inv b) (inv a))", rep.CompletedRules)
	if err != nil {
		t.Fatalf("DecideWordProblemKB failed: %v", err)
	}
	if !eq || nl != nr {
		t.Fatalf("expected group anti-homomorphism equivalence, got %q vs %q", nl, nr)
	}

	// Cross-verify in EGraph Equality Saturation using the completed convergent rules
	eg := NewEGraph()
	e1, _ := ParseExpr("(inv (mul a b))")
	e2, _ := ParseExpr("(mul (inv b) (inv a))")
	id1 := eg.AddExpr(e1)
	id2 := eg.AddExpr(e2)
	sat := eg.Saturate(rep.CompletedRules, 8, 2000)
	if !sat.Saturated || eg.Find(id1) != eg.Find(id2) {
		t.Fatalf("expected EGraph saturation with KB rules to merge classes cleanly: sat=%+v id1=%d id2=%d", sat, eg.Find(id1), eg.Find(id2))
	}
}
