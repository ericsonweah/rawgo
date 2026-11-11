package fst

import (
	"math"
	"testing"
)

func TestMinimalFSTAndMohriWFST(t *testing.T) {
	mfst, err := BuildLexiconMAFSTBenchmark()
	if err != nil {
		t.Fatalf("BuildLexiconMAFSTBenchmark: %v", err)
	}
	if !mfst.MyhillNerodeMinimalVerified || !mfst.ExactBijectionVerified {
		t.Fatalf("minimality or bijection check failed: %+v", mfst)
	}
	if mfst.StateCompressionRatio <= 1.8 {
		t.Fatalf("expected substantial suffix compression > 1.8x, got %.2fx", mfst.StateCompressionRatio)
	}
	val, ok := mfst.Lookup("transducer")
	if !ok || val != 390 {
		t.Fatalf("Lookup(transducer) = (%d, %v), want (390, true)", val, ok)
	}
	fuzzy := mfst.FuzzyLevenshteinSearch("transduxer", 1)
	if len(fuzzy) == 0 || fuzzy[0].Key != "transducer" || fuzzy[0].Value != 390 {
		t.Fatalf("unexpected fuzzy search result: %+v", fuzzy)
	}

	// Test Tropical WFST composition & Viterbi decoding
	tropComp, tropPath, err := BuildSpellCorrectionWFSTBenchmark(TropicalSemiring)
	if err != nil {
		t.Fatalf("Tropical WFST benchmark: %v", err)
	}
	if !tropComp.CompositionExactVerified || !tropPath.PathCertificateVerified {
		t.Fatalf("Tropical WFST verification failed: comp=%+v path=%+v", tropComp, tropPath)
	}
	// Optimal path: "grph" -> "LEMMA:graph [N]" with weight 0.8 + 0.4 + 0.1 = 1.3
	if math.Abs(tropPath.BestPathWeight-1.3) > 1e-9 {
		t.Fatalf("expected optimal tropical weight 1.3, got %.9f", tropPath.BestPathWeight)
	}

	// Test Log Semiring WFST composition (non-idempotent: proves zero duplicate epsilon paths!)
	logComp, logPath, err := BuildSpellCorrectionWFSTBenchmark(LogSemiring)
	if err != nil {
		t.Fatalf("Log WFST benchmark: %v", err)
	}
	if !logComp.CompositionExactVerified || logComp.SemiringEquivalenceMaxAbsDiff > 1e-12 {
		t.Fatalf("LogSemiring 3-state epsilon-filter failed multiplicity test: %+v", logComp)
	}
	// Path 1 ("graph") = 1.3; Path 2 ("grip") = 0.9 + 0.7 + 1.1 + 0.2 = 2.9
	wantLogSum := -math.Log(math.Exp(-1.3) + math.Exp(-2.9))
	if math.Abs(logPath.TotalSemiringWeight-wantLogSum) > 1e-9 {
		t.Fatalf("expected LogSemiring total weight %.9f, got %.9f", wantLogSum, logPath.TotalSemiringWeight)
	}
}
