// Origin: github.com/ericsonweah/rawgo/primitives/pareto (NSGA-II Non-Dominated Sorting for Multi-Objective Rollout Topologies)
package deploy

import (
	"errors"
	"math"
	"sort"
)

// RolloutTopologyOption represents a candidate deployment topology evaluated on Latency, Cost, and ErrorRisk.
type RolloutTopologyOption struct {
	TopologyID       string  `json:"topology_id"`
	LatencyMS        float64 `json:"latency_ms"`
	HourlyCostUSD    float64 `json:"hourly_cost_usd"`
	FailureRiskBps   float64 `json:"failure_risk_bps"`
	ParetoRank       int     `json:"pareto_rank"`
	CrowdingDistance float64 `json:"crowding_distance"`
}

func rolloutDominates(a, b RolloutTopologyOption) bool {
	if a.LatencyMS > b.LatencyMS || a.HourlyCostUSD > b.HourlyCostUSD || a.FailureRiskBps > b.FailureRiskBps {
		return false
	}
	return a.LatencyMS < b.LatencyMS || a.HourlyCostUSD < b.HourlyCostUSD || a.FailureRiskBps < b.FailureRiskBps
}

// RankRolloutTopologiesNSGA2 partitions deployment rollout candidates into Pareto fronts
// and computes NSGA-II crowding distances across (LatencyMS, HourlyCostUSD, FailureRiskBps).
func RankRolloutTopologiesNSGA2(options []RolloutTopologyOption) ([]RolloutTopologyOption, error) {
	n := len(options)
	if n == 0 {
		return nil, errors.New("deploy: empty rollout topology options")
	}
	out := make([]RolloutTopologyOption, n)
	copy(out, options)

	domCount := make([]int, n)
	domSet := make([][]int, n)
	var fronts [][]int
	var f0 []int

	for p := 0; p < n; p++ {
		for q := 0; q < n; q++ {
			if p == q {
				continue
			}
			if rolloutDominates(out[p], out[q]) {
				domSet[p] = append(domSet[p], q)
			} else if rolloutDominates(out[q], out[p]) {
				domCount[p]++
			}
		}
		if domCount[p] == 0 {
			out[p].ParetoRank = 0
			f0 = append(f0, p)
		}
	}
	fronts = append(fronts, f0)
	rank := 0
	for len(fronts[rank]) > 0 {
		var next []int
		for _, p := range fronts[rank] {
			for _, q := range domSet[p] {
				domCount[q]--
				if domCount[q] == 0 {
					out[q].ParetoRank = rank + 1
					next = append(next, q)
				}
			}
		}
		if len(next) == 0 {
			break
		}
		fronts = append(fronts, next)
		rank++
	}

	objOf := func(opt RolloutTopologyOption, m int) float64 {
		switch m {
		case 0:
			return opt.LatencyMS
		case 1:
			return opt.HourlyCostUSD
		default:
			return opt.FailureRiskBps
		}
	}

	for _, front := range fronts {
		l := len(front)
		if l <= 2 {
			for _, idx := range front {
				out[idx].CrowdingDistance = 1e9
			}
			continue
		}
		order := make([]int, l)
		copy(order, front)
		for m := 0; m < 3; m++ {
			sort.Slice(order, func(i, j int) bool {
				return objOf(out[order[i]], m) < objOf(out[order[j]], m)
			})
			out[order[0]].CrowdingDistance = 1e9
			out[order[l-1]].CrowdingDistance = 1e9
			span := objOf(out[order[l-1]], m) - objOf(out[order[0]], m)
			if span <= 1e-12 {
				continue
			}
			for i := 1; i < l-1; i++ {
				if out[order[i]].CrowdingDistance < 1e8 {
					out[order[i]].CrowdingDistance += math.Abs(objOf(out[order[i+1]], m)-objOf(out[order[i-1]], m)) / span
				}
			}
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].ParetoRank != out[j].ParetoRank {
			return out[i].ParetoRank < out[j].ParetoRank
		}
		return out[i].CrowdingDistance > out[j].CrowdingDistance
	})
	return out, nil
}
