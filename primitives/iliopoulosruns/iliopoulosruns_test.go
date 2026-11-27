package iliopoulosruns

import "testing"

func TestExhaustiveBinaryWordsAndFibonacciThreeSquaresLemma(t *testing.T) {
	tested := 0
	for n := 2; n <= 12; n++ {
		limit := 1 << n
		w := make([]byte, n)
		for mask := 0; mask < limit; mask++ {
			for b := 0; b < n; b++ {
				if (mask>>b)&1 == 1 {
					w[b] = 'b'
				} else {
					w[b] = 'a'
				}
			}
			tested++
			runs, _, _, lemmaOK := extractMaximalRunsViaZAndThreeSquares(w)
			want := naiveRunsOracle(w)
			if !lemmaOK {
				t.Fatalf("Three-Squares Lemma violated on %q", string(w))
			}
			if len(runs) >= n {
				t.Fatalf("rho(N) < N violated on %q: got %d runs", string(w), len(runs))
			}
			if !equalRuns(runs, want) {
				t.Fatalf("runs mismatch on %q: got %+v, want %+v", string(w), runs, want)
			}
		}
	}
	if tested != 8188 {
		t.Fatalf("expected 8188 binary words (n=2..12), tested %d", tested)
	}

	// Fibonacci words F_3 .. F_11 attain dense co-starting primitive squares and tight |u1|+|u2| <= |u3| triples!
	fPrev, fCur := []byte("b"), []byte("a")
	totalFibTriples := 0
	for k := 3; k <= 11; k++ {
		fPrev, fCur = fCur, append(append([]byte(nil), fCur...), fPrev...)
		runs, _, triples, lemmaOK := extractMaximalRunsViaZAndThreeSquares(fCur)
		totalFibTriples += triples
		if !lemmaOK || len(runs) >= len(fCur) {
			t.Fatalf("Fibonacci F_%d failed Three-Squares / rho(N)<N invariant", k)
		}
		if k <= 9 {
			want := naiveRunsOracle(fCur)
			if !equalRuns(runs, want) {
				t.Fatalf("Fibonacci F_%d runs mismatch vs oracle", k)
			}
		}
	}
	if totalFibTriples == 0 {
		t.Fatalf("expected non-zero Three-Squares triples on Fibonacci words")
	}
}

func TestWave87IliopoulosRunsPresets(t *testing.T) {
	clean, err := CertifySpanThreeSquares("clean_iliopoulos_threesquares_traces")
	if err != nil {
		t.Fatalf("clean preset: %v", err)
	}
	if clean.PrimitiveOrdinal != 571 || !clean.GateIliopoulosRunsSafe || clean.Verdict != "PASS" || clean.TotalMaximalRuns != 0 {
		t.Fatalf("unexpected clean report: %+v", clean)
	}

	warn, err := CertifySpanThreeSquares("warn_iliopoulos_threesquares_drift")
	if err != nil || warn.GateIliopoulosRunsSafe || warn.Verdict != "WARN_ILIOPOULOSRUNS_PREFIX_DRIFT" {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}

	storm, err := CertifySpanThreeSquares("storm_iliopoulos_threesquares_cascade")
	if err != nil || storm.GateIliopoulosRunsSafe || storm.Verdict != "BLOCK_ILIOPOULOSRUNS_SQUARE_STORM" {
		t.Fatalf("unexpected storm report: %+v err=%v", storm, err)
	}
}
