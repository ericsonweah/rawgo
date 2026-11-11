package bitap

import (
	"errors"
	"testing"
)

func TestCRISPROffTargetAndMyersAgreement(t *testing.T) {
	req := BuildCRISPROffTargetGuideBitapBenchmark()
	res, err := Search(req)
	if err != nil {
		t.Fatalf("Search(CRISPR) failed: %v", err)
	}
	if len(res.Hits) < 2 || res.MinSemiGlobalDistance != 0 ||
		!res.BitapMatchesMyersVerified || !res.WagnerFischerExactVerified || !res.OptimalAlignmentReconstructedVerified {
		t.Fatalf("unexpected CRISPR Bitap/Myers result: %+v", res)
	}
}

func TestMultiWordOver64BitsAndHammingMode(t *testing.T) {
	req := BuildMultiWordLongReadSeedBitapBenchmark()
	res, err := Search(req)
	if err != nil {
		t.Fatalf("Search(MultiWordLongReadSeed) failed: %v", err)
	}
	if res.WordBlocks64 != 2 || len(res.Hits) == 0 || res.MinSemiGlobalDistance > 4 ||
		!res.BitapMatchesMyersVerified || !res.WagnerFischerExactVerified || !res.OptimalAlignmentReconstructedVerified {
		t.Fatalf("unexpected multi-word >64-bit Bitap/Myers result: %+v", res)
	}

	// Verify Hamming k-mismatch mode.
	hamRes, err := Search(SearchRequest{
		Text:         "AAACCCTTTAAACCGTTTAAACCATTT",
		Pattern:      "AAACCCTTT",
		MaxDistance:  1,
		Metric:       "hamming",
		VerifyOracle: true,
	})
	if err != nil {
		t.Fatalf("Search(hamming) failed: %v", err)
	}
	if len(hamRes.Hits) != 3 || !hamRes.BitapMatchesMyersVerified || !hamRes.OptimalAlignmentReconstructedVerified {
		t.Fatalf("unexpected Hamming Bitap result: %+v", hamRes)
	}
}

func TestBitapValidationErrors(t *testing.T) {
	if _, err := Search(SearchRequest{Text: "abc", Pattern: ""}); !errors.Is(err, ErrEmptyPattern) {
		t.Fatalf("expected ErrEmptyPattern, got %v", err)
	}
	if _, err := Search(SearchRequest{Text: "abc", Pattern: "a", MaxDistance: -1}); !errors.Is(err, ErrInvalidMaxDist) {
		t.Fatalf("expected ErrInvalidMaxDist, got %v", err)
	}
	if _, err := Search(SearchRequest{Text: "abc", Pattern: "a", Metric: "cosine"}); !errors.Is(err, ErrInvalidMetric) {
		t.Fatalf("expected ErrInvalidMetric, got %v", err)
	}
}
