package allauzenraffinot

import (
	"math/rand/v2"
	"slices"
	"testing"
)

func TestExhaustiveTernaryBOMOracle1092Patterns(t *testing.T) {
	// Build a rich 420-byte ternary corpus covering periodic, De Bruijn-like, and random runs.
	rng := rand.New(rand.NewPCG(597, 2001))
	text := make([]byte, 420)
	alpha := []byte{'a', 'b', 'c'}
	for i := range text {
		text[i] = alpha[rng.IntN(len(alpha))]
	}

	totalPatterns := 0
	var gotBuf []int
	for m := 1; m <= 6; m++ {
		count := 1
		for range m {
			count *= 3
		}
		pat := make([]byte, m)
		for mask := 0; mask < count; mask++ {
			x := mask
			for idx := 0; idx < m; idx++ {
				pat[idx] = alpha[x%3]
				x /= 3
			}
			totalPatterns++

			bom, err := BuildReverseFactorOracle(pat)
			if err != nil {
				t.Fatalf("BuildReverseFactorOracle(%q): %v", pat, err)
			}
			if bom.StateCount() != m+1 {
				t.Fatalf("pattern %q: StateCount=%d, want %d", pat, bom.StateCount(), m+1)
			}
			if bom.TransitionCount() > max(1, 2*m-1) {
				t.Fatalf("pattern %q: TransitionCount=%d exceeds 2m-1=%d", pat, bom.TransitionCount(), 2*m-1)
			}
			if !bom.VerifyFactorInclusion() {
				t.Fatalf("pattern %q failed Factor-Oracle inclusion Fact(P^R) <= L(Oracle(P^R))", pat)
			}

			gotBuf = gotBuf[:0]
			gotBuf, _, _ = bom.SearchAllInto(text, gotBuf)
			want := NaiveFindAll(text, pat)
			if !slices.Equal(gotBuf, want) {
				t.Fatalf("pattern %q mismatch: got %v, want %v", pat, gotBuf, want)
			}
		}
	}
	if totalPatterns != 1092 {
		t.Fatalf("expected 1,092 ternary patterns m=1..6, checked %d", totalPatterns)
	}
}

func TestZeroScanHeapAllocsAndSublinearRatio(t *testing.T) {
	pat := []byte("rawxforge-stage-verified-v98")
	bom, err := BuildReverseFactorOracle(pat)
	if err != nil {
		t.Fatalf("BuildReverseFactorOracle: %v", err)
	}
	rng := rand.New(rand.NewPCG(94, 597))
	text := make([]byte, 8192)
	for i := range text {
		text[i] = byte('a' + rng.IntN(26))
	}
	copy(text[2048:], pat)
	copy(text[6144:], pat)

	allocs := testing.AllocsPerRun(100, func() {
		matches, _, _ := bom.SearchCountAndStats(text)
		if matches != 2 {
			t.Fatalf("expected 2 matches, got %d", matches)
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 heap allocs during BOM scan, got %.2f", allocs)
	}
	_, insp, _ := bom.SearchCountAndStats(text)
	if float64(insp)/float64(len(text)) >= 0.45 {
		t.Fatalf("expected sublinear average BOM inspection ratio < 0.45, got %.3f (%d/%d)",
			float64(insp)/float64(len(text)), insp, len(text))
	}
}

func TestPresetsCertifyAllauzenRaffinot(t *testing.T) {
	clean, err := CertifyAllauzenRaffinot(PresetAllauzenRaffinotSpec("clean_bom_factor_oracle", "test-clean"))
	if err != nil || !clean.GateAllauzenRaffinotSafe || clean.Verdict != "BOM_ORACLE_VERIFIED" || clean.PrimitiveOrdinal != 597 {
		t.Fatalf("unexpected clean report: %+v err=%v", clean, err)
	}
	warn, err := CertifyAllauzenRaffinot(PresetAllauzenRaffinotSpec("drift_bom_sysctl_warn", "test-warn"))
	if err != nil || warn.GateAllauzenRaffinotSafe || warn.Verdict != "BOM_ADVISORY_WARN" {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}
	breach, err := CertifyAllauzenRaffinot(PresetAllauzenRaffinotSpec("breach_bom_rootkit_critical", "test-breach"))
	if err != nil || breach.GateAllauzenRaffinotSafe || breach.Verdict != "BOM_CRITICAL_BREACH" {
		t.Fatalf("unexpected breach report: %+v err=%v", breach, err)
	}
}
