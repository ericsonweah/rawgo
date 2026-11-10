package gp

import (
	"math"
	"testing"
)

func TestGaussianProcessKrigingAndBayesOptExpectedImprovement(t *testing.T) {
	spec := KernelSpec{
		Type:           "matern52",
		LengthScale:    0.5,
		SignalVariance: 1.0,
		NoiseVariance:  1e-6,
	}
	// Observe f(x) = sin(x) at 4 points in [0, 3]
	trainX := [][]float64{{0.0}, {1.0}, {2.0}, {3.0}}
	trainY := []float64{math.Sin(0.0), math.Sin(1.0), math.Sin(2.0), math.Sin(3.0)}

	model, err := FitGaussianProcess(spec, trainX, trainY)
	if err != nil {
		t.Fatalf("FitGaussianProcess failed: %v", err)
	}
	// At an observed training point x = 1.0, posterior mean must match sin(1.0) and variance near 0
	pTrain, err := model.Predict([]float64{1.0}, 0.01, 1.96)
	if err != nil {
		t.Fatalf("Predict failed: %v", err)
	}
	if math.Abs(pTrain.Mean-math.Sin(1.0)) > 1e-4 || pTrain.Variance > 1e-4 {
		t.Fatalf("expected exact interpolation at x=1.0, got mean=%.6f var=%.6e", pTrain.Mean, pTrain.Variance)
	}

	// Candidate grid including the true maximum of sin(x) at x = pi/2 (~1.57)
	cands := [][]float64{{0.2}, {0.8}, {1.57}, {2.5}}
	rec, err := RecommendNextPointBayesOpt(spec, trainX, trainY, cands, 0.01, 1.96)
	if err != nil {
		t.Fatalf("RecommendNextPointBayesOpt failed: %v", err)
	}
	if math.Abs(rec.BestEIPoint[0]-1.57) > 1e-6 || rec.BestEIScore <= 0 {
		t.Fatalf("expected BayesOpt EI to pick x=1.57 near sin peak, got point=%v EI=%.6f", rec.BestEIPoint, rec.BestEIScore)
	}
}
