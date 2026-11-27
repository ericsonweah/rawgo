package duval_test

import (
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/duval"
)

func TestDuvalExhaustiveTernaryCFLAndMinimalCyclicRotation(t *testing.T) {
	alpha := []byte{'a', 'b', 'c'}
	tested := 0
	for n := 1; n <= 7; n++ {
		total := 1
		for range n {
			total *= 3
		}
		buf := make([]byte, n)
		for mask := 0; mask < total; mask++ {
			x := mask
			for p := 0; p < n; p++ {
				buf[p] = alpha[x%3]
				x /= 3
			}
			s := string(buf)
			factors, comps := duval.FactorizeCFL(s)
			if comps > 2*n {
				t.Fatalf("FactorizeCFL(%q) violated <=2N bound: comps=%d", s, comps)
			}
			var cat strings.Builder
			for i, f := range factors {
				cat.WriteString(f.Word)
				if !duval.IsLyndonWord(f.Word) {
					t.Fatalf("factor %d (%q) of %q is not a Lyndon word", i, f.Word, s)
				}
				if i > 0 && factors[i-1].Word < f.Word {
					t.Fatalf("CFL monotonicity violated on %q: %q < %q", s, factors[i-1].Word, f.Word)
				}
			}
			if cat.String() != s {
				t.Fatalf("CFL concatenation mismatch on %q: got %q", s, cat.String())
			}

			rotIdx, gotRot := duval.MinimalCyclicRotation(s)
			wantRot := s
			for r := 1; r < n; r++ {
				cand := s[r:] + s[:r]
				if cand < wantRot {
					wantRot = cand
				}
			}
			if gotRot != wantRot || (s[rotIdx:]+s[:rotIdx]) != wantRot {
				t.Fatalf("MinimalCyclicRotation(%q): got (%d, %q), want %q", s, rotIdx, gotRot, wantRot)
			}
			tested++
		}
	}
	if tested != 3279 {
		t.Fatalf("expected 3279 ternary strings tested, got %d", tested)
	}
}

func TestScanDuvalPresets(t *testing.T) {
	clean, err := duval.ScanDuval(duval.PresetDuvalSpec("certified_duval_cfl_lyndon_clean", "duval-clean"))
	if err != nil {
		t.Fatalf("clean: %v", err)
	}
	if !clean.GateDuvalSafe || clean.Verdict != "CERTIFIED_DUVAL_CFL_LYNDON_CLEAN" || !clean.CFLUniqueMonotoneLyndonOK || !clean.CyclicRotationOracleExactOK {
		t.Fatalf("unexpected clean report: %+v", clean)
	}

	warnRep, err := duval.ScanDuval(duval.PresetDuvalSpec("lyndon_necklace_tie_near_cap_warn", "duval-warn"))
	if err != nil {
		t.Fatalf("warn: %v", err)
	}
	if !warnRep.GateDuvalSafe || warnRep.Verdict != "WARN_DUVAL_LYNDON_TIE_NEAR_CAP" {
		t.Fatalf("unexpected warn report: %+v", warnRep)
	}

	breach, err := duval.ScanDuval(duval.PresetDuvalSpec("critical_duval_cfl_storm_breach", "duval-breach"))
	if err != nil {
		t.Fatalf("breach: %v", err)
	}
	if breach.GateDuvalSafe || breach.Verdict != "BREACH_DUVAL_CFL_ANOMALY_CAP" {
		t.Fatalf("unexpected breach report: %+v", breach)
	}
}
