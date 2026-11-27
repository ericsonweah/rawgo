package apostolicopreparata_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/apostolicopreparata"
)

func TestApostolicoPreparataAll8188BinaryWordsAndFibonacci(t *testing.T) {
	if apostolicopreparata.PrimitiveOrdinal != 595 {
		t.Fatalf("expected PrimitiveOrdinal=595, got %d", apostolicopreparata.PrimitiveOrdinal)
	}

	tested := 0
	for n := 2; n <= 12; n++ {
		buf := make([]byte, n)
		limit := 1 << n
		for mask := 0; mask < limit; mask++ {
			tested++
			for bit := 0; bit < n; bit++ {
				if (mask>>bit)&1 == 1 {
					buf[bit] = 'b'
				} else {
					buf[bit] = 'a'
				}
			}
			got, merges, _ := apostolicopreparata.DetectPrimitiveSquares(buf)
			want := apostolicopreparata.BruteForcePrimitiveSquaresOracle(buf)
			if len(got) != len(want) {
				t.Fatalf("word %q mismatch: got %v, want %v", string(buf), got, want)
			}
			for i := range got {
				if got[i] != want[i] {
					t.Fatalf("word %q square[%d] mismatch: got %v, want %v", string(buf), i, got[i], want[i])
				}
			}
			if merges > n*5 {
				t.Fatalf("unexpectedly high small-to-large merges %d for n=%d", merges, n)
			}
		}
	}
	if tested != 8188 {
		t.Fatalf("expected 8188 binary words tested, got %d", tested)
	}

	// Fibonacci words F_3 .. F_11
	fPrev, fCur := "a", "ab"
	for idx := 3; idx <= 11; idx++ {
		fPrev, fCur = fCur, fCur+fPrev
		got, _, _ := apostolicopreparata.DetectPrimitiveSquares([]byte(fCur))
		want := apostolicopreparata.BruteForcePrimitiveSquaresOracle([]byte(fCur))
		if len(got) != len(want) {
			t.Fatalf("Fibonacci F_%d (len=%d) mismatch: got %d squares, want %d", idx, len(fCur), len(got), len(want))
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("Fibonacci F_%d square[%d] mismatch: got %v, want %v", idx, i, got[i], want[i])
			}
		}
	}

	// Verify all 3 presets
	clean, err := apostolicopreparata.ScanApostolicoPreparata(apostolicopreparata.PresetApostolicoPreparataSpec("clean_apostolico_preparata_square_free", "ap-clean"))
	if err != nil || !clean.GateApostolicoPreparataSafe || clean.Verdict != "APOSTOLICO_PREPARATA_SQUARE_FREE" || clean.TotalPrimitiveSquares != 0 {
		t.Fatalf("unexpected clean report: %+v err=%v", clean, err)
	}
	warn, err := apostolicopreparata.ScanApostolicoPreparata(apostolicopreparata.PresetApostolicoPreparataSpec("drift_apostolico_preparata_tandem_warn", "ap-warn"))
	if err != nil || !warn.GateApostolicoPreparataSafe || warn.Verdict != "APOSTOLICO_PREPARATA_TANDEM_WARN" {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}
	storm, err := apostolicopreparata.ScanApostolicoPreparata(apostolicopreparata.PresetApostolicoPreparataSpec("storm_apostolico_preparata_retry_critical", "ap-storm"))
	if err != nil || storm.GateApostolicoPreparataSafe || storm.Verdict != "APOSTOLICO_PREPARATA_STORM_BREACH" {
		t.Fatalf("unexpected storm report: %+v err=%v", storm, err)
	}
}
