package baumwelch

import "testing"

func TestTrainAndDecodeHMMBaumWelchAndViterbi(t *testing.T) {
	// Bimodal regime observation sequence: alternating sticky bursts of symbol 0 and symbol 1
	obs := []int{
		0, 0, 0, 0, 0, 1, 1, 1, 1, 1,
		0, 0, 0, 0, 0, 1, 1, 1, 1, 1,
		0, 0, 0, 0, 0, 1, 1, 1, 1, 1,
	}
	res, err := TrainAndDecodeHMM(HMMRequest{
		NumStates:     2,
		NumSymbols:    2,
		Observations:  obs,
		MaxIterations: 40,
		Tolerance:     1e-6,
	})
	if err != nil {
		t.Fatalf("TrainAndDecodeHMM failed: %v", err)
	}
	if !res.MonotonicAscentVerified || !res.StochasticMatricesVerified {
		t.Fatalf("expected monotonic EM ascent and stochastic matrices, got %+v", res)
	}
	if res.LogLikelihoodImprovement <= 0.5 {
		t.Fatalf("expected substantial log-likelihood improvement, got %v (init=%v final=%v)", res.LogLikelihoodImprovement, res.InitialLogLikelihood, res.FinalLogLikelihood)
	}
	if len(res.ViterbiPath) != len(obs) {
		t.Fatalf("expected Viterbi path length %d, got %d", len(obs), len(res.ViterbiPath))
	}
}
