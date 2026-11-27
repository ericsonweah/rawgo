package bannai_test

import (
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/bannai"
)

func isLyndonBrute(w []byte, invert bool) bool {
	m := len(w)
	if m == 0 {
		return false
	}
	if m == 1 {
		return true
	}
	for k := 1; k < m; k++ {
		suf := w[k:]
		// w must be strictly smaller than suf under order
		cmp := 0
		for i := 0; i < len(suf); i++ {
			a, b := w[i], suf[i]
			if a != b {
				if !invert {
					if a < b {
						cmp = -1
					} else {
						cmp = 1
					}
				} else {
					if a > b {
						cmp = -1
					} else {
						cmp = 1
					}
				}
				break
			}
		}
		if cmp == 0 {
			// w starts with suf, so len(w) > len(suf) => suf < w (since EOF is smallest)!
			return false
		}
		if cmp > 0 {
			return false
		}
	}
	return true
}

func TestBannaiExhaustiveAll3279TernaryStringsAndLyndonArray(t *testing.T) {
	alpha := []byte{'a', 'b', 'c'}
	tested := 0

	var gen func(cur []byte, maxN int)
	gen = func(cur []byte, maxN int) {
		if len(cur) > 0 {
			tested++
			// Check Lyndon arrays directly on lengths <= 5
			if len(cur) <= 5 {
				for _, inv := range []bool{false, true} {
					gotEll := bannai.ComputeLyndonArray(cur, inv)
					for i := 0; i < len(cur); i++ {
						wantLen := 1
						for l := 2; i+l <= len(cur); l++ {
							if isLyndonBrute(cur[i:i+l], inv) {
								wantLen = l
							}
						}
						if gotEll[i] != wantLen {
							t.Fatalf("LyndonArray(%q, inv=%v) at %d: got %d want %d", string(cur), inv, i, gotEll[i], wantLen)
						}
					}
				}
			}
			rep, err := bannai.ScanBannai(bannai.BannaiSpec{
				ScannerName:     "ternary-exhaustive",
				Preset:          "custom",
				Payload:         string(cur),
				AnomalyScoreCap: 1000.0,
				Motifs:          []bannai.BannaiMotifRule{{MotifID: "M1", Pattern: "a", Severity: "info", AnomalyWeight: 0.1}},
			})
			if err != nil {
				t.Fatalf("ScanBannai(%q): %v", string(cur), err)
			}
			if !rep.ComplementaryUnitLyndonOK || !rep.BannaiRhoStrictLessNOK || !rep.RunsSetOracleExactOK {
				t.Fatalf("Bannai invariants failed on %q: %+v", string(cur), rep)
			}
		}
		if len(cur) == maxN {
			return
		}
		for _, ch := range alpha {
			gen(append(cur, ch), maxN)
		}
	}
	gen(nil, 7)
	if tested != 3279 {
		t.Fatalf("expected 3279 ternary strings, tested %d", tested)
	}
}

func TestBannaiFibonacciUnaryAndPresets(t *testing.T) {
	fPrev, fCur := "b", "a"
	for step := 0; step < 9; step++ {
		fPrev, fCur = fCur, fCur+fPrev
	}
	for _, s := range []string{fCur, strings.Repeat("z", 120), "abaababaabaababaababa"} {
		rep, err := bannai.ScanBannai(bannai.BannaiSpec{
			ScannerName:     "fib-unary",
			Preset:          "custom",
			Payload:         s,
			AnomalyScoreCap: 1000.0,
			Motifs:          []bannai.BannaiMotifRule{{MotifID: "M1", Pattern: "ab", Severity: "info", AnomalyWeight: 0.1}},
		})
		if err != nil || !rep.ComplementaryUnitLyndonOK || !rep.BannaiRhoStrictLessNOK || !rep.RunsSetOracleExactOK {
			t.Fatalf("failed on len=%d: %+v err=%v", len(s), rep, err)
		}
	}

	clean, err := bannai.ScanBannai(bannai.PresetBannaiSpec("certified_bannai_lyndon_clean", "bn-clean"))
	if err != nil || !clean.GateBannaiSafe || clean.Verdict != "CERTIFIED_BANNAI_LYNDON_RUNS_CLEAN" || clean.PrimitiveOrdinal != 511 {
		t.Fatalf("unexpected clean: %+v err=%v", clean, err)
	}

	warn, err := bannai.ScanBannai(bannai.PresetBannaiSpec("elevated_bannai_lyndon_warn", "bn-warn"))
	if err != nil || !warn.GateBannaiSafe || warn.Verdict != "WARN_BANNAI_LYNDON_BURST" {
		t.Fatalf("unexpected warn: %+v err=%v", warn, err)
	}

	crit, err := bannai.ScanBannai(bannai.PresetBannaiSpec("critical_bannai_lyndon_storm", "bn-crit"))
	if err != nil || crit.GateBannaiSafe || crit.Verdict != "CRITICAL_BANNAI_LYNDON_STORM" {
		t.Fatalf("unexpected crit: %+v err=%v", crit, err)
	}
}
