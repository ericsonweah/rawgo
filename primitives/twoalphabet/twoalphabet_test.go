package twoalphabet_test

import (
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/twoalphabet"
)

func TestTwoAlphabetExhaustiveTernaryAndZeroAlloc(t *testing.T) {
	if twoalphabet.PrimitiveOrdinal != 541 {
		t.Fatalf("expected ordinal 541, got %d", twoalphabet.PrimitiveOrdinal)
	}

	// Build de Bruijn-like rich ternary corpus of length 240.
	corpus := strings.Repeat("abaababaacabbabccabcabaaabbbcccabacaba", 6)
	alpha := []byte{'a', 'b', 'c'}

	totalChecked := 0
	var gen func(buf []byte, targetLen int)
	gen = func(buf []byte, targetLen int) {
		if len(buf) == targetLen {
			pat := string(buf)
			cp, err := twoalphabet.Compile(pat)
			if err != nil {
				t.Fatalf("Compile(%q): %v", pat, err)
			}
			var got []int
			mCnt, _, _, comps := cp.ScanZeroAlloc(corpus, func(pos int) {
				got = append(got, pos)
			})
			var want []int
			for i := 0; i+len(pat) <= len(corpus); i++ {
				if corpus[i:i+len(pat)] == pat {
					want = append(want, i)
				}
			}
			if mCnt != len(want) || len(got) != len(want) {
				t.Fatalf("pattern %q count mismatch: got=%v want=%v", pat, got, want)
			}
			for idx := range got {
				if got[idx] != want[idx] {
					t.Fatalf("pattern %q pos[%d] mismatch: got=%d want=%d", pat, idx, got[idx], want[idx])
				}
			}
			if comps > 2*len(corpus)-len(pat)+1 {
				t.Fatalf("pattern %q exceeded 2N-m+1 bound: comps=%d N=%d", pat, comps, len(corpus))
			}
			totalChecked++
			return
		}
		for _, ch := range alpha {
			gen(append(buf, ch), targetLen)
		}
	}
	for m := 1; m <= 6; m++ {
		gen(make([]byte, 0, m), m)
	}
	if totalChecked != 1092 {
		t.Fatalf("expected 1092 ternary patterns m=1..6, checked %d", totalChecked)
	}

	cp, err := twoalphabet.Compile("abacaba")
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	allocs := testing.AllocsPerRun(50, func() {
		_, _, _, _ = cp.ScanZeroAlloc(corpus, nil)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 heap allocs during ScanZeroAlloc, got %.2f", allocs)
	}
}

func TestTwoAlphabetPresets(t *testing.T) {
	for _, tc := range []struct {
		preset  string
		verdict string
		safe    bool
	}{
		{"clean_ordered_seccomp_stream", "PASS", true},
		{"warn_ptrace_attach_probe", "WARN_TWOALPHABET_PTRACE_DRIFT", false},
		{"breach_bpf_prog_load_escape", "BLOCK_TWOALPHABET_BPF_ESCAPE", false},
	} {
		rep, err := twoalphabet.CertifyTwoAlphabet(twoalphabet.PresetTwoAlphabetSpec(tc.preset, "test-"+tc.preset))
		if err != nil {
			t.Fatalf("CertifyTwoAlphabet(%s): %v", tc.preset, err)
		}
		if rep.Verdict != tc.verdict || rep.GateTwoAlphabetSafe != tc.safe || !rep.LinearTwoNBoundProvenOK || !rep.CriticalFactorizationProvenOK || !rep.BruteForceOracleExactOK {
			t.Fatalf("unexpected report for %s: %+v", tc.preset, rep)
		}
	}
}
