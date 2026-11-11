package repair

import (
	"errors"
	"testing"
)

func TestFibonacciAndThueMorseRePairSLG(t *testing.T) {
	req := BuildFibonacciAndThueMorseGrammarBenchmark()
	res, err := Analyze(req)
	if err != nil {
		t.Fatalf("Analyze(fib_thuemorse) failed: %v", err)
	}
	if !res.LosslessRoundTripVerified || !res.AcyclicSLGTopologicalVerified ||
		!res.DigramUniquenessVerified || !res.RandomAccessSlicesExactVerified ||
		!res.GrammarPatternCountVerified {
		t.Fatalf("unexpected Re-Pair SLG certificates: %+v", res)
	}
	if res.CompressionRatio < 8.0 {
		t.Fatalf("expected Fibonacci/Thue-Morse compression ratio >= 8.0x, got %.2fx", res.CompressionRatio)
	}
}

func TestPanGenomeHaplotypeRePairQueries(t *testing.T) {
	req := BuildPanGenomeHaplotypeRePairBenchmark()
	res, err := Analyze(req)
	if err != nil {
		t.Fatalf("Analyze(pangenome) failed: %v", err)
	}
	if !res.LosslessRoundTripVerified || !res.AcyclicSLGTopologicalVerified ||
		!res.DigramUniquenessVerified || !res.RandomAccessSlicesExactVerified ||
		!res.GrammarPatternCountVerified || res.CompressionRatio < 2.5 {
		t.Fatalf("unexpected pan-genome Re-Pair result: %+v", res)
	}
}

func TestRePairValidationErrors(t *testing.T) {
	if _, err := Compress("", 0); !errors.Is(err, ErrEmptyText) {
		t.Fatalf("expected ErrEmptyText, got %v", err)
	}
	g, err := Compress("ABABABA", 0)
	if err != nil {
		t.Fatalf("Compress failed: %v", err)
	}
	if _, err := g.ExtractRange(5, 4); !errors.Is(err, ErrOutOfBounds) {
		t.Fatalf("expected ErrOutOfBounds, got %v", err)
	}
	if _, err := g.CountPattern(""); !errors.Is(err, ErrEmptyPattern) {
		t.Fatalf("expected ErrEmptyPattern, got %v", err)
	}
}
