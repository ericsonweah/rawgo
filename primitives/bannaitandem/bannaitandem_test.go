package bannaitandem_test

import (
	"slices"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/bannaitandem"
)

func TestExhaustive8188BinaryWordsAndFibonacciRunsAndMUS(t *testing.T) {
	count := 0
	for n := 2; n <= 12; n++ {
		limit := 1 << n
		buf := make([]byte, n)
		for mask := 0; mask < limit; mask++ {
			for bit := 0; bit < n; bit++ {
				if (mask>>(n-1-bit))&1 == 1 {
					buf[bit] = 'b'
				} else {
					buf[bit] = 'a'
				}
			}
			count++
			gotRuns := bannaitandem.ComputeLyndonMaximalRuns(buf)
			wantRuns := bannaitandem.BruteForceMaximalRuns(buf)
			if len(gotRuns) >= n {
				t.Fatalf("word %q violated rho(n) < n: got %d runs", string(buf), len(gotRuns))
			}
			if !slices.Equal(gotRuns, wantRuns) {
				t.Fatalf("runs mismatch on %q: got=%v want=%v", string(buf), gotRuns, wantRuns)
			}
			gotMUS := bannaitandem.ComputeMinimalUniqueSubstrings(buf)
			wantMUS := bannaitandem.BruteForceMinimalUniqueSubstrings(buf)
			if len(gotMUS) > n || !slices.Equal(gotMUS, wantMUS) {
				t.Fatalf("MUS mismatch on %q: got=%v want=%v", string(buf), gotMUS, wantMUS)
			}
		}
	}
	if count != 8188 {
		t.Fatalf("expected 8188 binary words for n=2..12, got %d", count)
	}

	fPrev := "b"
	fCur := "a"
	for k := 3; k <= 11; k++ {
		fNext := fCur + fPrev
		fPrev, fCur = fCur, fNext
		b := []byte(fCur)
		gotRuns := bannaitandem.ComputeLyndonMaximalRuns(b)
		wantRuns := bannaitandem.BruteForceMaximalRuns(b)
		if len(gotRuns) >= len(b) || !slices.Equal(gotRuns, wantRuns) {
			t.Fatalf("Fibonacci F_%d runs mismatch: len=%d got=%d want=%d", k, len(b), len(gotRuns), len(wantRuns))
		}
		gotMUS := bannaitandem.ComputeMinimalUniqueSubstrings(b)
		wantMUS := bannaitandem.BruteForceMinimalUniqueSubstrings(b)
		if !slices.Equal(gotMUS, wantMUS) {
			t.Fatalf("Fibonacci F_%d MUS mismatch", k)
		}
	}
}

func TestPresetsAndOrdinal587(t *testing.T) {
	if bannaitandem.PrimitiveOrdinal != 587 {
		t.Fatalf("expected ordinal 587, got %d", bannaitandem.PrimitiveOrdinal)
	}
	cases := []struct {
		preset   string
		verdict  string
		gateSafe bool
	}{
		{"clean_bannai_tandem_mus_traces", "CLEAN", true},
		{"degraded_bannai_tandem_mild_drift", "MILD_RUN_DRIFT", true},
		{"adversarial_bannai_tandem_run_storm", "RUN_STORM_BREACH", false},
	}
	for _, tc := range cases {
		rep, err := bannaitandem.ScanBannaiTandem(
			bannaitandem.PresetBannaiTandemSpec(tc.preset, "test-"+tc.preset),
		)
		if err != nil {
			t.Fatalf("ScanBannaiTandem(%s): %v", tc.preset, err)
		}
		if rep.Verdict != tc.verdict || rep.GateBannaiTandemSafe != tc.gateSafe {
			t.Fatalf("preset %s: got %s/%v, want %s/%v",
				tc.preset, rep.Verdict, rep.GateBannaiTandemSafe, tc.verdict, tc.gateSafe)
		}
		if !rep.BannaiBoundAllOK || !rep.ExponentSumBoundAllOK || !rep.OracleExactAllOK {
			t.Fatalf("preset %s failed invariants: %+v", tc.preset, rep)
		}
	}
}
