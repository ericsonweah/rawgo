package ai

import "math"

// HMMDecodingResult summarizes Viterbi MAP decoding and Forward-Backward smoothing inside primitives/ai.
type HMMDecodingResult struct {
	MAPStates  []int       `json:"map_states"`
	LogProb    float64     `json:"log_prob"`
	Likelihood float64     `json:"likelihood"`
	Posteriors [][]float64 `json:"posteriors"`
}

// DecodeSequenceHMM runs log-space Viterbi MAP decoding and Forward-Backward smoothing over a discrete observation sequence.
func DecodeSequenceHMM(pi []float64, transA, emitB [][]float64, obs []int) HMMDecodingResult {
	n := len(pi)
	if n == 0 || len(obs) == 0 {
		return HMMDecodingResult{}
	}
	tLen := len(obs)
	safeLog := func(p float64) float64 {
		if p <= 0 {
			return -1e300
		}
		return math.Log(p)
	}

	dp := make([][]float64, tLen)
	back := make([][]int, tLen)
	alpha := make([][]float64, tLen)
	beta := make([][]float64, tLen)
	for t := 0; t < tLen; t++ {
		dp[t] = make([]float64, n)
		back[t] = make([]int, n)
		alpha[t] = make([]float64, n)
		beta[t] = make([]float64, n)
	}

	for i := 0; i < n; i++ {
		dp[0][i] = safeLog(pi[i]) + safeLog(emitB[i][obs[0]])
		alpha[0][i] = pi[i] * emitB[i][obs[0]]
		beta[tLen-1][i] = 1.0
	}

	for t := 1; t < tLen; t++ {
		o := obs[t]
		for j := 0; j < n; j++ {
			bestVal := math.Inf(-1)
			bestPrev := 0
			sumAlpha := 0.0
			for i := 0; i < n; i++ {
				cand := dp[t-1][i] + safeLog(transA[i][j])
				if cand > bestVal {
					bestVal = cand
					bestPrev = i
				}
				sumAlpha += alpha[t-1][i] * transA[i][j]
			}
			dp[t][j] = bestVal + safeLog(emitB[j][o])
			back[t][j] = bestPrev
			alpha[t][j] = sumAlpha * emitB[j][o]
		}
	}

	for t := tLen - 2; t >= 0; t-- {
		oNext := obs[t+1]
		for i := 0; i < n; i++ {
			sumBeta := 0.0
			for j := 0; j < n; j++ {
				sumBeta += transA[i][j] * emitB[j][oNext] * beta[t+1][j]
			}
			beta[t][i] = sumBeta
		}
	}

	bestLast := 0
	bestLogProb := dp[tLen-1][0]
	likelihood := alpha[tLen-1][0]
	for i := 1; i < n; i++ {
		if dp[tLen-1][i] > bestLogProb {
			bestLogProb = dp[tLen-1][i]
			bestLast = i
		}
		likelihood += alpha[tLen-1][i]
	}

	mapPath := make([]int, tLen)
	mapPath[tLen-1] = bestLast
	for t := tLen - 1; t >= 1; t-- {
		mapPath[t-1] = back[t][mapPath[t]]
	}

	post := make([][]float64, tLen)
	for t := 0; t < tLen; t++ {
		post[t] = make([]float64, n)
		norm := 0.0
		for i := 0; i < n; i++ {
			post[t][i] = alpha[t][i] * beta[t][i]
			norm += post[t][i]
		}
		if norm > 0 {
			for i := 0; i < n; i++ {
				post[t][i] /= norm
			}
		}
	}

	return HMMDecodingResult{
		MAPStates:  mapPath,
		LogProb:    bestLogProb,
		Likelihood: likelihood,
		Posteriors: post,
	}
}
