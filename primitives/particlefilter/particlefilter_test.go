package particlefilter

import (
	"math"
	"testing"
)

func TestRunSMCNonlinearTrackingAndSystematicResample(t *testing.T) {
	trueStates := make([]float64, 30)
	obs := make([]float64, 30)
	x := 0.5
	for i := 0; i < 30; i++ {
		if i > 0 {
			x = 0.9*x + 0.2*math.Sin(x)
		}
		trueStates[i] = x
		noise := 0.45 * math.Sin(float64(i)*1.9+0.3)
		obs[i] = x + 0.05*x*x*x + noise
	}

	res, err := RunSMC(Config{
		Observations:      obs,
		TrueStates:        trueStates,
		NumParticles:      512,
		Phi:               0.9,
		NonlinearAmp:      0.2,
		CubicObsCoeff:     0.05,
		ProcessVar:        0.02,
		ObsVar:            0.20,
		InitialMean:       0.5,
		InitialVar:        0.1,
		ResampleThreshold: 0.6,
		Seed:              1337,
	})
	if err != nil {
		t.Fatalf("RunSMC failed: %v", err)
	}
	if res.PosteriorRMSE >= res.ObservationRMSE {
		t.Fatalf("expected SMC posterior RMSE (%.4f) < observation RMSE (%.4f)", res.PosteriorRMSE, res.ObservationRMSE)
	}
	if res.MeanEffectiveN <= 10 || math.IsNaN(res.LogMarginalLikelihood) {
		t.Fatalf("unexpected SMC diagnostics: meanNeff=%.2f logMarginal=%.2f", res.MeanEffectiveN, res.LogMarginalLikelihood)
	}
}
