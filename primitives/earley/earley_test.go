package earley

import "testing"

func TestParseCFGAmbiguousAndLeftRecursive(t *testing.T) {
	// 1. Ambiguous arithmetic grammar E -> E + E | E * E | id on "id + id * id" (Catalan C_2 = 2 parse trees)
	res, err := ParseCFG(ParseRequest{
		StartSymbol: "E",
		Rules: []Rule{
			{LHS: "E", RHS: []string{"E", "+", "E"}},
			{LHS: "E", RHS: []string{"E", "*", "E"}},
			{LHS: "E", RHS: []string{"id"}},
		},
		Tokens: []string{"id", "+", "id", "*", "id"},
	})
	if err != nil {
		t.Fatalf("ParseCFG failed: %v", err)
	}
	if !res.Recognized || !res.Ambiguous || res.ParseTreeCount != 2 || !res.TreeYieldsVerified {
		t.Fatalf("expected Recognized=true Ambiguous=true ParseTreeCount=2, got %+v", res)
	}

	// 2. Unparseable token sequence should return Recognized=false
	badRes, err := ParseCFG(ParseRequest{
		StartSymbol: "E",
		Rules: []Rule{
			{LHS: "E", RHS: []string{"E", "+", "E"}},
			{LHS: "E", RHS: []string{"id"}},
		},
		Tokens: []string{"id", "+", "+"},
	})
	if err != nil {
		t.Fatalf("ParseCFG negative case failed: %v", err)
	}
	if badRes.Recognized {
		t.Fatalf("expected invalid token stream to be rejected, got %+v", badRes)
	}
}
