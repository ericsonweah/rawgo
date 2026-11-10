package analyzer

import "testing"

func TestVerifyGrammarLR1Determinism(t *testing.T) {
	rep, err := VerifyGrammarLR1Determinism(
		"S",
		[]LR1GrammarProduction{
			{LHS: "S", RHS: []string{"C", "C"}},
			{LHS: "C", RHS: []string{"c", "C"}},
			{LHS: "C", RHS: []string{"d"}},
		},
		[]string{"c", "d", "c", "c", "d"},
	)
	if err != nil {
		t.Fatalf("VerifyGrammarLR1Determinism failed: %v", err)
	}
	if !rep.Accepted || !rep.IsDeterministic || !rep.LALRCompressionVerified || !rep.TreeFrontierMatchesInputVerified {
		t.Fatalf("expected deterministic LR(1) grammar report, got %+v", rep)
	}
	if rep.LR1StateCount != 10 || rep.LALR1StateCount != 7 {
		t.Fatalf("expected classic Knuth/Dragon-Book S->CC grammar to have 10 LR(1) states and 7 LALR(1) states, got lr1=%d lalr1=%d", rep.LR1StateCount, rep.LALR1StateCount)
	}
}
