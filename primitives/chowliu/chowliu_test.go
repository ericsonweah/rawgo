package chowliu

import "testing"

func TestChowLiuStructureLearningCayleyOptimalityAndPearlBP(t *testing.T) {
	res, err := Learn(BuildClinicalDiagnosticTreeBenchmark())
	if err != nil {
		t.Fatalf("Chow-Liu Learn failed: %v", err)
	}
	if !res.MutualInfoNonNegativeVerified || !res.SpanningTreeAcyclicConnectedVerified ||
		!res.ChowLiuKLDecompositionVerified || !res.GlobalMinKLCayleyTreeVerified ||
		!res.ExactPearlBeliefPropagationVerified {
		t.Fatalf("expected all Chow-Liu & Pearl BP certificates verified: %+v", res)
	}
	if res.CayleyTreesEvaluated != 16 {
		t.Fatalf("expected 4^(4-2) = 16 Cayley trees evaluated, got %d", res.CayleyTreesEvaluated)
	}
	if res.SecondBestTreeKLNats <= res.DirectKLDivergenceNats {
		t.Fatalf("expected unique global minimum KL tree (%g < %g)", res.DirectKLDivergenceNats, res.SecondBestTreeKLNats)
	}
	pInf := res.Inference.PosteriorMarginals["Infection"][1]
	if pInf < 0.85 {
		t.Fatalf("expected high posterior P(Infection=1 | Leukocytosis=1, Tachycardia=1) >= 0.85, got %g", pInf)
	}
	if res.Inference.MAPAssignment["Infection"] != 1 || res.Inference.MAPAssignment["Fever"] != 1 {
		t.Fatalf("unexpected MAP assignment: %+v", res.Inference.MAPAssignment)
	}
}

func TestChowLiuValidationErrors(t *testing.T) {
	if _, err := Learn(LearnRequest{Cardinalities: []int{2}}); err == nil {
		t.Fatalf("expected error on < 2 variables")
	}
	if _, err := Learn(LearnRequest{Cardinalities: []int{2, 2}}); err == nil {
		t.Fatalf("expected error on missing samples/joint table")
	}
}
