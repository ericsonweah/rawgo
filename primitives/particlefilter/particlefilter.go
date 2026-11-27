// Package particlefilter implements a zero-dependency Sequential Monte Carlo (SMC)
// particle filter with systematic low-variance resampling, effective sample size (N_eff)
// diagnostics, credible intervals, and log-marginal likelihood estimation.
package particlefilter

import (
	"errors"
	"math"
	"math/rand"
	"sort"
)

// Config parameterizes a 1D nonlinear/non-Gaussian Sequential Monte Carlo particle filter.
// State transition: x_t = Phi * x_{t-1} + NonlinearAmp * sin(x_{t-1}) + w_t, w_t ~ N(0, ProcessVar)
// Observation: y_t = x_t + CubicObsCoeff * x_t^3 + v_t, v_t ~ N(0, ObsVar)
type Config struct {
	Observations      []float64 `json:"observations"`
	TrueStates        []float64 `json:"trueStates,omitempty"`
	NumParticles      int       `json:"numParticles"`
	Phi               float64   `json:"phi"`
	NonlinearAmp      float64   `json:"nonlinearAmp"`
	CubicObsCoeff     float64   `json:"cubicObsCoeff"`
	ProcessVar        float64   `json:"processVar"`
	ObsVar            float64   `json:"obsVar"`
	InitialMean       float64   `json:"initialMean"`
	InitialVar        float64   `json:"initialVar"`
	ResampleThreshold float64   `json:"resampleThreshold"` // fraction of N, e.g. 0.5
	Seed              int64     `json:"seed"`
}

// StepEstimate holds the particle filter posterior at time step t.
type StepEstimate struct {
	PosteriorMean float64 `json:"posteriorMean"`
	PosteriorStd  float64 `json:"posteriorStd"`
	Quantile05    float64 `json:"quantile05"`
	Quantile95    float64 `json:"quantile95"`
	EffectiveN    float64 `json:"effectiveN"`
	Resampled     bool    `json:"resampled"`
}

// Summary reports the complete SMC particle filter trajectory and diagnostics.
type Summary struct {
	Steps                 int            `json:"steps"`
	NumParticles          int            `json:"numParticles"`
	Estimates             []StepEstimate `json:"estimates"`
	MeanEffectiveN        float64        `json:"meanEffectiveN"`
	MinEffectiveN         float64        `json:"minEffectiveN"`
	ResampleCount         int            `json:"resampleCount"`
	LogMarginalLikelihood float64        `json:"logMarginalLikelihood"`
	PosteriorRMSE         float64        `json:"posteriorRMSE"`
	ObservationRMSE       float64        `json:"observationRMSE"`
}

// SystematicResample performs deterministic-stride O(N) low-variance systematic resampling.
func SystematicResample(particles, weights []float64, u0 float64) []float64 {
	n := len(particles)
	out := make([]float64, n)
	if n == 0 {
		return out
	}
	invN := 1.0 / float64(n)
	cdf := weights[0]
	i := 0
	for m := 0; m < n; m++ {
		u := (u0 + float64(m)) * invN
		for u > cdf && i < n-1 {
			i++
			cdf += weights[i]
		}
		out[m] = particles[i]
	}
	return out
}

// RunSMC executes a Sequential Importance Resampling (SIR) particle filter over cfg.Observations.
func RunSMC(cfg Config) (Summary, error) {
	T := len(cfg.Observations)
	if T == 0 {
		return Summary{}, errors.New("particlefilter: observations must be non-empty")
	}
	N := cfg.NumParticles
	if N < 16 {
		N = 256
	}
	if cfg.ProcessVar <= 0 || cfg.ObsVar <= 0 {
		return Summary{}, errors.New("particlefilter: processVar and obsVar must be > 0")
	}
	phi := cfg.Phi
	if phi == 0 {
		phi = 0.95
	}
	initVar := cfg.InitialVar
	if initVar <= 0 {
		initVar = 1.0
	}
	thresh := cfg.ResampleThreshold
	if thresh <= 0 || thresh > 1.0 {
		thresh = 0.5
	}
	seed := cfg.Seed
	if seed == 0 {
		seed = 42
	}
	rng := rand.New(rand.NewSource(seed))

	procStd := math.Sqrt(cfg.ProcessVar)
	initStd := math.Sqrt(initVar)

	particles := make([]float64, N)
	weights := make([]float64, N)
	logW := make([]float64, N)
	invN := 1.0 / float64(N)
	for i := 0; i < N; i++ {
		particles[i] = cfg.InitialMean + rng.NormFloat64()*initStd
		weights[i] = invN
	}

	estimates := make([]StepEstimate, T)
	logMarginal := 0.0
	sumNeff := 0.0
	minNeff := float64(N)
	resampleCount := 0
	logNormConst := -0.5 * math.Log(2.0*math.Pi*cfg.ObsVar)

	sortedBuf := make([]float64, N)

	for t := 0; t < T; t++ {
		y := cfg.Observations[t]
		maxLog := math.Inf(-1)
		for i := 0; i < N; i++ {
			if t > 0 {
				prev := particles[i]
				particles[i] = phi*prev + cfg.NonlinearAmp*math.Sin(prev) + rng.NormFloat64()*procStd
			}
			x := particles[i]
			predY := x + cfg.CubicObsCoeff*x*x*x
			diff := y - predY
			ll := logNormConst - 0.5*(diff*diff)/cfg.ObsVar
			lw := math.Log(math.Max(weights[i], 1e-300)) + ll
			logW[i] = lw
			if lw > maxLog {
				maxLog = lw
			}
		}

		// Log-sum-exp normalization
		sumExp := 0.0
		for i := 0; i < N; i++ {
			sumExp += math.Exp(logW[i] - maxLog)
		}
		logMarginal += maxLog + math.Log(sumExp)

		sumSqW := 0.0
		mean := 0.0
		for i := 0; i < N; i++ {
			w := math.Exp(logW[i]-maxLog) / sumExp
			weights[i] = w
			sumSqW += w * w
			mean += w * particles[i]
		}
		varSum := 0.0
		for i := 0; i < N; i++ {
			d := particles[i] - mean
			varSum += weights[i] * d * d
		}
		neff := 1.0 / math.Max(sumSqW, 1e-15)
		sumNeff += neff
		if neff < minNeff {
			minNeff = neff
		}

		resampled := false
		if neff < thresh*float64(N) {
			particles = SystematicResample(particles, weights, rng.Float64())
			for i := 0; i < N; i++ {
				weights[i] = invN
			}
			resampled = true
			resampleCount++
		}

		copy(sortedBuf, particles)
		sort.Float64s(sortedBuf)
		q05 := sortedBuf[int(0.05*float64(N-1))]
		q95 := sortedBuf[int(0.95*float64(N-1))]

		estimates[t] = StepEstimate{
			PosteriorMean: mean,
			PosteriorStd:  math.Sqrt(math.Max(0, varSum)),
			Quantile05:    q05,
			Quantile95:    q95,
			EffectiveN:    neff,
			Resampled:     resampled,
		}
	}

	postRMSE := 0.0
	obsRMSE := 0.0
	if len(cfg.TrueStates) == T {
		var sqPost, sqObs float64
		for t := 0; t < T; t++ {
			dp := estimates[t].PosteriorMean - cfg.TrueStates[t]
			do := cfg.Observations[t] - cfg.TrueStates[t]
			sqPost += dp * dp
			sqObs += do * do
		}
		postRMSE = math.Sqrt(sqPost / float64(T))
		obsRMSE = math.Sqrt(sqObs / float64(T))
	}

	return Summary{
		Steps:                 T,
		NumParticles:          N,
		Estimates:             estimates,
		MeanEffectiveN:        sumNeff / float64(T),
		MinEffectiveN:         minNeff,
		ResampleCount:         resampleCount,
		LogMarginalLikelihood: logMarginal,
		PosteriorRMSE:         postRMSE,
		ObservationRMSE:       obsRMSE,
	}, nil
}
