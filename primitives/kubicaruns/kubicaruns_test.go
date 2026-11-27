package kubicaruns

import "testing"

func TestExhaustiveBinaryWordsAndFibonacciLyndonRuns(t *testing.T) {
	checked := 0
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
			runs, lyndonEval, sqCnt := factorizeLyndonRuns(buf)
			orcRuns, orcSq := bruteForceRunsAndSquaresOracle(buf)
			if lyndonEval != 2*n {
				t.Fatalf("expected 2N=%d Lyndon roots, got %d", 2*n, lyndonEval)
			}
			if len(runs) >= n {
				t.Fatalf("Bannai rho(N)<N violated on %q: %d >= %d", buf, len(runs), n)
			}
			if sqCnt >= 2*n {
				t.Fatalf("Fraenkel-Simpson sigma(N)<2N violated on %q: %d >= %d", buf, sqCnt, 2*n)
			}
			if !equalRuns(runs, orcRuns) || sqCnt != orcSq {
				t.Fatalf("mismatch on %q: runs=%v want=%v sq=%d wantSq=%d", buf, runs, orcRuns, sqCnt, orcSq)
			}
			checked++
		}
	}
	if checked != 8188 {
		t.Fatalf("expected 8188 binary words n=2..12, got %d", checked)
	}

	// Fibonacci words F_3 .. F_11 (extremal run-rich words)
	fPrev, fCur := "b", "a"
	for k := 3; k <= 11; k++ {
		fNext := fCur + fPrev
		fPrev, fCur = fCur, fNext
		b := []byte(fCur)
		runs, _, sqCnt := factorizeLyndonRuns(b)
		orcRuns, orcSq := bruteForceRunsAndSquaresOracle(b)
		if !equalRuns(runs, orcRuns) || sqCnt != orcSq || len(runs) >= len(b) || sqCnt >= 2*len(b) {
			t.Fatalf("Fibonacci F_%d invariant mismatch: runs=%d/%d sq=%d/%d", k, len(runs), len(orcRuns), sqCnt, orcSq)
		}
	}
}

func TestPresetsWave89KubicaRuns(t *testing.T) {
	clean, err := ScanKubicaRuns(PresetKubicaRunsSpec("clean_kubica_lyndon_squares_traces", "clean-579"))
	if err != nil || !clean.GateKubicaRunsSafe || clean.Verdict != "CLEAN" || clean.PrimitiveOrdinal != 579 {
		t.Fatalf("unexpected clean scan: %+v err=%v", clean, err)
	}
	mild, err := ScanKubicaRuns(PresetKubicaRunsSpec("degraded_kubica_lyndon_mild_squares", "mild-579"))
	if err != nil || !mild.GateKubicaRunsSafe || mild.Verdict != "MILD_LYNDON_SQUARES" {
		t.Fatalf("unexpected mild scan: %+v err=%v", mild, err)
	}
	storm, err := ScanKubicaRuns(PresetKubicaRunsSpec("adversarial_kubica_lyndon_square_storm", "storm-579"))
	if err != nil || storm.GateKubicaRunsSafe || storm.Verdict != "SQUARE_STORM_BREACH" {
		t.Fatalf("unexpected storm scan: %+v err=%v", storm, err)
	}
}
