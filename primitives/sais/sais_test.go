package sais

import (
	"math/rand"
	"testing"
)

func TestSAISInducedSortingRecursionLCPAndRMQ(t *testing.T) {
	// 1. Repetitive Fibonacci + genomic benchmark (exercises recursive LMS naming)
	res, err := BuildIndex(BuildRepetitiveGenomicSAISBenchmark())
	if err != nil {
		t.Fatalf("BuildIndex failed: %v", err)
	}
	if res.RecursionDepth < 1 {
		t.Fatalf("expected recursive SA-IS reduction (depth >= 1), got %d", res.RecursionDepth)
	}
	if !res.PermutationAndSentinelVerified || !res.StrictLexicographicAndLCPVerified ||
		!res.RMQLongestCommonExtensionVerified || !res.PatternSearchExactMatchVerified {
		t.Fatalf("expected all SA-IS formal certificates true, got %+v", res)
	}

	// 2. Classic "banana" distinct substrings check: 6*7/2 - (1 + 3 + 0 + 0 + 2) = 21 - 6 = 15
	ban, err := BuildIndex(IndexRequest{Text: "banana", Patterns: []string{"ana", "na", "ban"}})
	if err != nil {
		t.Fatalf("banana BuildIndex failed: %v", err)
	}
	if ban.DistinctSubstrings != 15 || ban.LongestRepeatedSubstring != "ana" || !ban.StrictLexicographicAndLCPVerified {
		t.Fatalf("unexpected banana SA-IS metrics: distinct=%d lrs=%q res=%+v", ban.DistinctSubstrings, ban.LongestRepeatedSubstring, ban)
	}

	// 3. Binary strings containing embedded 0x00 NUL bytes + 100 randomized adversarial trials over small alphabets
	nulPayload := []byte{0x00, 0x01, 0x00, 0x00, 0x01, 0x00, 0x01, 0x00}
	nulRes, err := BuildIndex(IndexRequest{Payload: nulPayload})
	if err != nil || !nulRes.StrictLexicographicAndLCPVerified || !nulRes.RMQLongestCommonExtensionVerified {
		t.Fatalf("embedded NUL byte SA-IS failed: err=%v res=%+v", err, nulRes)
	}

	rng := rand.New(rand.NewSource(20261110))
	for trial := 0; trial < 100; trial++ {
		length := 1 + rng.Intn(180)
		alpha := 1 + rng.Intn(4) // small alphabet {0..alpha-1} maximizes S/L/LMS ties and deep recursion
		buf := make([]byte, length)
		for i := range buf {
			buf[i] = byte(rng.Intn(alpha))
		}
		r, err := BuildIndex(IndexRequest{
			Payload:  buf,
			LCEQuery: []LCEPair{{I: 0, J: length / 2}, {I: length / 3, J: (2 * length) / 3}},
		})
		if err != nil || !r.PermutationAndSentinelVerified || !r.StrictLexicographicAndLCPVerified || !r.RMQLongestCommonExtensionVerified {
			t.Fatalf("random SA-IS trial %d (len=%d alpha=%d) failed: err=%v res=%+v", trial, length, alpha, err, r)
		}
	}
}
