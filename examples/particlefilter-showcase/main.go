package main

import (
	"fmt"
	"math"

	"github.com/ericsonweah/rawgo/primitives/particlefilter"
)

func runSummary() (particlefilter.Summary, error) {
	trueStates := make([]float64, 24)
	obs := make([]float64, 24)
	x := 0.5
	for i := 0; i < 24; i++ {
		if i > 0 {
			x = 0.9*x + 0.2*math.Sin(x)
		}
		trueStates[i] = x
		obs[i] = x + 0.05*x*x*x + 0.4*math.Sin(float64(i)*1.7)
	}
	return particlefilter.RunSMC(particlefilter.Config{
		Observations:      obs,
		TrueStates:        trueStates,
		NumParticles:      256,
		Phi:               0.9,
		NonlinearAmp:      0.2,
		CubicObsCoeff:     0.05,
		ProcessVar:        0.02,
		ObsVar:            0.18,
		InitialMean:       0.5,
		InitialVar:        0.1,
		ResampleThreshold: 0.5,
		Seed:              99,
	})
}

func main() {
	res, err := runSummary()
	if err != nil {
		panic(err)
	}
	fmt.Printf("ParticleFilter SMC: postRMSE=%.4f obsRMSE=%.4f meanNeff=%.1f logMarginal=%.2f\n",
		res.PosteriorRMSE, res.ObservationRMSE, res.MeanEffectiveN, res.LogMarginalLikelihood)
}
