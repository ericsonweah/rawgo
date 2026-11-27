package analyzer

import "testing"

func TestEvaluatePackratPEGGrammarCompanion(t *testing.T) {
	rep, err := EvaluatePackratPEGGrammar("aaabbbccc")
	if err != nil {
		t.Fatalf("EvaluatePackratPEGGrammar failed: %v", err)
	}
	if !rep.Matched || rep.ConsumedBytes != 9 || rep.MemoHits < 1 || !rep.LinearBoundVerified {
		t.Fatalf("unexpected companion report: %+v", rep)
	}
}
