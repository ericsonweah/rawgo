package mainlorentz

import "testing"

func TestMainLorentzPresetsAndExhaustive3279TernaryOracle(t *testing.T) {
	t.Parallel()

	cases := []struct {
		preset      string
		wantVerdict string
		wantSafe    bool
	}{
		{"certified_mainlorentz_trace_clean", "CERTIFIED_MAINLORENTZ_TANDEM_CLEAN", true},
		{"elevated_mainlorentz_tandem_warn", "WARN_MAINLORENTZ_RETRY_TANDEM", true},
		{"critical_mainlorentz_square_storm", "CRITICAL_MAINLORENTZ_SQUARE_STORM", false},
	}

	for _, tc := range cases {
		rep, err := ScanMainLorentz(PresetMainLorentzSpec(tc.preset, "test-"+tc.preset))
		if err != nil {
			t.Fatalf("ScanMainLorentz(%s): %v", tc.preset, err)
		}
		if rep.Verdict != tc.wantVerdict || rep.GateMainLorentzSafe != tc.wantSafe {
			t.Fatalf("preset %s: got verdict=%s safe=%v (score=%d), want verdict=%s safe=%v",
				tc.preset, rep.Verdict, rep.GateMainLorentzSafe, rep.WeightedAnomalyScore, tc.wantVerdict, tc.wantSafe)
		}
		if !rep.DivideConquerBoundOK || !rep.SquareOracleExactMatchOK || !rep.IntervalDecompConsistentOK {
			t.Fatalf("preset %s failed Main-Lorentz invariants: %+v", tc.preset, rep)
		}
	}

	// Verify classic Thue-Morse derived ternary square-free word ("012021012102012021201021") has 0 squares!
	squareFree := []byte("012021012102012021201021")
	ivs, _ := FindTandemSquares(squareFree)
	if len(ivs) != 0 || len(BruteForceSquares(squareFree)) != 0 {
		t.Fatalf("expected ternary Thue-Morse word to be square-free, got %v", ivs)
	}

	// Exhaustively verify all 3,279 ternary strings of lengths 1..7:
	//   1) zero duplicate (start, period) pairs across recursion & Case L / Case R,
	//   2) 100% exact equality with BruteForceSquares.
	alpha := []byte{'a', 'b', 'c'}
	checked := 0
	var gen func(cur []byte, targetLen int)
	gen = func(cur []byte, targetLen int) {
		if len(cur) == targetLen {
			checked++
			gotIvs, _ := FindTandemSquares(cur)
			seen := make(map[[2]int]bool)
			for _, iv := range gotIvs {
				for s := iv.StartMin; s <= iv.StartMax; s++ {
					k := [2]int{s, iv.PeriodP}
					if seen[k] {
						t.Fatalf("duplicate square %v emitted for %q", k, cur)
					}
					seen[k] = true
				}
			}
			want := BruteForceSquares(cur)
			if len(seen) != len(want) {
				t.Fatalf("string %q square count mismatch: got %d (%v), want %d (%v)", cur, len(seen), gotIvs, len(want), want)
			}
			for _, w := range want {
				if !seen[w] {
					t.Fatalf("string %q missing square %v (got intervals %v)", cur, w, gotIvs)
				}
			}
			return
		}
		for _, ch := range alpha {
			gen(append(cur, ch), targetLen)
		}
	}
	for length := 1; length <= 7; length++ {
		gen(nil, length)
	}
	if checked != 3279 {
		t.Fatalf("expected 3279 ternary strings checked, got %d", checked)
	}
}
