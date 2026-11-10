package cyk

import (
	"math"
	"testing"
)

func TestParsePCFGViterbiAndInsideOutside(t *testing.T) {
	// Classic ambiguous PP-attachment PCFG: "astronomers saw stars with ears"
	res, err := ParsePCFG(ParseRequest{
		StartSymbol: "S",
		Rules: []Rule{
			{LHS: "S", RHS: []string{"NP", "VP"}, Probability: 1.0},
			{LHS: "VP", RHS: []string{"V", "NP"}, Probability: 0.7},
			{LHS: "VP", RHS: []string{"VP", "PP"}, Probability: 0.3},
			{LHS: "PP", RHS: []string{"P", "NP"}, Probability: 1.0},
			{LHS: "NP", RHS: []string{"NP", "PP"}, Probability: 0.4},
			{LHS: "NP", RHS: []string{"astronomers"}, Probability: 0.2},
			{LHS: "NP", RHS: []string{"stars"}, Probability: 0.2},
			{LHS: "NP", RHS: []string{"ears"}, Probability: 0.2},
			{LHS: "V", RHS: []string{"saw"}, Probability: 1.0},
			{LHS: "P", RHS: []string{"with"}, Probability: 1.0},
		},
		Tokens: []string{"astronomers", "saw", "stars", "with", "ears"},
	})
	if err != nil {
		t.Fatalf("ParsePCFG failed: %v", err)
	}
	if !res.Recognized || res.ParseTreeCount != 2 {
		t.Fatalf("expected 2 PP-attachment parse trees, got %+v", res)
	}
	if !res.ViterbiLeqInsideVerified || !res.InsideMatchesTreeSumVerified || !res.OutsideSpanInvariantVerified {
		t.Fatalf("expected Viterbi <= Inside, Inside == TreeSum, and Outside leaf invariant verified, got %+v", res)
	}
	// Tree 1 (NP attachment): 1.0 * 0.2 * 0.7 * 1.0 * (0.4 * 0.2 * 1.0 * 1.0 * 0.2) = 0.00224
	// Tree 2 (VP attachment): 1.0 * 0.2 * (0.3 * (0.7 * 1.0 * 0.2) * (1.0 * 1.0 * 0.2)) = 0.00168
	// Total Inside probability = 0.00392, Viterbi = 0.00224
	if math.Abs(res.ViterbiProbability-0.00224) > 1e-9 || math.Abs(res.InsideSentenceProbability-0.00392) > 1e-9 {
		t.Fatalf("unexpected probabilities: Viterbi=%v (want 0.00224), Inside=%v (want 0.00392)", res.ViterbiProbability, res.InsideSentenceProbability)
	}
}
