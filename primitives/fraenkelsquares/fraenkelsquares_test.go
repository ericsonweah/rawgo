package fraenkelsquares

import "testing"

func TestExhaustiveBinaryWordsThreeSquaresPrefixLemmaAndIlieBound(t *testing.T) {
	checked := 0
	sawDoubleRightmost := false
	for n := 2; n <= 12; n++ {
		buf := make([]byte, n)
		total := 1 << n
		for mask := 0; mask < total; mask++ {
			for bit := 0; bit < n; bit++ {
				if (mask>>bit)&1 == 1 {
					buf[bit] = 'b'
				} else {
					buf[bit] = 'a'
				}
			}
			allSq, primSq, maxRight := analyzeRightmostSquares(buf)
			orcAll, orcPrim := naiveDistinctSquaresOracle(buf)
			if maxRight > 2 {
				t.Fatalf("Fraenkel-Simpson Three-Squares Prefix Lemma violated on %q: maxRightmost=%d > 2", buf, maxRight)
			}
			if maxRight == 2 {
				sawDoubleRightmost = true
			}
			if allSq > 2*n-2 {
				t.Fatalf("Fraenkel-Simpson / Ilie 2N-2 bound violated on %q: %d > %d", buf, allSq, 2*n-2)
			}
			if allSq != orcAll || primSq != orcPrim {
				t.Fatalf("mismatch on %q: got=(%d,%d) want=(%d,%d)", buf, allSq, primSq, orcAll, orcPrim)
			}
			checked++
		}
	}
	if checked != 8188 || !sawDoubleRightmost {
		t.Fatalf("expected 8188 binary words with tight maxRight==2 witness, got checked=%d saw2=%v", checked, sawDoubleRightmost)
	}

	// Fibonacci words F_3 .. F_11
	fPrev, fCur := "b", "a"
	for k := 3; k <= 11; k++ {
		fNext := fCur + fPrev
		fPrev, fCur = fCur, fNext
		b := []byte(fCur)
		allSq, primSq, maxRight := analyzeRightmostSquares(b)
		orcAll, orcPrim := naiveDistinctSquaresOracle(b)
		if maxRight > 2 || allSq > 2*len(b)-2 || allSq != orcAll || primSq != orcPrim {
			t.Fatalf("Fibonacci F_%d invariant failure: all=%d/%d prim=%d/%d maxRight=%d", k, allSq, orcAll, primSq, orcPrim, maxRight)
		}
	}
}

func TestPresetsWave90FraenkelSquares(t *testing.T) {
	clean, err := ScanFraenkelSquares(PresetFraenkelSquaresSpec("clean_fraenkel_square_free_traces", "clean-583"))
	if err != nil || !clean.GateFraenkelSquaresSafe || clean.Verdict != "CLEAN" || clean.PrimitiveOrdinal != 583 {
		t.Fatalf("unexpected clean report: %+v err=%v", clean, err)
	}
	mild, err := ScanFraenkelSquares(PresetFraenkelSquaresSpec("degraded_fraenkel_mild_tandem_drift", "mild-583"))
	if err != nil || !mild.GateFraenkelSquaresSafe || mild.Verdict != "MILD_TANDEM_DRIFT" {
		t.Fatalf("unexpected mild report: %+v err=%v", mild, err)
	}
	storm, err := ScanFraenkelSquares(PresetFraenkelSquaresSpec("adversarial_fraenkel_double_rightmost_storm", "storm-583"))
	if err != nil || storm.GateFraenkelSquaresSafe || storm.Verdict != "SQUARE_CASCADE_BREACH" {
		t.Fatalf("unexpected storm report: %+v err=%v", storm, err)
	}
}
