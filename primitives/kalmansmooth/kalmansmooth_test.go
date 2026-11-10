package kalmansmooth

import (
	"math"
	"testing"
)

func TestRTSSmootherVarianceReductionMissingGapAndUKFSigmaPoints(t *testing.T) {
	// True trajectory x(t) = 2.0 * t for t = 0..9 with noisy measurements and a missing gap at t=4
	obs := []float64{0.3, 1.8, 4.3, 5.7, math.NaN(), 10.2, 11.7, 14.3, 15.8, 18.1}
	res, err := RunRTSSmoother2D(obs, 1.0, 0.05, 0.50)
	if err != nil {
		t.Fatalf("RunRTSSmoother2D failed: %v", err)
	}
	if res.MeanSmoothedPosVar >= res.MeanFilteredPosVar || res.VarianceReductionPc <= 15.0 {
		t.Fatalf("expected RTS smoother to strictly reduce position variance below causal filter, got %+v", res)
	}
	// At missing observation t=4 (true position = 8.0), RTS smoothed estimate should be close to 8.0
	if math.Abs(res.SmoothedPositions[4]-8.0) > 0.6 {
		t.Fatalf("expected RTS smoother to interpolate missing gap t=4 near 8.0, got %.4f", res.SmoothedPositions[4])
	}

	ukf := UKFScalarNonlinearStep(1.0, 0.25, 0.05, 0.10, 0.2, 0.1, 1.45)
	if ukf.PosteriorVar >= ukf.PriorVar || len(ukf.SigmaPoints) != 3 {
		t.Fatalf("expected UKF update to reduce posterior variance, got %+v", ukf)
	}
}
