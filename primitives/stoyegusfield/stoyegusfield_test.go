package stoyegusfield

import (
	"slices"
	"testing"
)

func TestExhaustive8188BinaryWordsAndFibonacciMatchBruteForceOracle(t *testing.T) {
	totalWords := 0
	for n := 2; n <= 12; n++ {
		word := make([]byte, n)
		limit := 1 << n
		for mask := 0; mask < limit; mask++ {
			for b := 0; b < n; b++ {
				if (mask>>b)&1 == 1 {
					word[b] = 'b'
				} else {
					word[b] = 'a'
				}
			}
			totalWords++
			got, smallInsp, _ := FindAllTandemRepeatsStoyeGusfield(word)
			want := BruteForceAllTandemRepeatsOracle(word)
			if !slices.Equal(got, want) {
				t.Fatalf("binary word %q (n=%d): StoyeGusfield=%+v, BruteForce=%+v", word, n, got, want)
			}
			if smallInsp > nLog2Cap(n) {
				t.Fatalf("binary word %q exceeded n log n bound: %d > %d", word, smallInsp, nLog2Cap(n))
			}
		}
	}
	if totalWords != 8188 {
		t.Fatalf("expected 8,188 binary words n=2..12, checked %d", totalWords)
	}

	// Verify Fibonacci words F_3 .. F_11 (maximizing tandem repeats & runs!)
	fPrev, fCur := []byte("b"), []byte("a")
	for k := 3; k <= 11; k++ {
		fNext := make([]byte, 0, len(fCur)+len(fPrev))
		fNext = append(fNext, fCur...)
		fNext = append(fNext, fPrev...)
		fPrev, fCur = fCur, fNext

		got, _, _ := FindAllTandemRepeatsStoyeGusfield(fCur)
		want := BruteForceAllTandemRepeatsOracle(fCur)
		if !slices.Equal(got, want) {
			t.Fatalf("Fibonacci F_%d (len=%d) mismatch: got %d repeats, want %d", k, len(fCur), len(got), len(want))
		}
	}
}

func TestPresetsScanStoyeGusfield(t *testing.T) {
	clean, err := ScanStoyeGusfield(PresetStoyeGusfieldSpec("clean_stoye_gusfield_square_free", "sg-clean"))
	if err != nil || !clean.GateStoyeGusfieldSafe || clean.Verdict != "STOYE_GUSFIELD_SQUARE_FREE" || clean.PrimitiveOrdinal != 599 || clean.TotalTandemRepeats != 0 {
		t.Fatalf("unexpected clean report: %+v err=%v", clean, err)
	}
	warn, err := ScanStoyeGusfield(PresetStoyeGusfieldSpec("drift_stoye_gusfield_tandem_warn", "sg-warn"))
	if err != nil || warn.GateStoyeGusfieldSafe || warn.Verdict != "STOYE_GUSFIELD_TANDEM_WARN" {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}
	breach, err := ScanStoyeGusfield(PresetStoyeGusfieldSpec("storm_stoye_gusfield_retry_critical", "sg-breach"))
	if err != nil || breach.GateStoyeGusfieldSafe || breach.Verdict != "STOYE_GUSFIELD_STORM_BREACH" {
		t.Fatalf("unexpected breach report: %+v err=%v", breach, err)
	}
}
