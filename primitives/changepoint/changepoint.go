// Package changepoint implements a zero-dependency Pruned Exact Linear Time (PELT)
// structural break segmentation solver, Adams-MacKay Bayesian Online Changepoint Detection
// (BOCPD) run-length posterior recursion, and Page's two-sided tabular CUSUM detector.
package changepoint

import (
	"errors"
	"math"
)

// Config parameterizes PELT, BOCPD, and CUSUM changepoint analysis over a 1D signal.
type Config struct {
	Signal        []float64 `json:"signal"`
	PenaltyBeta   float64   `json:"penaltyBeta"`   // BIC penalty beta (default 2*sigma^2*ln(n))
	MinSegLen     int       `json:"minSegLen"`     // minimum segment length (>= 1)
	HazardLambda  float64   `json:"hazardLambda"`  // BOCPD constant hazard 1/lambda (default 25.0)
	PriorScale    float64   `json:"priorScale"`    // BOCPD Gaussian observation std (default 1.0)
	CUSUMAllowance float64  `json:"cusumAllowance"`
	CUSUMThreshold float64  `json:"cusumThreshold"`
}

// Segment describes a stationary piecewise-constant regime identified by PELT.
type Segment struct {
	Start int     `json:"start"` // inclusive index
	End   int     `json:"end"`   // exclusive index
	Mean  float64 `json:"mean"`
	Cost  float64 `json:"cost"`  // sum of squared residuals
}

// Analysis summarizes PELT exact segmentation, BOCPD run-length change probabilities, and CUSUM alarms.
type Analysis struct {
	Length                 int       `json:"length"`
	PenaltyBeta            float64   `json:"penaltyBeta"`
	Changepoints           []int     `json:"changepoints"` // interior start indices of new regimes
	Segments               []Segment `json:"segments"`
	TotalPenalizedCost     float64   `json:"totalPenalizedCost"`
	BOCPDChangeProbs       []float64 `json:"bocpdChangeProbs"`
	BOCPDMapRunLengths     []int     `json:"bocpdMapRunLengths"`
	CUSUMAlarmIndices      []int     `json:"cusumAlarmIndices"`
	CandidatesPrunedByPELT int       `json:"candidatesPrunedByPELT"`
}

// DetectChangepoints runs PELT exact penalized partitioning, Adams-MacKay BOCPD, and Page's CUSUM.
func DetectChangepoints(cfg Config) (Analysis, error) {
	n := len(cfg.Signal)
	if n < 4 {
		return Analysis{}, errors.New("changepoint: signal length must be >= 4")
	}
	minLen := cfg.MinSegLen
	if minLen < 1 {
		minLen = 2
	}
	beta := cfg.PenaltyBeta
	if beta <= 0 {
		beta = 4.0 * math.Log(float64(n))
	}

	// Prefix sums for O(1) Gaussian quadratic segment cost C(y_{s+1:t}) = sum (y_i - mu)^2
	pref := make([]float64, n+1)
	prefSq := make([]float64, n+1)
	for i, v := range cfg.Signal {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return Analysis{}, errors.New("changepoint: signal contains NaN or Inf")
		}
		pref[i+1] = pref[i] + v
		prefSq[i+1] = prefSq[i] + v*v
	}

	segCost := func(s, t int) (float64, float64) {
		cnt := float64(t - s)
		if cnt <= 0 {
			return 0, 0
		}
		sum := pref[t] - pref[s]
		sumSq := prefSq[t] - prefSq[s]
		mean := sum / cnt
		cost := sumSq - sum*mean
		if cost < 0 {
			cost = 0
		}
		return cost, mean
	}

	// 1. Killick-Fearnhead-Eckley Pruned Exact Linear Time (PELT)
	F := make([]float64, n+1)
	prevCP := make([]int, n+1)
	for t := 1; t <= n; t++ {
		F[t] = math.Inf(1)
	}
	F[0] = -beta

	candidates := []int{0}
	prunedCount := 0

	for t := minLen; t <= n; t++ {
		if t-minLen > 0 && t-minLen >= minLen {
			candidates = append(candidates, t-minLen)
		}
		bestVal := math.Inf(1)
		bestTau := 0
		for _, tau := range candidates {
			if t-tau < minLen {
				continue
			}
			c, _ := segCost(tau, t)
			val := F[tau] + c + beta
			if val < bestVal {
				bestVal = val
				bestTau = tau
			}
		}
		F[t] = bestVal
		prevCP[t] = bestTau

		// PELT Inequality Pruning: if F[tau] + C(tau, t) >= F[t], tau can never be optimal for s > t
		nextCand := make([]int, 0, len(candidates))
		for _, tau := range candidates {
			if t-tau < minLen {
				nextCand = append(nextCand, tau)
				continue
			}
			c, _ := segCost(tau, t)
			if F[tau]+c <= F[t]+1e-12 {
				nextCand = append(nextCand, tau)
			} else {
				prunedCount++
			}
		}
		candidates = nextCand
	}

	// Backtrack segments
	var revSegs []Segment
	var revCPs []int
	cur := n
	for cur > 0 {
		tau := prevCP[cur]
		c, m := segCost(tau, cur)
		revSegs = append(revSegs, Segment{
			Start: tau,
			End:   cur,
			Mean:  m,
			Cost:  c,
		})
		if tau > 0 {
			revCPs = append(revCPs, tau)
		}
		cur = tau
	}
	segs := make([]Segment, len(revSegs))
	for i := range revSegs {
		segs[i] = revSegs[len(revSegs)-1-i]
	}
	cps := make([]int, len(revCPs))
	for i := range revCPs {
		cps[i] = revCPs[len(revCPs)-1-i]
	}

	// 2. Adams-MacKay Bayesian Online Changepoint Detection (BOCPD) with conjugate Gaussian-Gaussian updates
	hazard := 1.0 / 25.0
	if cfg.HazardLambda > 1.0 {
		hazard = 1.0 / cfg.HazardLambda
	}
	sigma := cfg.PriorScale
	if sigma <= 0 {
		sigma = 1.0
	}
	sigma2 := sigma * sigma

	// Run-length distribution R[r] for r in [0..t]
	R := []float64{1.0}
	muR := []float64{cfg.Signal[0]}
	varR := []float64{sigma2}

	changeProbs := make([]float64, n)
	mapRunLen := make([]int, n)

	for t := 0; t < n; t++ {
		x := cfg.Signal[t]
		// Predictive probabilities pi_r = N(x | mu_r, var_r + sigma^2)
		nextR := make([]float64, t+2)
		nextMu := make([]float64, t+2)
		nextVar := make([]float64, t+2)
		nextMu[0] = x
		nextVar[0] = sigma2

		cpMass := 0.0
		totalMass := 0.0
		for r := 0; r <= t; r++ {
			predVar := varR[r] + sigma2
			diff := x - muR[r]
			predProb := math.Exp(-0.5*diff*diff/predVar) / math.Sqrt(2.0*math.Pi*predVar)
			if predProb < 1e-300 {
				predProb = 1e-300
			}
			growth := R[r] * predProb * (1.0 - hazard)
			cp := R[r] * predProb * hazard
			nextR[r+1] = growth
			cpMass += cp
			totalMass += growth + cp

			// Posterior parameter update for run length r+1
			invVar := 1.0/varR[r] + 1.0/sigma2
			newVar := 1.0 / invVar
			newMu := newVar * (muR[r]/varR[r] + x/sigma2)
			nextMu[r+1] = newMu
			nextVar[r+1] = newVar
		}
		nextR[0] = cpMass
		bestR := 0
		bestProb := -1.0
		for r := 0; r <= t+1; r++ {
			nextR[r] /= totalMass
			if nextR[r] > bestProb {
				bestProb = nextR[r]
				bestR = r
			}
		}
		// Probability of recent changepoint (run length <= 1)
		cpScore := nextR[0]
		if len(nextR) > 1 {
			cpScore += nextR[1]
		}
		changeProbs[t] = cpScore
		mapRunLen[t] = bestR
		R = nextR
		muR = nextMu
		varR = nextVar
	}

	// 3. Page's two-sided tabular CUSUM referenced to initial segment mean
	refMean := segs[0].Mean
	kAllow := cfg.CUSUMAllowance
	if kAllow <= 0 {
		kAllow = 0.5 * sigma
	}
	hThresh := cfg.CUSUMThreshold
	if hThresh <= 0 {
		hThresh = 4.0 * sigma
	}
	var sPos, sNeg float64
	var alarms []int
	for i, x := range cfg.Signal {
		sPos = math.Max(0, sPos+(x-refMean)-kAllow)
		sNeg = math.Max(0, sNeg-(x-refMean)-kAllow)
		if sPos > hThresh || sNeg > hThresh {
			alarms = append(alarms, i)
			sPos, sNeg = 0, 0
		}
	}

	return Analysis{
		Length:                 n,
		PenaltyBeta:            beta,
		Changepoints:           cps,
		Segments:               segs,
		TotalPenalizedCost:     F[n],
		BOCPDChangeProbs:       changeProbs,
		BOCPDMapRunLengths:     mapRunLen,
		CUSUMAlarmIndices:      alarms,
		CandidatesPrunedByPELT: prunedCount,
	}, nil
}
