package ergodic

import (
	"errors"
	"math"
)

var (
	// ErrInvalidTransitionMatrix indicates a non-square or non-row-stochastic transition matrix.
	ErrInvalidTransitionMatrix = errors.New("ergodic: transition matrix must be non-empty, square, and row-stochastic")
)

// ErgodicChainReport holds the stationary distribution, Kemeny-Snell fundamental matrix Z,
// mean first-passage times M, Kemeny's constant, entropy rate, and mixing time.
type ErgodicChainReport struct {
	NumStates              int         `json:"num_states"`
	StationaryDistribution []float64   `json:"stationary_distribution"`
	FundamentalMatrixZ     [][]float64 `json:"fundamental_matrix_z"`
	MeanFirstPassageTime   [][]float64 `json:"mean_first_passage_time"`
	KemenyConstant         float64     `json:"kemeny_constant"`
	EntropyRateBits        float64     `json:"entropy_rate_bits"`
	SecondEigenvalueMod    float64     `json:"second_eigenvalue_mod"`
	SpectralGap            float64     `json:"spectral_gap"`
	MixingTimeSteps        int         `json:"mixing_time_steps"`
	IsReversible           bool        `json:"is_reversible"`
}

// CFTPSampleResult holds the Propp-Wilson Coupling-from-the-Past exact stationary sample and coalescence horizon.
type CFTPSampleResult struct {
	SampledState      int       `json:"sampled_state"`
	CoalescenceDepth  int       `json:"coalescence_depth"`
	EmpiricalFreqs    []float64 `json:"empirical_freqs"`
	TotalVariationErr float64   `json:"total_variation_err"`
}

func invertMatrix(a [][]float64) ([][]float64, error) {
	n := len(a)
	aug := make([][]float64, n)
	for i := 0; i < n; i++ {
		aug[i] = make([]float64, 2*n)
		copy(aug[i][:n], a[i])
		aug[i][n+i] = 1.0
	}
	for col := 0; col < n; col++ {
		pivot := col
		maxVal := math.Abs(aug[col][col])
		for row := col + 1; row < n; row++ {
			if math.Abs(aug[row][col]) > maxVal {
				maxVal = math.Abs(aug[row][col])
				pivot = row
			}
		}
		if maxVal < 1e-12 {
			return nil, ErrInvalidTransitionMatrix
		}
		aug[col], aug[pivot] = aug[pivot], aug[col]
		div := aug[col][col]
		for j := 0; j < 2*n; j++ {
			aug[col][j] /= div
		}
		for row := 0; row < n; row++ {
			if row == col {
				continue
			}
			factor := aug[row][col]
			if math.Abs(factor) < 1e-15 {
				continue
			}
			for j := 0; j < 2*n; j++ {
				aug[row][j] -= factor * aug[col][j]
			}
		}
	}
	inv := make([][]float64, n)
	for i := 0; i < n; i++ {
		inv[i] = make([]float64, n)
		copy(inv[i], aug[i][n:2*n])
	}
	return inv, nil
}

// AnalyzeMarkovChainErgodicity computes the stationary distribution pi, Kemeny-Snell fundamental matrix Z,
// mean first-passage times M, Kemeny's constant, entropy rate, reversibility, and TV mixing time.
func AnalyzeMarkovChainErgodicity(p [][]float64, tvEpsilon float64) (ErgodicChainReport, error) {
	n := len(p)
	if n == 0 {
		return ErgodicChainReport{}, ErrInvalidTransitionMatrix
	}
	for i := 0; i < n; i++ {
		if len(p[i]) != n {
			return ErgodicChainReport{}, ErrInvalidTransitionMatrix
		}
		var sum float64
		for j := 0; j < n; j++ {
			if p[i][j] < -1e-9 {
				return ErgodicChainReport{}, ErrInvalidTransitionMatrix
			}
			sum += p[i][j]
		}
		if math.Abs(sum-1.0) > 1e-5 {
			return ErgodicChainReport{}, ErrInvalidTransitionMatrix
		}
	}
	if tvEpsilon <= 0 || tvEpsilon >= 1 {
		tvEpsilon = 1e-3
	}

	// Solve pi * P = pi with sum(pi) = 1 via damped power iteration on (I + P)/2 (aperiodic lazy chain)
	pi := make([]float64, n)
	for i := range pi {
		pi[i] = 1.0 / float64(n)
	}
	nxt := make([]float64, n)
	for iter := 0; iter < 2000; iter++ {
		for j := 0; j < n; j++ {
			s := 0.5 * pi[j]
			for i := 0; i < n; i++ {
				s += 0.5 * pi[i] * p[i][j]
			}
			nxt[j] = s
		}
		var diff float64
		for j := 0; j < n; j++ {
			diff += math.Abs(nxt[j] - pi[j])
			pi[j] = nxt[j]
		}
		if diff < 1e-14 {
			break
		}
	}

	// Fundamental Matrix Z = (I - P + 1 * pi^T)^{-1}
	mat := make([][]float64, n)
	for i := 0; i < n; i++ {
		mat[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			val := -p[i][j] + pi[j]
			if i == j {
				val += 1.0
			}
			mat[i][j] = val
		}
	}
	z, err := invertMatrix(mat)
	if err != nil {
		return ErgodicChainReport{}, err
	}

	// Mean First-Passage Time M_{ij} = (Z_{jj} - Z_{ij}) / pi_j for i != j, and M_{ii} = 1 / pi_i
	mfpt := make([][]float64, n)
	var traceZ float64
	for i := 0; i < n; i++ {
		traceZ += z[i][i]
		mfpt[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			if pi[j] <= 1e-12 {
				continue
			}
			if i == j {
				mfpt[i][j] = 1.0 / pi[i]
			} else {
				mfpt[i][j] = (z[j][j] - z[i][j]) / pi[j]
			}
		}
	}
	kemeny := traceZ - 1.0

	// Entropy rate H(X) = - sum_i pi_i sum_j P_{ij} log2(P_{ij})
	var entropy float64
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			if p[i][j] > 1e-15 {
				entropy -= pi[i] * p[i][j] * math.Log2(p[i][j])
			}
		}
	}

	// Detailed balance reversibility check: pi_i P_{ij} == pi_j P_{ji}
	reversible := true
	for i := 0; i < n && reversible; i++ {
		for j := i + 1; j < n; j++ {
			if math.Abs(pi[i]*p[i][j]-pi[j]*p[j][i]) > 1e-5 {
				reversible = false
				break
			}
		}
	}

	// Exact Total-Variation mixing time and second-largest eigenvalue modulus estimation
	// Propagate P^t from all initial states until max_i 0.5 * ||P^t(i, .) - pi||_1 <= tvEpsilon
	pt := make([][]float64, n)
	ptNext := make([][]float64, n)
	for i := 0; i < n; i++ {
		pt[i] = make([]float64, n)
		ptNext[i] = make([]float64, n)
		copy(pt[i], p[i])
	}
	mixSteps := 1
	var prevTV, currTV float64
	for step := 1; step <= 500; step++ {
		maxTV := 0.0
		for i := 0; i < n; i++ {
			var l1 float64
			for j := 0; j < n; j++ {
				l1 += math.Abs(pt[i][j] - pi[j])
			}
			tv := 0.5 * l1
			if tv > maxTV {
				maxTV = tv
			}
		}
		if step == 3 {
			prevTV = maxTV
		} else if step == 4 {
			currTV = maxTV
		}
		if maxTV <= tvEpsilon {
			mixSteps = step
			break
		}
		mixSteps = step
		for i := 0; i < n; i++ {
			for j := 0; j < n; j++ {
				var s float64
				for k := 0; k < n; k++ {
					s += pt[i][k] * p[k][j]
				}
				ptNext[i][j] = s
			}
		}
		for i := 0; i < n; i++ {
			copy(pt[i], ptNext[i])
		}
	}
	lambda2 := 0.0
	if prevTV > 1e-12 && currTV > 0 {
		lambda2 = math.Min(0.9999, currTV/prevTV)
	}
	gap := 1.0 - lambda2

	return ErgodicChainReport{
		NumStates:              n,
		StationaryDistribution: pi,
		FundamentalMatrixZ:     z,
		MeanFirstPassageTime:   mfpt,
		KemenyConstant:         kemeny,
		EntropyRateBits:        entropy,
		SecondEigenvalueMod:    lambda2,
		SpectralGap:            gap,
		MixingTimeSteps:        mixSteps,
		IsReversible:           reversible,
	}, nil
}

func splitMixUniform(seed uint64, step int64) float64 {
	z := seed + uint64(step)*0x9E3779B97F4A7C15
	z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
	z = (z ^ (z >> 27)) * 0x94D049BB133111EB
	z = z ^ (z >> 31)
	return float64(z>>11) / float64(uint64(1)<<53)
}

// SampleCouplingFromThePast runs Propp-Wilson exact Coupling-from-the-Past (CFTP) over numSamples
// independent seeds and compares empirical frequencies against the exact stationary distribution.
func SampleCouplingFromThePast(p [][]float64, numSamples int, baseSeed uint64) (CFTPSampleResult, error) {
	rep, err := AnalyzeMarkovChainErgodicity(p, 1e-3)
	if err != nil {
		return CFTPSampleResult{}, err
	}
	n := rep.NumStates
	if numSamples <= 0 {
		numSamples = 256
	}

	// Precompute cumulative row CDFs for inverse-CDF grand coupling
	cdf := make([][]float64, n)
	for i := 0; i < n; i++ {
		cdf[i] = make([]float64, n)
		var acc float64
		for j := 0; j < n; j++ {
			acc += p[i][j]
			cdf[i][j] = acc
		}
		cdf[i][n-1] = 1.0
	}

	stepFn := func(state int, u float64) int {
		for j := 0; j < n-1; j++ {
			if u <= cdf[state][j] {
				return j
			}
		}
		return n - 1
	}

	counts := make([]int, n)
	var firstSample, firstDepth int

	for s := 0; s < numSamples; s++ {
		seed := baseSeed + uint64(s)*7919
		horizon := 1
		sampled := 0
		for horizon <= 2048 {
			states := make([]int, n)
			for i := 0; i < n; i++ {
				states[i] = i
			}
			for t := -horizon; t < 0; t++ {
				u := splitMixUniform(seed, int64(t))
				for i := 0; i < n; i++ {
					states[i] = stepFn(states[i], u)
				}
			}
			coalesced := true
			for i := 1; i < n; i++ {
				if states[i] != states[0] {
					coalesced = false
					break
				}
			}
			if coalesced {
				sampled = states[0]
				break
			}
			horizon *= 2
		}
		if s == 0 {
			firstSample = sampled
			firstDepth = horizon
		}
		counts[sampled]++
	}

	freqs := make([]float64, n)
	var tvErr float64
	for i := 0; i < n; i++ {
		freqs[i] = float64(counts[i]) / float64(numSamples)
		tvErr += 0.5 * math.Abs(freqs[i]-rep.StationaryDistribution[i])
	}

	return CFTPSampleResult{
		SampledState:      firstSample,
		CoalescenceDepth:  firstDepth,
		EmpiricalFreqs:    freqs,
		TotalVariationErr: tvErr,
	}, nil
}
