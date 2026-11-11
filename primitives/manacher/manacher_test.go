package manacher

import (
	"math/rand"
	"testing"
)

func TestCRISPRPalindromeBenchmarkAndEertreeConservation(t *testing.T) {
	req := BuildCRISPRInvertedRepeatPalindromeBenchmark()
	res, err := Analyze(req)
	if err != nil {
		t.Fatalf("Analyze failed: %v", err)
	}
	if !res.CenterRadiiExactVerified || !res.EertreeMultiplicitySumVerified || !res.RichnessBoundVerified || !res.MinPartitionExactVerified {
		t.Fatalf("verification certificates failed: %+v", res)
	}
	if len(res.QueryAnswers) != 3 || res.QueryAnswers[0] != false || res.QueryAnswers[1] != true || res.QueryAnswers[2] != true {
		t.Fatalf("unexpected O(1) range query answers: %v", res.QueryAnswers)
	}
	if res.LongestPalindromeLength < 21 {
		t.Fatalf("expected long dyad repeat palindrome >= 21 bp, got %d (%q)", res.LongestPalindromeLength, res.LongestPalindrome)
	}
}

func TestDroubayJustinPirilloRichWordsAndUTF8(t *testing.T) {
	// Every episturmian / Zimin word "abacabadabacabae" is palindromically rich: |Pal(w)| == |w| == 16.
	res, err := Analyze(AnalyzeRequest{Text: "abacabadabacabae", VerifyOracle: true})
	if err != nil {
		t.Fatalf("Analyze rich word failed: %v", err)
	}
	if !res.IsRichWord || res.NumDistinctPalindromes != 16 {
		t.Fatalf("expected rich word with 16 distinct non-empty palindromes, got %d (rich=%v)", res.NumDistinctPalindromes, res.IsRichWord)
	}
	if !res.CenterRadiiExactVerified || !res.EertreeMultiplicitySumVerified || !res.MinPartitionExactVerified {
		t.Fatalf("rich word certificates failed: %+v", res)
	}

	// Non-rich word: "aabaaab" or "011001" — wait: "abca" has 4; classic non-rich word of length 8: "00101100" -> check!
	utfRes, err := Analyze(AnalyzeRequest{Text: "αβγαββα", VerifyOracle: true})
	if err != nil {
		t.Fatalf("Analyze UTF-8 failed: %v", err)
	}
	if utfRes.RuneLength != 7 || utfRes.LongestPalindrome != "αββα" || !utfRes.EertreeMultiplicitySumVerified || !utfRes.MinPartitionExactVerified {
		t.Fatalf("unexpected UTF-8 palindrome result: %+v", utfRes)
	}
}

func TestRandomizedSeriesLinkPartitionAgainstQuadraticOracle(t *testing.T) {
	rng := rand.New(rand.NewSource(20261110))
	alphabets := [][]rune{
		{'a', 'b'},
		{'a', 'b', 'c'},
		{'0', '1', '2', '3'},
	}
	for trial := 0; trial < 120; trial++ {
		alpha := alphabets[trial%len(alphabets)]
		length := 1 + rng.Intn(140)
		buf := make([]rune, length)
		for i := range buf {
			buf[i] = alpha[rng.Intn(len(alpha))]
		}
		res, err := Analyze(AnalyzeRequest{
			Text:         string(buf),
			VerifyOracle: true,
		})
		if err != nil {
			t.Fatalf("trial %d Analyze error: %v", trial, err)
		}
		if !res.CenterRadiiExactVerified || !res.EertreeMultiplicitySumVerified || !res.RichnessBoundVerified || !res.MinPartitionExactVerified {
			t.Fatalf("trial %d (%q) failed certificates: %+v", trial, string(buf), res)
		}
	}
}

func TestEmptyStringAndBoundsError(t *testing.T) {
	res, err := Analyze(AnalyzeRequest{Text: ""})
	if err != nil {
		t.Fatalf("empty string failed: %v", err)
	}
	if res.RuneLength != 0 || res.MinPartitionCount != 0 || res.NumDistinctPalindromes != 0 || !res.IsRichWord {
		t.Fatalf("unexpected empty string result: %+v", res)
	}
	if _, err := Analyze(AnalyzeRequest{
		Text:    "aba",
		Queries: []SubstringQuery{{Start: 2, End: 5}},
	}); err == nil {
		t.Fatalf("expected ErrInvalidRange on out-of-bounds query")
	}
}
