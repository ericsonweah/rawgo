package fjs_test

import (
	"math/rand"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/fjs"
)

func TestFJSExhaustive1092TernaryPatternsAndLinearWorstCase(t *testing.T) {
	rng := rand.New(rand.NewSource(73513))
	text := make([]byte, 720)
	alphabet := []byte{'a', 'b', 'c'}
	for i := range text {
		text[i] = alphabet[rng.Intn(len(alphabet))]
	}
	// Inject periodic runs to exercise KMP border carry-over thoroughly
	copy(text[120:], []byte(strings.Repeat("abaab", 18)))
	copy(text[360:], []byte(strings.Repeat("a", 60)+"b"))

	var genPatterns func(lenTarget int, prefix []byte)
	checked := 0
	genPatterns = func(lenTarget int, prefix []byte) {
		if len(prefix) == lenTarget {
			pat := string(prefix)
			cf, err := fjs.CompileFJS(pat)
			if err != nil {
				t.Fatalf("CompileFJS(%q): %v", pat, err)
			}
			got, comps, _, _, _, _ := cf.Search(text)
			if comps > 3*len(text)+len(pat) {
				t.Fatalf("pattern %q exceeded 3N+M linear bound: comps=%d N=%d", pat, comps, len(text))
			}

			var want []int
			for i := 0; i <= len(text)-len(pat); i++ {
				if string(text[i:i+len(pat)]) == pat {
					want = append(want, i)
				}
			}
			if len(got) != len(want) {
				t.Fatalf("pattern %q match count mismatch: got %v want %v", pat, got, want)
			}
			for k := range got {
				if got[k] != want[k] {
					t.Fatalf("pattern %q offset #%d mismatch: got %d want %d", pat, k, got[k], want[k])
				}
			}
			checked++
			return
		}
		for _, ch := range alphabet {
			genPatterns(lenTarget, append(prefix, ch))
		}
	}

	for m := 1; m <= 6; m++ {
		genPatterns(m, nil)
	}
	if checked != 1092 {
		t.Fatalf("expected 1092 ternary patterns checked, got %d", checked)
	}

	// Adversarial periodic case a^28 + "ba" in a^2000: P[m-1] == 'a' matches on every alignment,
	// forcing KMP Phase carry-over (`kmpSh > 0`) while staying strictly linear O(n)!
	advText := []byte(strings.Repeat("a", 2000))
	advPat := strings.Repeat("a", 28) + "ba"
	cfAdv, err := fjs.CompileFJS(advPat)
	if err != nil {
		t.Fatalf("CompileFJS(adversarial): %v", err)
	}
	matches, comps, _, kmpSh, _, _ := cfAdv.Search(advText)
	if len(matches) != 0 || comps > 3*len(advText) || kmpSh == 0 {
		t.Fatalf("expected linear KMP protection on a^28ba in a^2000: matches=%d comps=%d kmpShifts=%d", len(matches), comps, kmpSh)
	}
}

func TestFJSPresetsAndDeterminism(t *testing.T) {
	cases := []struct {
		preset      string
		wantVerdict string
		wantSafe    bool
	}{
		{"certified_fjs_clean", "CERTIFIED_FJS_HYBRID_CLEAN", true},
		{"elevated_fjs_drift_warn", "WARN_FJS_DRIFT", false},
		{"critical_fjs_breach", "CRITICAL_FJS_BREACH", false},
	}
	for _, tc := range cases {
		spec := fjs.PresetFJSSpec(tc.preset, "test-"+tc.preset)
		r1, err := fjs.CertifyFJS(spec)
		if err != nil {
			t.Fatalf("CertifyFJS(%s): %v", tc.preset, err)
		}
		r2, err := fjs.CertifyFJS(spec)
		if err != nil {
			t.Fatalf("CertifyFJS(%s) replay: %v", tc.preset, err)
		}
		if r1.Verdict != tc.wantVerdict || r1.GateFJSSafe != tc.wantSafe {
			t.Fatalf("%s: got verdict=%s safe=%v, want %s/%v", tc.preset, r1.Verdict, r1.GateFJSSafe, tc.wantVerdict, tc.wantSafe)
		}
		if !r1.SundayDeltaBoundsOK || !r1.StrongKMPBetaValidOK || !r1.LinearWorstCase3NOK || !r1.BruteForceOracleExactOK {
			t.Fatalf("%s: expected all FJS mathematical proof flags true: %+v", tc.preset, r1)
		}
		if r1.ProofDigestSHA256 != r2.ProofDigestSHA256 || r1.PrimitiveOrdinal != 513 {
			t.Fatalf("%s: non-deterministic digest or wrong ordinal: %+v", tc.preset, r1)
		}
	}
}
