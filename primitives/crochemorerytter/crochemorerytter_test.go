package crochemorerytter_test

import (
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/crochemorerytter"
)

func TestCrochemoreRytterExhaustiveTernaryPrefixCubesAndZeroAlloc(t *testing.T) {
	if crochemorerytter.PrimitiveOrdinal != 545 {
		t.Fatalf("expected ordinal 545, got %d", crochemorerytter.PrimitiveOrdinal)
	}
	corpus := strings.Repeat("aaabaaabaaababaababaacabbabccabcabaaabbbccc", 6)
	alpha := []byte{'a', 'b', 'c'}
	checked := 0
	var gen func(buf []byte, m int)
	gen = func(buf []byte, m int) {
		if len(buf) == m {
			pat := string(buf)
			cp, err := crochemorerytter.Compile(pat)
			if err != nil || !cp.CubeGrowthValidOK {
				t.Fatalf("Compile(%q): cp=%+v err=%v", pat, cp, err)
			}
			var got []int
			mCnt, _, _, comps := cp.ScanZeroAlloc(corpus, func(pos int) { got = append(got, pos) })
			var want []int
			for i := 0; i+m <= len(corpus); i++ {
				if corpus[i:i+m] == pat {
					want = append(want, i)
				}
			}
			if mCnt != len(want) || comps > 2*len(corpus)-m+1 {
				t.Fatalf("pattern %q mismatch: mCnt=%d want=%d comps=%d", pat, mCnt, len(want), comps)
			}
			for i := range got {
				if got[i] != want[i] {
					t.Fatalf("pattern %q pos[%d] mismatch", pat, i)
				}
			}
			checked++
			return
		}
		for _, ch := range alpha {
			gen(append(buf, ch), m)
		}
	}
	for m := 1; m <= 6; m++ {
		gen(make([]byte, 0, m), m)
	}
	if checked != 1092 {
		t.Fatalf("expected 1092 patterns, checked %d", checked)
	}

	// Verify nested prefix cubes on "aaabaaabaaab" (p=1 cube "aaa" and p=4 cube "aaabaaabaaab")
	cpCube, err := crochemorerytter.Compile("aaabaaabaaab")
	if err != nil || len(cpCube.PrefixCubes) < 2 || !cpCube.CubeGrowthValidOK {
		t.Fatalf("expected >=2 nested prefix cubes on aaabaaabaaab, got %+v err=%v", cpCube, err)
	}
	allocs := testing.AllocsPerRun(50, func() {
		_, _, _, _ = cpCube.ScanZeroAlloc(corpus, nil)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 heap allocs in ScanZeroAlloc, got %.2f", allocs)
	}
}

func TestCrochemoreRytterPresets(t *testing.T) {
	for _, tc := range []struct {
		preset  string
		verdict string
		safe    bool
	}{
		{"clean_prefix_cube_lsm", "PASS", true},
		{"warn_userns_clone_cube_drift", "WARN_CROCHEMORERYTTER_USERNS_DRIFT", false},
		{"breach_kexec_file_load_escape", "BLOCK_CROCHEMORERYTTER_KEXEC_ESCAPE", false},
	} {
		rep, err := crochemorerytter.CertifyCrochemoreRytter(crochemorerytter.PresetCrochemoreRytterSpec(tc.preset, "cry-"+tc.preset))
		if err != nil || rep.Verdict != tc.verdict || rep.GateCrochemoreRytterSafe != tc.safe || !rep.LogPhiCubeLemmaProvenOK || !rep.BruteForceOracleExactOK {
			t.Fatalf("unexpected report for %s: %+v err=%v", tc.preset, rep, err)
		}
	}
}
