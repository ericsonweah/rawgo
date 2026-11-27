package kolpakovkucherov

import (
	"slices"
	"strings"
	"testing"
)

func TestKolpakovKucherovExhaustiveAll3279TernaryStrings(t *testing.T) {
	alpha := []byte{'a', 'b', 'c'}
	tested := 0

	for n := 1; n <= 7; n++ {
		total := 1
		for range n {
			total *= 3
		}
		buf := make([]byte, n)
		for mask := 0; mask < total; mask++ {
			tmp := mask
			for pos := n - 1; pos >= 0; pos-- {
				buf[pos] = alpha[tmp%3]
				tmp /= 3
			}
			tested++

			got, _ := FindAllMaximalRuns(buf)
			want := naiveMaximalRunsOracle(buf)
			if !slices.Equal(got, want) {
				t.Fatalf("word %q mismatch:\n got: %+v\nwant: %+v", string(buf), got, want)
			}
			if len(got) >= n {
				t.Fatalf("word %q violated Run Theorem rho(N) < N: rho=%d N=%d", string(buf), len(got), n)
			}
		}
	}
	if tested != 3279 {
		t.Fatalf("expected 3279 ternary strings, tested %d", tested)
	}
}

func TestKolpakovFibonacciUnaryAndPresets(t *testing.T) {
	// Unary word a^300 has exactly 1 maximal run [0..299] of period 1, exponent 300!
	uRuns, _ := FindAllMaximalRuns([]byte(strings.Repeat("a", 300)))
	if len(uRuns) != 1 || uRuns[0].Period != 1 || uRuns[0].IntegerPower != 300 {
		t.Fatalf("unexpected unary runs: %+v", uRuns)
	}

	// Fibonacci word F_10 (length 89, dense fractional runs of exponent > 3!)
	fPrev, fCur := "b", "a"
	for len(fCur) < 89 {
		fPrev, fCur = fCur, fCur+fPrev
	}
	fRuns, _ := FindAllMaximalRuns([]byte(fCur))
	fWant := naiveMaximalRunsOracle([]byte(fCur))
	if !slices.Equal(fRuns, fWant) {
		t.Fatalf("Fibonacci runs mismatch: got %d vs want %d", len(fRuns), len(fWant))
	}

	clean, err := ScanKolpakovKucherov(PresetKolpakovSpec("certified_kolpakov_runs_clean", "kk-obs-01"))
	if err != nil || clean.Verdict != "CERTIFIED_KOLPAKOV_RUNS_CLEAN" || !clean.GateKolpakovSafe || clean.PrimitiveOrdinal != 507 {
		t.Fatalf("unexpected clean report: %+v err=%v", clean, err)
	}

	warnRep, err := ScanKolpakovKucherov(PresetKolpakovSpec("elevated_kolpakov_fractional_warn", "kk-obs-warn"))
	if err != nil || warnRep.Verdict != "WARN_KOLPAKOV_FRACTIONAL_RUN" || !warnRep.GateKolpakovSafe || warnRep.FractionalTailRunsCount == 0 {
		t.Fatalf("unexpected warn report: %+v err=%v", warnRep, err)
	}

	critRep, err := ScanKolpakovKucherov(PresetKolpakovSpec("critical_kolpakov_run_storm", "kk-obs-crit"))
	if err != nil || critRep.Verdict != "CRITICAL_KOLPAKOV_RUN_STORM" || critRep.GateKolpakovSafe {
		t.Fatalf("unexpected critical report: %+v err=%v", critRep, err)
	}
}
