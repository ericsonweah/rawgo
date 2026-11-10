package analyzer

import "testing"

func TestAnalyzeGrammarAmbiguityEarley(t *testing.T) {
	rep, err := AnalyzeGrammarAmbiguityEarley(
		"E",
		[]EarleyRule{
			{LHS: "E", RHS: []string{"E", "+", "E"}},
			{LHS: "E", RHS: []string{"E", "*", "E"}},
			{LHS: "E", RHS: []string{"id"}},
		},
		[]string{"id", "+", "id", "*", "id"},
		16,
	)
	if err != nil {
		t.Fatalf("AnalyzeGrammarAmbiguityEarley failed: %v", err)
	}
	if !rep.Recognized || !rep.Ambiguous || rep.ParseTreeCount != 2 || !rep.TreeYieldsVerified {
		t.Fatalf("expected recognized ambiguous grammar with 2 parse trees, got %+v", rep)
	}
}
