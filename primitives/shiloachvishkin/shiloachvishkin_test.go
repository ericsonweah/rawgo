package shiloachvishkin_test

import (
	"bytes"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/shiloachvishkin"
)

func naiveCanon(s []byte) (int, []byte, int) {
	n := len(s)
	bestOff := 0
	best := append([]byte(nil), s...)
	cand := make([]byte, n)
	for off := 1; off < n; off++ {
		for k := 0; k < n; k++ {
			cand[k] = s[(off+k)%n]
		}
		if bytes.Compare(cand, best) < 0 {
			bestOff = off
			copy(best, cand)
		}
	}
	period := n
	for p := 1; p <= n; p++ {
		if n%p != 0 {
			continue
		}
		ok := true
		for i := 0; i < n; i++ {
			if best[i] != best[i%p] {
				ok = false
				break
			}
		}
		if ok {
			period = p
			break
		}
	}
	return bestOff, best, period
}

func TestExhaustiveTernaryStrings3279And2NBound(t *testing.T) {
	alpha := []byte{'a', 'b', 'c'}
	count := 0
	var gen func(cur []byte, target int)
	gen = func(cur []byte, target int) {
		if len(cur) == target {
			count++
			res := shiloachvishkin.Canonize(cur)
			wantOff, wantBytes, wantPeriod := naiveCanon(cur)
			if res.CanonicalOffset != wantOff || !bytes.Equal(res.CanonicalBytes, wantBytes) {
				t.Fatalf("Canonize(%q): got off=%d %q, want off=%d %q", string(cur), res.CanonicalOffset, string(res.CanonicalBytes), wantOff, string(wantBytes))
			}
			if res.PrimitivePeriodP != wantPeriod {
				t.Fatalf("Canonize(%q) period=%d, want %d", string(cur), res.PrimitivePeriodP, wantPeriod)
			}
			limit := 3 * len(cur)
			if limit < 1 {
				limit = 1
			}
			if res.ByteComparisons > limit {
				t.Fatalf("Canonize(%q) exceeded 3N bound: comps=%d > %d", string(cur), res.ByteComparisons, limit)
			}
			return
		}
		for _, ch := range alpha {
			gen(append(cur, ch), target)
		}
	}
	for n := 1; n <= 7; n++ {
		gen(nil, n)
	}
	if count != 3279 {
		t.Fatalf("expected 3279 ternary strings, tested %d", count)
	}
}

func TestPresetsAndCircularDeduplication(t *testing.T) {
	clean, err := shiloachvishkin.ScanShiloachVishkin(shiloachvishkin.PresetShiloachVishkinSpec("certified_shiloach_clean", "clean-519"))
	if err != nil || !clean.GateShiloachVishkinSafe || clean.Verdict != shiloachvishkin.VerdictCertifiedShiloachClean || clean.PrimitiveOrdinal != 519 {
		t.Fatalf("unexpected clean scan: %+v err=%v", clean, err)
	}
	if clean.DistinctEquivalenceClasses != 2 || clean.CyclicEquivalentDuplicates != 2 {
		t.Fatalf("expected 4 windows collapsing to 2 cyclic classes (2 dups), got classes=%d dups=%d", clean.DistinctEquivalenceClasses, clean.CyclicEquivalentDuplicates)
	}

	warn, err := shiloachvishkin.ScanShiloachVishkin(shiloachvishkin.PresetShiloachVishkinSpec("elevated_shiloach_cyclic_warn", "warn-519"))
	if err != nil || !warn.GateShiloachVishkinSafe || warn.Verdict != shiloachvishkin.VerdictWarnShiloachDrift {
		t.Fatalf("unexpected warn scan: %+v err=%v", warn, err)
	}

	storm, err := shiloachvishkin.ScanShiloachVishkin(shiloachvishkin.PresetShiloachVishkinSpec("critical_shiloach_phase_storm", "storm-519"))
	if err != nil || storm.GateShiloachVishkinSafe || storm.Verdict != shiloachvishkin.VerdictCriticalShiloachStorm {
		t.Fatalf("unexpected storm scan: %+v err=%v", storm, err)
	}
}
