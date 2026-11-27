package reversecolussi_test

import (
	"bytes"
	"math/rand"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/reversecolussi"
)

func TestExhaustiveTernaryPatterns1092AndLinear2NBound(t *testing.T) {
	rng := rand.New(rand.NewSource(5172026))
	alpha := []byte{'a', 'b', 'c'}
	texts := make([][]byte, 8)
	texts[0] = bytes.Repeat([]byte("a"), 180)
	texts[1] = bytes.Repeat([]byte("ab"), 95)
	texts[2] = bytes.Repeat([]byte("aab"), 70)
	texts[3] = bytes.Repeat([]byte("abacaba"), 30)
	for ti := 4; ti < len(texts); ti++ {
		buf := make([]byte, 220)
		for i := range buf {
			buf[i] = alpha[rng.Intn(len(alpha))]
		}
		texts[ti] = buf
	}

	var gen func(prefix []byte, targetLen int)
	count := 0
	gen = func(prefix []byte, targetLen int) {
		if len(prefix) == targetLen {
			count++
			rc, err := reversecolussi.Compile(prefix)
			if err != nil {
				t.Fatalf("Compile(%q): %v", string(prefix), err)
			}
			for _, txt := range texts {
				st := rc.Search(txt)
				if st.ByteComparisons > 2*len(txt) {
					t.Fatalf("pattern %q exceeded 2N bound: comps=%d > %d", string(prefix), st.ByteComparisons, 2*len(txt))
				}
				var want []int
				for i := 0; i <= len(txt)-len(prefix); i++ {
					if bytes.Equal(txt[i:i+len(prefix)], prefix) {
						want = append(want, i)
					}
				}
				if len(st.Matches) != len(want) {
					t.Fatalf("pattern %q match count mismatch: got %v want %v", string(prefix), st.Matches, want)
				}
				for idx := range want {
					if st.Matches[idx] != want[idx] {
						t.Fatalf("pattern %q match[%d] = %d, want %d", string(prefix), idx, st.Matches[idx], want[idx])
					}
				}
			}
			return
		}
		for _, ch := range alpha {
			gen(append(prefix, ch), targetLen)
		}
	}
	for m := 1; m <= 6; m++ {
		gen(nil, m)
	}
	if count != 1092 {
		t.Fatalf("expected 1092 ternary patterns, tested %d", count)
	}
}

func TestAdversarialPeriodicPatternsAndPresets(t *testing.T) {
	txt := bytes.Repeat([]byte("a"), 2000)
	for _, patStr := range []string{
		strings.Repeat("a", 28) + "ba",
		"ba" + strings.Repeat("a", 28),
		strings.Repeat("a", 30),
	} {
		rc, err := reversecolussi.Compile([]byte(patStr))
		if err != nil {
			t.Fatalf("Compile(%q): %v", patStr, err)
		}
		st := rc.Search(txt)
		if st.ByteComparisons > 2*len(txt) {
			t.Fatalf("adversarial pattern %q comps=%d > 2N=%d", patStr, st.ByteComparisons, 2*len(txt))
		}
	}

	clean, err := reversecolussi.CertifyReverseColussi(reversecolussi.PresetReverseColussiSpec("certified_reversecolussi_clean", "clean-rc"))
	if err != nil || !clean.GateReverseColussiSafe || clean.Verdict != reversecolussi.VerdictCertifiedReverseColussiClean || clean.PrimitiveOrdinal != 517 {
		t.Fatalf("unexpected clean report: %+v err=%v", clean, err)
	}
	warn, err := reversecolussi.CertifyReverseColussi(reversecolussi.PresetReverseColussiSpec("elevated_reversecolussi_drift_warn", "warn-rc"))
	if err != nil || !warn.GateReverseColussiSafe || warn.Verdict != reversecolussi.VerdictWarnReverseColussiDrift {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}
	breach, err := reversecolussi.CertifyReverseColussi(reversecolussi.PresetReverseColussiSpec("critical_reversecolussi_breach", "breach-rc"))
	if err != nil || breach.GateReverseColussiSafe || breach.Verdict != reversecolussi.VerdictCriticalReverseColussiBreach {
		t.Fatalf("unexpected breach report: %+v err=%v", breach, err)
	}
}
