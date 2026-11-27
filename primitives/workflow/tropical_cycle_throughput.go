package workflow

import "errors"

// CyclicStageDependency represents a directed stage-to-stage transition with latency (ms) in a cyclic workflow.
type CyclicStageDependency struct {
	FromStage int     `json:"from_stage"`
	ToStage   int     `json:"to_stage"`
	LatencyMs float64 `json:"latency_ms"`
}

// MaxPlusThroughputReport holds Karp's critical cycle period (lambda*) and steady-state throughput (cycles/sec).
type MaxPlusThroughputReport struct {
	NumStages             int     `json:"num_stages"`
	CriticalCyclePeriodMs float64 `json:"critical_cycle_period_ms"`
	SteadyStateHz         float64 `json:"steady_state_hz"`
	MinCyclePeriodMs      float64 `json:"min_cycle_period_ms"`
}

// AnalyzeCyclicWorkflowMaxPlusThroughput computes the exact Max-Plus spectral radius (critical cycle period)
// and steady-state throughput of a cyclic pipeline using Karp's O(n^3) mean-cycle algorithm.
func AnalyzeCyclicWorkflowMaxPlusThroughput(numStages int, deps []CyclicStageDependency) (MaxPlusThroughputReport, error) {
	if numStages <= 0 || len(deps) == 0 {
		return MaxPlusThroughputReport{}, errors.New("workflow: requires positive numStages and non-empty dependencies")
	}
	const posInf = 1e18
	const negInf = -1e18

	minAdj := make([][]float64, numStages)
	negMaxAdj := make([][]float64, numStages)
	for i := 0; i < numStages; i++ {
		minAdj[i] = make([]float64, numStages)
		negMaxAdj[i] = make([]float64, numStages)
		for j := 0; j < numStages; j++ {
			minAdj[i][j] = posInf
			negMaxAdj[i][j] = posInf
		}
	}
	for _, d := range deps {
		if d.FromStage >= 0 && d.FromStage < numStages && d.ToStage >= 0 && d.ToStage < numStages {
			if d.LatencyMs < minAdj[d.FromStage][d.ToStage] {
				minAdj[d.FromStage][d.ToStage] = d.LatencyMs
			}
			if -d.LatencyMs < negMaxAdj[d.FromStage][d.ToStage] {
				negMaxAdj[d.FromStage][d.ToStage] = -d.LatencyMs
			}
		}
	}

	karp := func(adj [][]float64) float64 {
		dp := make([][]float64, numStages+1)
		for k := 0; k <= numStages; k++ {
			dp[k] = make([]float64, numStages)
			for v := 0; v < numStages; v++ {
				if k == 0 {
					dp[k][v] = 0
				} else {
					dp[k][v] = posInf
				}
			}
		}
		for k := 1; k <= numStages; k++ {
			for u := 0; u < numStages; u++ {
				if dp[k-1][u] >= posInf*0.5 {
					continue
				}
				for v := 0; v < numStages; v++ {
					if adj[u][v] < posInf*0.5 && dp[k-1][u]+adj[u][v] < dp[k][v] {
						dp[k][v] = dp[k-1][u] + adj[u][v]
					}
				}
			}
		}
		best := posInf
		for v := 0; v < numStages; v++ {
			if dp[numStages][v] >= posInf*0.5 {
				continue
			}
			maxR := negInf
			for k := 0; k < numStages; k++ {
				if dp[k][v] < posInf*0.5 {
					r := (dp[numStages][v] - dp[k][v]) / float64(numStages-k)
					if r > maxR {
						maxR = r
					}
				}
			}
			if maxR > negInf*0.5 && maxR < best {
				best = maxR
			}
		}
		return best
	}

	minMean := karp(minAdj)
	maxMean := -karp(negMaxAdj)
	var hz float64
	if maxMean > 0 {
		hz = 1000.0 / maxMean
	}

	return MaxPlusThroughputReport{
		NumStages:             numStages,
		CriticalCyclePeriodMs: maxMean,
		SteadyStateHz:         hz,
		MinCyclePeriodMs:      minMean,
	}, nil
}
