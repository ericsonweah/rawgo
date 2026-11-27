package telemetry

import (
	"fmt"
	"math"
)

// TelemetryHMMRegimeReport summarizes Baum-Welch EM latent regime learning on discrete telemetry states.
type TelemetryHMMRegimeReport struct {
	NumStates                int         `json:"num_states"`
	NumSymbols               int         `json:"num_symbols"`
	Iterations               int         `json:"iterations"`
	InitialLogLikelihood     float64     `json:"initial_log_likelihood"`
	FinalLogLikelihood       float64     `json:"final_log_likelihood"`
	LogLikelihoodImprovement float64     `json:"log_likelihood_improvement"`
	TransitionMatrix         [][]float64 `json:"transition_matrix"`
	EmissionMatrix           [][]float64 `json:"emission_matrix"`
	ViterbiRegimes           []int       `json:"viterbi_regimes"`
	MonotonicAscentVerified  bool        `json:"monotonic_ascent_verified"`
}

// LearnTelemetryRegimeHMMBaumWelch learns a latent Hidden Markov Model over discrete telemetry severity
// symbols using scaled Baum-Welch Forward-Backward EM and decodes the Viterbi regime sequence.
// Self-contained inside primitives/telemetry (zero sibling imports).
func LearnTelemetryRegimeHMMBaumWelch(numStates, numSymbols int, observations []int, maxIter int) (TelemetryHMMRegimeReport, error) {
	T := len(observations)
	if numStates < 2 || numSymbols < 2 || T < 4 {
		return TelemetryHMMRegimeReport{}, fmt.Errorf("telemetry: invalid HMM dimensions")
	}
	if maxIter <= 0 {
		maxIter = 30
	}
	norm := func(r []float64) {
		s := 0.0
		for i, v := range r {
			if v < 1e-9 {
				r[i] = 1e-9
			}
			s += r[i]
		}
		for i := range r {
			r[i] /= s
		}
	}

	pi := make([]float64, numStates)
	A := make([][]float64, numStates)
	B := make([][]float64, numStates)
	for i := 0; i < numStates; i++ {
		pi[i] = 1.0 + 0.1*float64(i+1)
		A[i] = make([]float64, numStates)
		for j := 0; j < numStates; j++ {
			if i == j {
				A[i][j] = 0.7
			} else {
				A[i][j] = 0.3 / float64(numStates-1)
			}
		}
		norm(A[i])
		B[i] = make([]float64, numSymbols)
		for k := 0; k < numSymbols; k++ {
			B[i][k] = 1.0 + 0.25*math.Sin(float64((i+1)*(k+2)))
		}
		norm(B[i])
	}
	norm(pi)

	alpha := make([][]float64, T)
	beta := make([][]float64, T)
	gamma := make([][]float64, T)
	for t := 0; t < T; t++ {
		alpha[t] = make([]float64, numStates)
		beta[t] = make([]float64, numStates)
		gamma[t] = make([]float64, numStates)
	}
	scale := make([]float64, T)
	xi := make([][][]float64, T-1)
	for t := 0; t < T-1; t++ {
		xi[t] = make([][]float64, numStates)
		for i := 0; i < numStates; i++ {
			xi[t][i] = make([]float64, numStates)
		}
	}

	fb := func() float64 {
		s0 := 0.0
		for i := 0; i < numStates; i++ {
			alpha[0][i] = pi[i] * B[i][observations[0]]
			s0 += alpha[0][i]
		}
		scale[0] = 1.0 / math.Max(s0, 1e-300)
		for i := 0; i < numStates; i++ {
			alpha[0][i] *= scale[0]
		}
		for t := 1; t < T; t++ {
			st := 0.0
			for j := 0; j < numStates; j++ {
				sum := 0.0
				for i := 0; i < numStates; i++ {
					sum += alpha[t-1][i] * A[i][j]
				}
				alpha[t][j] = sum * B[j][observations[t]]
				st += alpha[t][j]
			}
			scale[t] = 1.0 / math.Max(st, 1e-300)
			for j := 0; j < numStates; j++ {
				alpha[t][j] *= scale[t]
			}
		}
		for i := 0; i < numStates; i++ {
			beta[T-1][i] = scale[T-1]
		}
		for t := T - 2; t >= 0; t-- {
			for i := 0; i < numStates; i++ {
				sum := 0.0
				for j := 0; j < numStates; j++ {
					sum += A[i][j] * B[j][observations[t+1]] * beta[t+1][j]
				}
				beta[t][i] = sum * scale[t]
			}
		}
		for t := 0; t < T-1; t++ {
			den := 0.0
			for i := 0; i < numStates; i++ {
				for j := 0; j < numStates; j++ {
					v := alpha[t][i] * A[i][j] * B[j][observations[t+1]] * beta[t+1][j]
					xi[t][i][j] = v
					den += v
				}
			}
			den = math.Max(den, 1e-300)
			for i := 0; i < numStates; i++ {
				g := 0.0
				for j := 0; j < numStates; j++ {
					xi[t][i][j] /= den
					g += xi[t][i][j]
				}
				gamma[t][i] = g
			}
		}
		denL := 0.0
		for i := 0; i < numStates; i++ {
			gamma[T-1][i] = alpha[T-1][i] * beta[T-1][i]
			denL += gamma[T-1][i]
		}
		denL = math.Max(denL, 1e-300)
		for i := 0; i < numStates; i++ {
			gamma[T-1][i] /= denL
		}
		ll := 0.0
		for t := 0; t < T; t++ {
			ll -= math.Log(scale[t])
		}
		return ll
	}

	initLL := fb()
	prevLL := initLL
	monotonic := true
	iters := 0
	for it := 1; it <= maxIter; it++ {
		iters = it
		for i := 0; i < numStates; i++ {
			pi[i] = gamma[0][i]
		}
		norm(pi)
		for i := 0; i < numStates; i++ {
			denA := 0.0
			for t := 0; t < T-1; t++ {
				denA += gamma[t][i]
			}
			denA = math.Max(denA, 1e-300)
			for j := 0; j < numStates; j++ {
				numA := 0.0
				for t := 0; t < T-1; t++ {
					numA += xi[t][i][j]
				}
				A[i][j] = numA / denA
			}
			norm(A[i])
			denB := denA + gamma[T-1][i]
			for k := 0; k < numSymbols; k++ {
				numB := 0.0
				for t := 0; t < T; t++ {
					if observations[t] == k {
						numB += gamma[t][i]
					}
				}
				B[i][k] = numB / denB
			}
			norm(B[i])
		}
		curLL := fb()
		if curLL < prevLL-1e-5 {
			monotonic = false
		}
		if math.Abs(curLL-prevLL) <= 1e-6 {
			prevLL = curLL
			break
		}
		prevLL = curLL
	}

	// Viterbi decoding
	dp := make([][]float64, T)
	back := make([][]int, T)
	for t := 0; t < T; t++ {
		dp[t] = make([]float64, numStates)
		back[t] = make([]int, numStates)
	}
	for i := 0; i < numStates; i++ {
		dp[0][i] = math.Log(pi[i]) + math.Log(B[i][observations[0]])
	}
	for t := 1; t < T; t++ {
		for j := 0; j < numStates; j++ {
			best := math.Inf(-1)
			bi := 0
			for i := 0; i < numStates; i++ {
				c := dp[t-1][i] + math.Log(A[i][j]) + math.Log(B[j][observations[t]])
				if c > best {
					best = c
					bi = i
				}
			}
			dp[t][j] = best
			back[t][j] = bi
		}
	}
	path := make([]int, T)
	if dp[T-1][1] > dp[T-1][0] {
		path[T-1] = 1
	}
	for t := T - 1; t >= 1; t-- {
		path[t-1] = back[t][path[t]]
	}

	return TelemetryHMMRegimeReport{
		NumStates:                numStates,
		NumSymbols:               numSymbols,
		Iterations:               iters,
		InitialLogLikelihood:     initLL,
		FinalLogLikelihood:       prevLL,
		LogLikelihoodImprovement: prevLL - initLL,
		TransitionMatrix:         A,
		EmissionMatrix:           B,
		ViterbiRegimes:           path,
		MonotonicAscentVerified:  monotonic,
	}, nil
}
