package lyndon

import (
	"math/rand"
	"testing"
)

func TestDeBruijnNecklaceAndPlasmidRotationBenchmark(t *testing.T) {
	req := BuildDeBruijnAndPlasmidLyndonBenchmark()
	res, err := Analyze(req)
	if err != nil {
		t.Fatalf("Analyze failed: %v", err)
	}
	if res.RuneLength != 64 {
		t.Fatalf("expected 4^3 = 64 bp De Bruijn necklace, got %d", res.RuneLength)
	}
	// Since db was rotated left by 19, rotating left by 64 - 19 = 45 restores canonical Lyndon word db!
	if res.MinimalRotationOffset != 45 {
		t.Fatalf("expected MinimalRotationOffset=45, got %d", res.MinimalRotationOffset)
	}
	if !res.IsPrimitiveNecklace || !res.ChenFoxLyndonUniqueVerified || !res.BoothDuvalRotationVerified ||
		!res.ZArrayExactLCPVerified || !res.PatternMatchesExactVerified {
		t.Fatalf("verification certificates failed: %+v", res)
	}

	// Verify that the circular De Bruijn sequence B(4, 3) contains all 64 distinct DNA 3-mers exactly once!
	canonRunes := []rune(res.CanonicalNecklace)
	wrap := append(append([]rune(nil), canonRunes...), canonRunes[:2]...)
	seen := make(map[string]bool, 64)
	for i := 0; i < 64; i++ {
		seen[string(wrap[i:i+3])] = true
	}
	if len(seen) != 64 {
		t.Fatalf("expected all 64 distinct DNA 3-mers in De Bruijn necklace, got %d", len(seen))
	}
}

func TestRandomizedDuvalBoothAndZArrayInvariants(t *testing.T) {
	rng := rand.New(rand.NewSource(20261110))
	alphas := [][]rune{
		{'0', '1'},
		{'a', 'b', 'c'},
		{'α', 'β', 'γ', 'δ'},
	}
	for trial := 0; trial < 120; trial++ {
		al := alphas[trial%len(alphas)]
		n := 1 + rng.Intn(120)
		buf := make([]rune, n)
		for i := range buf {
			buf[i] = al[rng.Intn(len(al))]
		}
		pat := string(buf[:1+rng.Intn(minInt(5, n))])
		res, err := Analyze(AnalyzeRequest{
			Text:         string(buf),
			Patterns:     []string{pat},
			VerifyOracle: true,
		})
		if err != nil {
			t.Fatalf("trial %d failed: %v", trial, err)
		}
		if !res.ChenFoxLyndonUniqueVerified || !res.BoothDuvalRotationVerified ||
			!res.ZArrayExactLCPVerified || !res.PatternMatchesExactVerified {
			t.Fatalf("trial %d (%q) failed certificates: %+v", trial, string(buf), res)
		}
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
