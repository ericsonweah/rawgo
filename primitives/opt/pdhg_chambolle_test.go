package opt

import "testing"

func TestSolveChambollePockPDHG(t *testing.T) {
	img := make([][]float64, 10)
	for r := 0; r < 10; r++ {
		img[r] = make([]float64, 10)
		for c := 0; c < 10; c++ {
			if r >= 2 && r <= 7 && c >= 2 && c <= 7 {
				img[r][c] = 0.85
			} else {
				img[r][c] = 0.15
			}
		}
	}
	img[4][4] = 1.65 // outlier spike

	rof, err := SolveChambollePockPDHG(img, 0.15, false, 1200, 1e-8)
	if err != nil {
		t.Fatalf("ROF companion failed: %v", err)
	}
	if !rof.StepSizeStabilityVerified || !rof.PrimalDualGapVerified || !rof.KKTSaddlePointVerified {
		t.Fatalf("ROF companion certificate failure: %+v", rof)
	}

	l1tv, err := SolveChambollePockPDHG(img, 0.60, true, 2000, 1e-7)
	if err != nil {
		t.Fatalf("L1-TV companion failed: %v", err)
	}
	if !l1tv.StepSizeStabilityVerified || !l1tv.PrimalDualGapVerified || !l1tv.KKTSaddlePointVerified {
		t.Fatalf("L1-TV companion certificate failure: %+v", l1tv)
	}
}
