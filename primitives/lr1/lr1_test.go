package lr1

import "testing"

func TestParseLR1AndLALR1CanonicalGrammars(t *testing.T) {
	// Classic Knuth/Dragon-Book LR(1) expression grammar:
	// E -> E + T | T
	// T -> T * F | F
	// F -> ( E ) | id
	prods := []Production{
		{LHS: "E", RHS: []string{"E", "+", "T"}},
		{LHS: "E", RHS: []string{"T"}},
		{LHS: "T", RHS: []string{"T", "*", "F"}},
		{LHS: "T", RHS: []string{"F"}},
		{LHS: "F", RHS: []string{"(", "E", ")"}},
		{LHS: "F", RHS: []string{"id"}},
	}
	tokens := []string{"id", "+", "id", "*", "(", "id", "+", "id", ")"}

	lrRes, err := ParseLR1(ParseRequest{
		StartSymbol: "E",
		Productions: prods,
		Tokens:      tokens,
		Mode:        "lr1",
	})
	if err != nil {
		t.Fatalf("ParseLR1 failed: %v", err)
	}
	if !lrRes.Accepted || !lrRes.IsDeterministic || !lrRes.LALRCompressionVerified || !lrRes.TreeFrontierMatchesInputVerified {
		t.Fatalf("expected deterministic LR(1) parse and invariants verified, got %+v", lrRes)
	}
	if lrRes.LALR1StateCount >= lrRes.LR1StateCount {
		t.Fatalf("expected LALR(1) state count (%d) < Canonical LR(1) state count (%d) on Dragon-Book expression grammar", lrRes.LALR1StateCount, lrRes.LR1StateCount)
	}

	lalrRes, err := ParseLR1(ParseRequest{
		StartSymbol: "E",
		Productions: prods,
		Tokens:      tokens,
		Mode:        "lalr1",
	})
	if err != nil {
		t.Fatalf("ParseLR1 (lalr1) failed: %v", err)
	}
	if !lalrRes.Accepted || lalrRes.BracketedParseTree != lrRes.BracketedParseTree {
		t.Fatalf("expected LALR(1) and LR(1) to produce identical parse trees: lalr=%q lr1=%q", lalrRes.BracketedParseTree, lrRes.BracketedParseTree)
	}
}
