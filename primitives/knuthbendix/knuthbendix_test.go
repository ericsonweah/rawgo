package knuthbendix

import "testing"

func TestKnuthBendixGroupTheoryCompletionLPOAndKBO(t *testing.T) {
	for _, ordering := range []string{"lpo", "kbo"} {
		req := BuildGroupTheoryCompletionBenchmark()
		req.Ordering = ordering
		res, err := Complete(req)
		if err != nil {
			t.Fatalf("Complete(%s) failed: %v", ordering, err)
		}
		if res.CompletedRuleCount != 10 {
			t.Fatalf("expected canonical 10-rule convergent group TRS under %s, got %d rules: %+v", ordering, res.CompletedRuleCount, res.Rules)
		}
		if !res.TerminationOrderingVerified || !res.AxiomsProvableVerified || !res.LocalConfluenceNewmanVerified || !res.InterreducedCanonicalVerified || !res.WordQueriesVerified {
			t.Fatalf("expected all Knuth-Bendix confluence certificates verified under %s, got %+v", ordering, res)
		}
		nf, err := RewriteToNormalForm("mul(mul(a, b), mul(inv(b), inv(a)))", res.Rules, req.Variables, 500)
		if err != nil {
			t.Fatalf("RewriteToNormalForm failed: %v", err)
		}
		if nf != "e" {
			t.Fatalf("expected commutator cancellation normal form 'e', got %q", nf)
		}
	}
}

func TestRobinsonUnifyOccursCheck(t *testing.T) {
	vset := defaultVarSet([]string{"x", "y"})
	t1, _ := ParseTerm("f(x, g(x))", vset)
	t2, _ := ParseTerm("f(a, y)", vset)
	sigma, ok := Unify(t1, t2)
	if !ok {
		t.Fatalf("expected unifiable terms")
	}
	if sigma["x"].String() != "a" || sigma["y"].String() != "g(a)" {
		t.Fatalf("unexpected MGU: %v", sigma)
	}

	// Occurs-check failure: x = f(x)
	c1, _ := ParseTerm("x", vset)
	c2, _ := ParseTerm("f(x)", vset)
	if _, ok := Unify(c1, c2); ok {
		t.Fatalf("expected occurs-check failure on x = f(x)")
	}
}
