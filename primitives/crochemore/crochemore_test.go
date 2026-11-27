package crochemore

import (
	"math"
	"slices"
	"strings"
	"testing"
)

func TestCrochemoreExhaustiveAll3279TernaryStrings(t *testing.T) {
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

			got := ExtractPositionedRepetitions(buf)
			wantReps, wantSquares := naivePositionedRepetitionsOracle(buf)

			if got.PrimitiveSquaresTotal != wantSquares {
				t.Fatalf("word %q: primSquares=%d want %d", string(buf), got.PrimitiveSquaresTotal, wantSquares)
			}
			if !slices.Equal(got.Repetitions, wantReps) {
				t.Fatalf("word %q mismatch:\n got: %+v\nwant: %+v", string(buf), got.Repetitions, wantReps)
			}
			workCap := (n + 1) * int(math.Ceil(math.Log2(float64(max(2, n+1)))))
			if got.SmallClassTouchesTotal > workCap {
				t.Fatalf("word %q exceeded O(N log N) small-class work bound: %d > %d", string(buf), got.SmallClassTouchesTotal, workCap)
			}
		}
	}
	if tested != 3279 {
		t.Fatalf("expected 3279 ternary strings, tested %d", tested)
	}
}

func TestCrochemoreFibonacciAndUnaryLinearTouchesAndPresets(t *testing.T) {
	// Adversarial unary word a^200: naive partition would do ~20,000 touches,
	// whereas Crochemore's small-half splitter touches ONLY 1 singleton per level (<= 100 touches!).
	unary := []byte(strings.Repeat("a", 200))
	uRes := ExtractPositionedRepetitions(unary)
	if len(uRes.Repetitions) != 1 || uRes.Repetitions[0].Period != 1 || uRes.Repetitions[0].Exponent != 200 {
		t.Fatalf("unexpected unary repetitions: %+v", uRes.Repetitions)
	}
	if uRes.SmallClassTouchesTotal > 205 {
		t.Fatalf("expected linear ~N/2 small-class touches on a^200, got %d", uRes.SmallClassTouchesTotal)
	}

	// Fibonacci word F_9 (length 55, famously rich in cubes/squares, zero 4th powers!)
	fPrev, fCur := "b", "a"
	for len(fCur) < 55 {
		fPrev, fCur = fCur, fCur+fPrev
	}
	fibRes := ExtractPositionedRepetitions([]byte(fCur))
	fibWant, fibSq := naivePositionedRepetitionsOracle([]byte(fCur))
	if fibRes.PrimitiveSquaresTotal != fibSq || !slices.Equal(fibRes.Repetitions, fibWant) {
		t.Fatalf("Fibonacci word mismatch: got %d reps vs want %d", len(fibRes.Repetitions), len(fibWant))
	}

	clean, err := ScanCrochemore(PresetCrochemoreSpec("certified_crochemore_partition_clean", "obs-croch-01"))
	if err != nil || clean.Verdict != "CERTIFIED_CROCHEMORE_PARTITION_CLEAN" || !clean.GateCrochemoreSafe || clean.PrimitiveOrdinal != 503 {
		t.Fatalf("unexpected clean Crochemore report: %+v err=%v", clean, err)
	}

	warnRep, err := ScanCrochemore(PresetCrochemoreSpec("elevated_crochemore_repeat_warn", "obs-croch-warn"))
	if err != nil || warnRep.Verdict != "WARN_CROCHEMORE_TANDEM_REPEAT" || !warnRep.GateCrochemoreSafe || warnRep.MaxExponentObserved < 4 {
		t.Fatalf("unexpected warn Crochemore report: %+v err=%v", warnRep, err)
	}

	critRep, err := ScanCrochemore(PresetCrochemoreSpec("critical_crochemore_burst_storm", "obs-croch-crit"))
	if err != nil || critRep.Verdict != "CRITICAL_CROCHEMORE_REPETITION_STORM" || critRep.GateCrochemoreSafe || critRep.MaxExponentObserved < 5 {
		t.Fatalf("unexpected critical Crochemore report: %+v err=%v", critRep, err)
	}
}
