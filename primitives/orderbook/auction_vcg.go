package orderbook

import "errors"

// CombinatorialBlockVCGReport summarizes a Clarke-pivot VCG combinatorial block auction.
type CombinatorialBlockVCGReport struct {
	OptimalWelfare       float64            `json:"optimalWelfare"`
	TotalVCGRevenue      float64            `json:"totalVCGRevenue"`
	WinningBidders       []string           `json:"winningBidders"`
	ClarkePayments       map[string]float64 `json:"clarkePayments"`
	IndividuallyRational bool               `json:"individuallyRational"`
}

// ClearCombinatorialBlockVCG runs a native branch-and-bound Winner Determination Problem
// solver and computes Clarke pivot externality payments for multi-tranche block bids.
func ClearCombinatorialBlockVCG(numTranches int, bidders []string, trancheMasks []uint64, valuations []float64) (CombinatorialBlockVCGReport, error) {
	n := len(bidders)
	if numTranches <= 0 || n == 0 || len(trancheMasks) != n || len(valuations) != n {
		return CombinatorialBlockVCGReport{}, errors.New("orderbook: invalid VCG inputs")
	}

	solve := func(excl string) (float64, []int) {
		best := 0.0
		var bestIdx []int
		usedB := make(map[string]bool)
		var dfs func(pos int, mask uint64, val float64, cur []int)
		dfs = func(pos int, mask uint64, val float64, cur []int) {
			if val > best {
				best = val
				bestIdx = append([]int(nil), cur...)
			}
			if pos >= n {
				return
			}
			b := bidders[pos]
			if b != excl && !usedB[b] && (trancheMasks[pos]&mask) == 0 && valuations[pos] > 0 {
				usedB[b] = true
				dfs(pos+1, mask|trancheMasks[pos], val+valuations[pos], append(cur, pos))
				usedB[b] = false
			}
			dfs(pos+1, mask, val, cur)
		}
		dfs(0, 0, 0, nil)
		return best, bestIdx
	}

	optW, wins := solve("")
	payments := make(map[string]float64, len(wins))
	winNames := make([]string, 0, len(wins))
	rev := 0.0
	ir := true
	for _, idx := range wins {
		b := bidders[idx]
		wWithout, _ := solve(b)
		p := wWithout - (optW - valuations[idx])
		if p < 0 && p > -1e-12 {
			p = 0
		}
		if p < -1e-9 || valuations[idx]-p < -1e-9 {
			ir = false
		}
		payments[b] = p
		winNames = append(winNames, b)
		rev += p
	}
	return CombinatorialBlockVCGReport{
		OptimalWelfare:       optW,
		TotalVCGRevenue:      rev,
		WinningBidders:       winNames,
		ClarkePayments:       payments,
		IndividuallyRational: ir,
	}, nil
}
