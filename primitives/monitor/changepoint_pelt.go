package monitor

import (
	"errors"
	"math"
)

// SLOChengpointPELTReport summarizes Pruned Exact Linear Time (PELT) structural break
// segmentation across a latency or error-rate telemetry window.
type SLOChangepointPELTReport struct {
	Changepoints       []int     `json:"changepoints"`
	SegmentMeans       []float64 `json:"segmentMeans"`
	TotalPenalizedCost float64   `json:"totalPenalizedCost"`
	PrunedCandidates   int       `json:"prunedCandidates"`
}

// DetectSLOLatencyChangepointsPELT runs Killick-Fearnhead-Eckley PELT exact penalized
// segmentation to isolate structural latency regime shifts.
func DetectSLOLatencyChangepointsPELT(latencies []float64, penaltyBeta float64, minSegLen int) (SLOChangepointPELTReport, error) {
	n := len(latencies)
	if n < 4 {
		return SLOChangepointPELTReport{}, errors.New("monitor: latencies length must be >= 4")
	}
	if minSegLen < 1 {
		minSegLen = 2
	}
	if penaltyBeta <= 0 {
		penaltyBeta = 4.0 * math.Log(float64(n))
	}
	pref := make([]float64, n+1)
	prefSq := make([]float64, n+1)
	for i, v := range latencies {
		pref[i+1] = pref[i] + v
		prefSq[i+1] = prefSq[i] + v*v
	}
	cost := func(s, t int) (float64, float64) {
		cnt := float64(t - s)
		sum := pref[t] - pref[s]
		mean := sum / cnt
		c := (prefSq[t] - prefSq[s]) - sum*mean
		if c < 0 {
			c = 0
		}
		return c, mean
	}

	F := make([]float64, n+1)
	prev := make([]int, n+1)
	for t := 1; t <= n; t++ {
		F[t] = math.Inf(1)
	}
	F[0] = -penaltyBeta
	cands := []int{0}
	pruned := 0

	for t := minSegLen; t <= n; t++ {
		if t-minSegLen >= minSegLen {
			cands = append(cands, t-minSegLen)
		}
		bestV := math.Inf(1)
		bestTau := 0
		for _, tau := range cands {
			if t-tau < minSegLen {
				continue
			}
			c, _ := cost(tau, t)
			if v := F[tau] + c + penaltyBeta; v < bestV {
				bestV = v
				bestTau = tau
			}
		}
		F[t] = bestV
		prev[t] = bestTau
		next := make([]int, 0, len(cands))
		for _, tau := range cands {
			if t-tau < minSegLen {
				next = append(next, tau)
				continue
			}
			c, _ := cost(tau, t)
			if F[tau]+c <= F[t]+1e-12 {
				next = append(next, tau)
			} else {
				pruned++
			}
		}
		cands = next
	}

	var revCP []int
	var revMeans []float64
	cur := n
	for cur > 0 {
		tau := prev[cur]
		_, m := cost(tau, cur)
		revMeans = append(revMeans, m)
		if tau > 0 {
			revCP = append(revCP, tau)
		}
		cur = tau
	}
	cps := make([]int, len(revCP))
	for i := range revCP {
		cps[i] = revCP[len(revCP)-1-i]
	}
	means := make([]float64, len(revMeans))
	for i := range revMeans {
		means[i] = revMeans[len(revMeans)-1-i]
	}
	return SLOChangepointPELTReport{
		Changepoints:       cps,
		SegmentMeans:       means,
		TotalPenalizedCost: F[n],
		PrunedCandidates:   pruned,
	}, nil
}
