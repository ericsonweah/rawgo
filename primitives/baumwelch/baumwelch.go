package baumwelch

import (
	"fmt"
	"math"
)

// HMMRequest configures Baum-Welch Forward-Backward EM training and Viterbi MAP decoding.
type HMMRequest struct {
	NumStates       int         `json:"num_states"`
	NumSymbols      int         `json:"num_symbols"`
	Observations    []int       `json:"observations"`
	InitialPi       []float64   `json:"initial_pi,omitempty"`
	InitialA        [][]float64 `json:"initial_a,omitempty"`
	InitialB        [][]float64 `json:"initial_b,omitempty"`
	MaxIterations   int         `json:"max_iterations"`
	Tolerance       float64     `json:"tolerance"`
	LaplaceSmooth   float64     `json:"laplace_smooth"`
}

// HMMResult reports learned HMM parameters, log-likelihood trajectory, Viterbi MAP states,
// and monotonic EM ascent / stochastic matrix certificates.
type HMMResult struct {
	NumStates                 int         `json:"num_states"`
	NumSymbols                int         `json:"num_symbols"`
	SequenceLength            int         `json:"sequence_length"`
	Iterations                int         `json:"iterations"`
	Converged                 bool        `json:"converged"`
	InitialLogLikelihood      float64     `json:"initial_log_likelihood"`
	FinalLogLikelihood        float64     `json:"final_log_likelihood"`
	LogLikelihoodImprovement  float64     `json:"log_likelihood_improvement"`
	LogLikelihoodHistory      []float64   `json:"log_likelihood_history"`
	LearnedPi                 []float64   `json:"learned_pi"`
	LearnedA                  [][]float64 `json:"learned_a"`
	LearnedB                  [][]float64 `json:"learned_b"`
	PosteriorGamma            [][]float64 `json:"posterior_gamma"`
	ViterbiPath               []int       `json:"viterbi_path"`
	ViterbiLogProb            float64     `json:"viterbi_log_prob"`
	MonotonicAscentVerified   bool        `json:"monotonic_ascent_verified"`
	StochasticMatricesVerified bool       `json:"stochastic_matrices_verified"`
}

func normalizeRow(row []float64, eps float64) {
	sum := 0.0
	for i, v := range row {
		if v < eps {
			row[i] = eps
		}
		sum += row[i]
	}
	if sum <= 0 {
		u := 1.0 / float64(len(row))
		for i := range row {
			row[i] = u
		}
		return
	}
	for i := range row {
		row[i] /= sum
	}
}

// TrainAndDecodeHMM runs the Baum-Welch (Forward-Backward Expectation-Maximization) algorithm
// with Rabiner-Juang scaling factors to learn HMM parameters (pi, A, B), verifies monotonic
// log-likelihood ascent and row-stochasticity, and decodes the Viterbi MAP state sequence.
func TrainAndDecodeHMM(req HMMRequest) (HMMResult, error) {
	N := req.NumStates
	M := req.NumSymbols
	T := len(req.Observations)
	if N < 2 || N > 64 {
		return HMMResult{}, fmt.Errorf("baumwelch: num_states must be in [2, 64]")
	}
	if M < 2 || M > 128 {
		return HMMResult{}, fmt.Errorf("baumwelch: num_symbols must be in [2, 128]")
	}
	if T < 2 || T > 10000 {
		return HMMResult{}, fmt.Errorf("baumwelch: observations length must be in [2, 10000]")
	}
	for t, obs := range req.Observations {
		if obs < 0 || obs >= M {
			return HMMResult{}, fmt.Errorf("baumwelch: observation[%d]=%d out of range [0, %d)", t, obs, M)
		}
	}

	maxIter := req.MaxIterations
	if maxIter <= 0 {
		maxIter = 50
	}
	if maxIter > 500 {
		maxIter = 500
	}
	tol := req.Tolerance
	if tol <= 0 {
		tol = 1e-6
	}
	smooth := req.LaplaceSmooth
	if smooth <= 0 {
		smooth = 1e-9
	}

	pi := make([]float64, N)
	if len(req.InitialPi) == N {
		copy(pi, req.InitialPi)
	} else {
		for i := 0; i < N; i++ {
			pi[i] = 1.0 + 0.1*float64(i+1)
		}
	}
	normalizeRow(pi, smooth)

	A := make([][]float64, N)
	for i := 0; i < N; i++ {
		A[i] = make([]float64, N)
		if len(req.InitialA) == N && len(req.InitialA[i]) == N {
			copy(A[i], req.InitialA[i])
		} else {
			for j := 0; j < N; j++ {
				if i == j {
					A[i][j] = 0.65 + 0.03*float64(i)
				} else {
					A[i][j] = (0.35 - 0.03*float64(i)) / float64(N-1)
				}
			}
		}
		normalizeRow(A[i], smooth)
	}

	B := make([][]float64, N)
	for i := 0; i < N; i++ {
		B[i] = make([]float64, M)
		if len(req.InitialB) == N && len(req.InitialB[i]) == M {
			copy(B[i], req.InitialB[i])
		} else {
			for k := 0; k < M; k++ {
				// Break symmetry deterministically across states and symbols
				B[i][k] = 1.0 + 0.25*math.Sin(float64((i+1)*(k+2)))
			}
		}
		normalizeRow(B[i], smooth)
	}

	alpha := make([][]float64, T)
	beta := make([][]float64, T)
	gamma := make([][]float64, T)
	for t := 0; t < T; t++ {
		alpha[t] = make([]float64, N)
		beta[t] = make([]float64, N)
		gamma[t] = make([]float64, N)
	}
	scale := make([]float64, T)
	xi := make([][][]float64, T-1)
	for t := 0; t < T-1; t++ {
		xi[t] = make([][]float64, N)
		for i := 0; i < N; i++ {
			xi[t][i] = make([]float64, N)
		}
	}

	forwardBackward := func() float64 {
		// Scaled forward pass
		s0 := 0.0
		o0 := req.Observations[0]
		for i := 0; i < N; i++ {
			alpha[0][i] = pi[i] * B[i][o0]
			s0 += alpha[0][i]
		}
		if s0 <= 1e-300 {
			s0 = 1e-300
		}
		scale[0] = 1.0 / s0
		for i := 0; i < N; i++ {
			alpha[0][i] *= scale[0]
		}

		for t := 1; t < T; t++ {
			ot := req.Observations[t]
			st := 0.0
			for j := 0; j < N; j++ {
				sum := 0.0
				for i := 0; i < N; i++ {
					sum += alpha[t-1][i] * A[i][j]
				}
				alpha[t][j] = sum * B[j][ot]
				st += alpha[t][j]
			}
			if st <= 1e-300 {
				st = 1e-300
			}
			scale[t] = 1.0 / st
			for j := 0; j < N; j++ {
				alpha[t][j] *= scale[t]
			}
		}

		// Scaled backward pass
		for i := 0; i < N; i++ {
			beta[T-1][i] = scale[T-1]
		}
		for t := T - 2; t >= 0; t-- {
			ot1 := req.Observations[t+1]
			for i := 0; i < N; i++ {
				sum := 0.0
				for j := 0; j < N; j++ {
					sum += A[i][j] * B[j][ot1] * beta[t+1][j]
				}
				beta[t][i] = sum * scale[t]
			}
		}

		// Compute gamma and xi posteriors
		for t := 0; t < T-1; t++ {
			ot1 := req.Observations[t+1]
			denom := 0.0
			for i := 0; i < N; i++ {
				for j := 0; j < N; j++ {
					val := alpha[t][i] * A[i][j] * B[j][ot1] * beta[t+1][j]
					xi[t][i][j] = val
					denom += val
				}
			}
			if denom <= 1e-300 {
				denom = 1e-300
			}
			for i := 0; i < N; i++ {
				g := 0.0
				for j := 0; j < N; j++ {
					xi[t][i][j] /= denom
					g += xi[t][i][j]
				}
				gamma[t][i] = g
			}
		}
		denomLast := 0.0
		for i := 0; i < N; i++ {
			v := alpha[T-1][i] * beta[T-1][i]
			gamma[T-1][i] = v
			denomLast += v
		}
		if denomLast <= 1e-300 {
			denomLast = 1e-300
		}
		for i := 0; i < N; i++ {
			gamma[T-1][i] /= denomLast
		}

		logL := 0.0
		for t := 0; t < T; t++ {
			logL -= math.Log(scale[t])
		}
		return logL
	}

	llHist := make([]float64, 0, maxIter+1)
	prevLL := forwardBackward()
	llHist = append(llHist, prevLL)
	monotonicOK := true
	converged := false
	iters := 0

	for it := 1; it <= maxIter; it++ {
		iters = it
		// M-step: re-estimate pi, A, B
		for i := 0; i < N; i++ {
			pi[i] = gamma[0][i]
		}
		normalizeRow(pi, smooth)

		for i := 0; i < N; i++ {
			denomA := 0.0
			for t := 0; t < T-1; t++ {
				denomA += gamma[t][i]
			}
			if denomA <= 1e-300 {
				denomA = 1e-300
			}
			for j := 0; j < N; j++ {
				numA := 0.0
				for t := 0; t < T-1; t++ {
					numA += xi[t][i][j]
				}
				A[i][j] = numA / denomA
			}
			normalizeRow(A[i], smooth)

			denomB := denomA + gamma[T-1][i]
			if denomB <= 1e-300 {
				denomB = 1e-300
			}
			for k := 0; k < M; k++ {
				numB := 0.0
				for t := 0; t < T; t++ {
					if req.Observations[t] == k {
						numB += gamma[t][i]
					}
				}
				B[i][k] = numB / denomB
			}
			normalizeRow(B[i], smooth)
		}

		curLL := forwardBackward()
		llHist = append(llHist, curLL)
		if curLL < prevLL-1e-5 {
			monotonicOK = false
		}
		if math.Abs(curLL-prevLL) <= tol {
			converged = true
			prevLL = curLL
			break
		}
		prevLL = curLL
	}

	// Viterbi MAP decoding in log-space using learned (pi, A, B)
	dp := make([][]float64, T)
	back := make([][]int, T)
	for t := 0; t < T; t++ {
		dp[t] = make([]float64, N)
		back[t] = make([]int, N)
	}
	for i := 0; i < N; i++ {
		dp[0][i] = math.Log(math.Max(pi[i], 1e-300)) + math.Log(math.Max(B[i][req.Observations[0]], 1e-300))
	}
	for t := 1; t < T; t++ {
		ot := req.Observations[t]
		for j := 0; j < N; j++ {
			bestVal := math.Inf(-1)
			bestIdx := 0
			emitLog := math.Log(math.Max(B[j][ot], 1e-300))
			for i := 0; i < N; i++ {
				cand := dp[t-1][i] + math.Log(math.Max(A[i][j], 1e-300)) + emitLog
				if cand > bestVal {
					bestVal = cand
					bestIdx = i
				}
			}
			dp[t][j] = bestVal
			back[t][j] = bestIdx
		}
	}

	bestFinalProb := math.Inf(-1)
	bestFinalState := 0
	for i := 0; i < N; i++ {
		if dp[T-1][i] > bestFinalProb {
			bestFinalProb = dp[T-1][i]
			bestFinalState = i
		}
	}
	viterbiPath := make([]int, T)
	viterbiPath[T-1] = bestFinalState
	for t := T - 1; t >= 1; t-- {
		viterbiPath[t-1] = back[t][viterbiPath[t]]
	}

	// Verify row-stochasticity of pi, A, B
	stochOK := true
	sumPi := 0.0
	for _, v := range pi {
		sumPi += v
	}
	if math.Abs(sumPi-1.0) > 1e-7 {
		stochOK = false
	}
	for i := 0; i < N; i++ {
		sA := 0.0
		for _, v := range A[i] {
			sA += v
		}
		sB := 0.0
		for _, v := range B[i] {
			sB += v
		}
		if math.Abs(sA-1.0) > 1e-7 || math.Abs(sB-1.0) > 1e-7 {
			stochOK = false
		}
	}

	initLL := llHist[0]
	finalLL := llHist[len(llHist)-1]

	return HMMResult{
		NumStates:                  N,
		NumSymbols:                 M,
		SequenceLength:             T,
		Iterations:                 iters,
		Converged:                  converged,
		InitialLogLikelihood:       initLL,
		FinalLogLikelihood:         finalLL,
		LogLikelihoodImprovement:   finalLL - initLL,
		LogLikelihoodHistory:       llHist,
		LearnedPi:                  pi,
		LearnedA:                   A,
		LearnedB:                   B,
		PosteriorGamma:             gamma,
		ViterbiPath:                viterbiPath,
		ViterbiLogProb:             bestFinalProb,
		MonotonicAscentVerified:    monotonicOK,
		StochasticMatricesVerified: stochOK,
	}, nil
}
