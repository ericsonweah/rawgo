package ica

import (
	"math"
	"testing"
)

func TestRunFastICABlindSourceSeparation(t *testing.T) {
	// Cocktail-party blind source separation of 2 independent non-Gaussian sources:
	// Source 0: sinusoid sin(2*pi*f1*t)
	// Source 1: sawtooth wave 2*((f2*t) - floor(0.5 + f2*t))
	T := 400
	s0 := make([]float64, T)
	s1 := make([]float64, T)
	A := [][]float64{
		{0.8, 0.5},
		{-0.4, 0.9},
	}
	mix0 := make([]float64, T)
	mix1 := make([]float64, T)
	for i := 0; i < T; i++ {
		tm := float64(i) / float64(T)
		s0[i] = math.Sin(2.0 * math.Pi * 5.0 * tm)
		phase := 11.0 * tm
		s1[i] = 2.0 * (phase - math.Floor(phase+0.5))
		mix0[i] = A[0][0]*s0[i] + A[0][1]*s1[i]
		mix1[i] = A[1][0]*s0[i] + A[1][1]*s1[i]
	}

	res, err := RunFastICA(ICARequest{
		MixedSignals:  [][]float64{mix0, mix1},
		TrueSources:   [][]float64{s0, s1},
		MixingMatrix:  A,
		Contrast:      "cube",
		MaxIterations: 200,
		Tolerance:     1e-8,
	})
	if err != nil {
		t.Fatalf("RunFastICA failed: %v", err)
	}
	if !res.WhitenedCovarianceIdentity || !res.UncorrelatedComponents {
		t.Fatalf("expected whitened identity covariance and uncorrelated components, got %+v", res)
	}
	if res.MeanMatchedCorrelation < 0.97 || res.AmariPerformanceIndex > 0.15 {
		t.Fatalf("expected high source recovery (>0.97 corr, <0.15 Amari), got corr=%v amari=%v", res.MeanMatchedCorrelation, res.AmariPerformanceIndex)
	}
}
