package anomaly

import (
	"errors"
	"math"
	"math/rand"
)

// ParticleFilterRegimeReport summarizes Sequential Monte Carlo (SMC) tracking and
// regime anomaly detection on a nonlinear telemetry stream.
type ParticleFilterRegimeReport struct {
	PosteriorMeans        []float64 `json:"posteriorMeans"`
	MeanEffectiveN        float64   `json:"meanEffectiveN"`
	ResampleCount         int       `json:"resampleCount"`
	LogMarginalLikelihood float64   `json:"logMarginalLikelihood"`
	AnomalyIndices        []int     `json:"anomalyIndices"`
}

// TrackNonlinearMetricParticleFilter runs a native SIR particle filter with systematic
// low-variance resampling to track a nonlinear metric stream and flag innovation outliers.
func TrackNonlinearMetricParticleFilter(obs []float64, numParticles int, processVar, obsVar, zThreshold float64) (ParticleFilterRegimeReport, error) {
	T := len(obs)
	if T == 0 {
		return ParticleFilterRegimeReport{}, errors.New("anomaly: empty observation stream")
	}
	if numParticles < 16 {
		numParticles = 256
	}
	if processVar <= 0 || obsVar <= 0 {
		return ParticleFilterRegimeReport{}, errors.New("anomaly: variances must be > 0")
	}
	if zThreshold <= 0 {
		zThreshold = 2.5
	}
	rng := rand.New(rand.NewSource(2026))
	procStd := math.Sqrt(processVar)
	obsStd := math.Sqrt(obsVar)

	particles := make([]float64, numParticles)
	weights := make([]float64, numParticles)
	logW := make([]float64, numParticles)
	invN := 1.0 / float64(numParticles)
	for i := 0; i < numParticles; i++ {
		particles[i] = obs[0] + rng.NormFloat64()*obsStd
		weights[i] = invN
	}

	means := make([]float64, T)
	var anomalies []int
	sumNeff := 0.0
	resamples := 0
	logMarginal := 0.0
	logNorm := -0.5 * math.Log(2.0*math.Pi*obsVar)

	for t := 0; t < T; t++ {
		y := obs[t]
		priorMean := 0.0
		maxLW := math.Inf(-1)
		for i := 0; i < numParticles; i++ {
			if t > 0 {
				p := particles[i]
				particles[i] = 0.92*p + 0.1*math.Sin(p) + rng.NormFloat64()*procStd
			}
			priorMean += weights[i] * particles[i]
			diff := y - particles[i]
			lw := math.Log(math.Max(weights[i], 1e-300)) + logNorm - 0.5*(diff*diff)/obsVar
			logW[i] = lw
			if lw > maxLW {
				maxLW = lw
			}
		}
		if t > 0 && math.Abs(y-priorMean) > zThreshold*math.Sqrt(processVar+obsVar) {
			anomalies = append(anomalies, t)
		}
		sumExp := 0.0
		for i := 0; i < numParticles; i++ {
			sumExp += math.Exp(logW[i] - maxLW)
		}
		logMarginal += maxLW + math.Log(sumExp)

		sumSqW := 0.0
		postMean := 0.0
		for i := 0; i < numParticles; i++ {
			w := math.Exp(logW[i]-maxLW) / sumExp
			weights[i] = w
			sumSqW += w * w
			postMean += w * particles[i]
		}
		means[t] = postMean
		neff := 1.0 / math.Max(sumSqW, 1e-15)
		sumNeff += neff
		if neff < 0.5*float64(numParticles) {
			nextP := make([]float64, numParticles)
			u0 := rng.Float64()
			cdf := weights[0]
			idx := 0
			for m := 0; m < numParticles; m++ {
				u := (u0 + float64(m)) * invN
				for u > cdf && idx < numParticles-1 {
					idx++
					cdf += weights[idx]
				}
				nextP[m] = particles[idx]
				weights[m] = invN
			}
			particles = nextP
			resamples++
		}
	}

	return ParticleFilterRegimeReport{
		PosteriorMeans:        means,
		MeanEffectiveN:        sumNeff / float64(T),
		ResampleCount:         resamples,
		LogMarginalLikelihood: logMarginal,
		AnomalyIndices:        anomalies,
	}, nil
}
