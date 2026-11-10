package search

import "testing"

func TestRerankDocumentsNystromKRR(t *testing.T) {
	docs := [][]float64{
		{0.1, 0.2},
		{0.2, 0.3},
		{0.5, 0.5},
		{0.8, 0.9},
		{0.9, 0.95},
		{0.4, 0.45},
	}
	labels := []float64{0.1, 0.2, 0.5, 0.85, 0.98, 0.4}
	rep, err := RerankDocumentsNystromKRR(docs, labels, 0.4, 1e-3, 5)
	if err != nil {
		t.Fatalf("RerankDocumentsNystromKRR failed: %v", err)
	}
	if !rep.LeverageSumMatchesEffDim || rep.TopDocumentIndex != 4 || rep.RelativeFrobeniusError > 0.05 {
		t.Fatalf("unexpected Nyström rerank report: %+v", rep)
	}
}
