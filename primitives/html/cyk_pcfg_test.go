package html

import "testing"

func TestParseWeightedTemplateGrammarCYK(t *testing.T) {
	rep, err := ParseWeightedTemplateGrammarCYK(
		"Node",
		[]CYKTemplateRule{
			{LHS: "Node", RHS: []string{"Open", "Body", "Close"}, Probability: 0.8},
			{LHS: "Node", RHS: []string{"Node", "Attr"}, Probability: 0.2},
			{LHS: "Body", RHS: []string{"Node"}, Probability: 0.5},
			{LHS: "Body", RHS: []string{"text"}, Probability: 0.5},
			{LHS: "Open", RHS: []string{"<div>"}, Probability: 1.0},
			{LHS: "Close", RHS: []string{"</div>"}, Probability: 1.0},
			{LHS: "Attr", RHS: []string{"class=card"}, Probability: 1.0},
		},
		[]string{"<div>", "text", "</div>", "class=card"},
	)
	if err != nil {
		t.Fatalf("ParseWeightedTemplateGrammarCYK failed: %v", err)
	}
	if !rep.Recognized || rep.ParseTreeCount < 1 {
		t.Fatalf("expected recognized template grammar, got %+v", rep)
	}
	if !rep.ViterbiLeqInsideVerified || !rep.InsideMatchesTreeSumVerified || !rep.OutsideSpanInvariantVerified {
		t.Fatalf("expected CYK template invariants verified, got %+v", rep)
	}
}
