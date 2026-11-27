package bannaistirling_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/bannaistirling"
)

func TestBannaiStirlingExhaustiveBinaryWordsAndFibonacciGammaTwo(t *testing.T) {
	if bannaistirling.PrimitiveOrdinal != 547 {
		t.Fatalf("expected ordinal 547, got %d", bannaistirling.PrimitiveOrdinal)
	}

	// Exhaustively verify Kempa-Prezza bounds across all 2,044 binary words of length N=2..10.
	checked := 0
	for n := 2; n <= 10; n++ {
		total := 1 << n
		buf := make([]byte, n)
		for mask := 0; mask < total; mask++ {
			for b := 0; b < n; b++ {
				if (mask>>b)&1 == 1 {
					buf[b] = 'b'
				} else {
					buf[b] = 'a'
				}
			}
			rep, err := bannaistirling.ScanBannaiStirling(bannaistirling.BannaiStirlingSpec{
				ScannerName:     "bin-attractor",
				Preset:          "custom",
				AnomalyScoreCap: 100,
				Streams:         []bannaistirling.TraceStreamSpec{{StreamID: "w", Trace: string(buf), Severity: "info"}},
			})
			if err != nil || !rep.KempaPrezzaTheoremOK || !rep.AllSubstringsSpannedOK || !rep.ExactMinimalityProvenOK {
				t.Fatalf("word %q failed attractor invariants: %+v err=%v", string(buf), rep, err)
			}
			checked++
		}
	}
	if checked != 2044 {
		t.Fatalf("expected 2044 binary words checked, got %d", checked)
	}

	// Famous Kempa-Prezza Theorem: every standard Sturmian / Fibonacci word of length >= 2 has gamma(F_k) == 2!
	fPrev, fCur := "b", "ab"
	for k := 3; k <= 8; k++ {
		fPrev, fCur = fCur, fCur+fPrev
		pts, _, _, err := bannaistirling.ExactMinimumStringAttractor(fCur)
		if err != nil || len(pts) != 2 || !bannaistirling.VerifyStringAttractor(fCur, pts) {
			t.Fatalf("expected Fibonacci word %q to have minimum string attractor gamma == 2, got pts=%v err=%v", fCur, pts, err)
		}
	}
}

func TestBannaiStirlingPresets(t *testing.T) {
	for _, tc := range []struct {
		preset  string
		verdict string
		safe    bool
	}{
		{"clean_high_entropy_attractor", "PASS", true},
		{"warn_repetitive_attractor_collapse", "WARN_BANNAISTIRLING_ATTRACTOR_COLLAPSE", false},
		{"storm_degenerate_lz_attractor", "BLOCK_BANNAISTIRLING_LZ_STORM", false},
	} {
		rep, err := bannaistirling.ScanBannaiStirling(bannaistirling.PresetBannaiStirlingSpec(tc.preset, "bst-"+tc.preset))
		if err != nil || rep.Verdict != tc.verdict || rep.GateBannaiStirlingSafe != tc.safe || !rep.KempaPrezzaTheoremOK {
			t.Fatalf("unexpected report for %s: %+v err=%v", tc.preset, rep, err)
		}
	}
}
