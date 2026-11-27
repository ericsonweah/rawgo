package shapley

import (
	"errors"
	"math"
	"math/bits"
)

var (
	// ErrInvalidGame indicates an invalid number of players or mismatched 2^n coalition table size.
	ErrInvalidGame = errors.New("shapley: invalid cooperative game specification")
)

// ShapleyResult holds the exact Shapley values, convexity status, and Core stability diagnostics.
type ShapleyResult struct {
	Players          []string           `json:"players"`
	ShapleyValues    []float64          `json:"shapley_values"`
	AttributionByID  map[string]float64 `json:"attribution_by_id"`
	GrandCoalitionV  float64            `json:"grand_coalition_v"`
	EfficiencyError  float64            `json:"efficiency_error"`
	IsSuperadditive  bool               `json:"is_superadditive"`
	IsConvex         bool               `json:"is_convex"`
	ShapleyInCore    bool               `json:"shapley_in_core"`
	MaxCoalitionExcess float64          `json:"max_coalition_excess"`
}

// VotingPowerResult holds Shapley-Shubik and Banzhaf power indices for a weighted voting game.
type VotingPowerResult struct {
	Players             []string  `json:"players"`
	Weights             []float64 `json:"weights"`
	Quota               float64   `json:"quota"`
	WinningCoalitions   int       `json:"winning_coalitions"`
	SwingCounts         []int     `json:"swing_counts"`
	RawBanzhaf          []float64 `json:"raw_banzhaf"`
	NormalizedBanzhaf   []float64 `json:"normalized_banzhaf"`
	ShapleyShubik       []float64 `json:"shapley_shubik"`
}

func factorialFloat(n int) float64 {
	res := 1.0
	for i := 2; i <= n; i++ {
		res *= float64(i)
	}
	return res
}

// VerifyCoreAllocation checks whether payoff allocation x lies in the Core of (n, coalitionValues)
// and returns (inCore, maxExcess) where maxExcess = max_{0 < S < 2^n-1} (v(S) - sum_{i in S} x[i]).
func VerifyCoreAllocation(n int, coalitionValues []float64, x []float64) (bool, float64) {
	numMasks := 1 << n
	maxExcess := 0.0
	for mask := 1; mask < numMasks-1; mask++ {
		var sumX float64
		for i := 0; i < n; i++ {
			if (mask & (1 << i)) != 0 {
				sumX += x[i]
			}
		}
		excess := coalitionValues[mask] - sumX
		if excess > maxExcess {
			maxExcess = excess
		}
	}
	var totalX float64
	for _, xi := range x {
		totalX += xi
	}
	effDiff := math.Abs(totalX - (coalitionValues[numMasks-1] - coalitionValues[0]))
	inCore := maxExcess <= 1e-9 && effDiff <= 1e-9
	return inCore, maxExcess
}

// ComputeShapleyValues computes the exact Shapley value attribution for an n-player cooperative game
// with characteristic function coalitionValues[mask] (for mask in 0 .. 2^n - 1).
func ComputeShapleyValues(players []string, coalitionValues []float64) (*ShapleyResult, error) {
	n := len(players)
	if n == 0 || n > 16 || len(coalitionValues) != (1<<n) {
		return nil, ErrInvalidGame
	}

	numMasks := 1 << n
	nFact := factorialFloat(n)
	weightBySize := make([]float64, n)
	for s := 0; s < n; s++ {
		weightBySize[s] = (factorialFloat(s) * factorialFloat(n-s-1)) / nFact
	}

	phi := make([]float64, n)
	for i := 0; i < n; i++ {
		bitI := 1 << i
		for mask := 0; mask < numMasks; mask++ {
			if (mask & bitI) != 0 {
				continue
			}
			s := bits.OnesCount(uint(mask))
			marginal := coalitionValues[mask|bitI] - coalitionValues[mask]
			phi[i] += weightBySize[s] * marginal
		}
	}

	grandV := coalitionValues[numMasks-1] - coalitionValues[0]
	var sumPhi float64
	byID := make(map[string]float64, n)
	for i, p := range players {
		sumPhi += phi[i]
		byID[p] = phi[i]
	}

	isSuperadditive := true
	isConvex := true
	for s := 0; s < numMasks; s++ {
		for t := s; t < numMasks; t++ {
			lhs := coalitionValues[s|t] + coalitionValues[s&t]
			rhs := coalitionValues[s] + coalitionValues[t]
			if lhs+1e-9 < rhs {
				isConvex = false
				if (s & t) == 0 && coalitionValues[s|t]+1e-9 < rhs {
					isSuperadditive = false
				}
			}
		}
	}

	inCore, maxExcess := VerifyCoreAllocation(n, coalitionValues, phi)

	return &ShapleyResult{
		Players:            append([]string(nil), players...),
		ShapleyValues:      phi,
		AttributionByID:    byID,
		GrandCoalitionV:    grandV,
		EfficiencyError:    math.Abs(sumPhi - grandV),
		IsSuperadditive:    isSuperadditive,
		IsConvex:           isConvex,
		ShapleyInCore:      inCore,
		MaxCoalitionExcess: maxExcess,
	}, nil
}

// ComputeWeightedVotingPower computes the Banzhaf and Shapley-Shubik power indices
// for a weighted voting game with player weights and winning threshold quota.
func ComputeWeightedVotingPower(players []string, weights []float64, quota float64) (*VotingPowerResult, error) {
	n := len(players)
	if n == 0 || n > 16 || len(weights) != n || quota <= 0 {
		return nil, ErrInvalidGame
	}

	numMasks := 1 << n
	v := make([]float64, numMasks)
	winningCount := 0
	for mask := 0; mask < numMasks; mask++ {
		var wSum float64
		for i := 0; i < n; i++ {
			if (mask & (1 << i)) != 0 {
				wSum += weights[i]
			}
		}
		if wSum >= quota {
			v[mask] = 1.0
			winningCount++
		}
	}

	shapRes, err := ComputeShapleyValues(players, v)
	if err != nil {
		return nil, err
	}

	swings := make([]int, n)
	rawBanzhaf := make([]float64, n)
	normBanzhaf := make([]float64, n)
	totalSwings := 0
	denom := float64(int(1) << (n - 1))

	for i := 0; i < n; i++ {
		bitI := 1 << i
		for mask := 0; mask < numMasks; mask++ {
			if (mask & bitI) != 0 {
				continue
			}
			if v[mask] == 0 && v[mask|bitI] == 1.0 {
				swings[i]++
				totalSwings++
			}
		}
		rawBanzhaf[i] = float64(swings[i]) / denom
	}
	if totalSwings > 0 {
		for i := 0; i < n; i++ {
			normBanzhaf[i] = float64(swings[i]) / float64(totalSwings)
		}
	}

	return &VotingPowerResult{
		Players:           append([]string(nil), players...),
		Weights:           append([]float64(nil), weights...),
		Quota:             quota,
		WinningCoalitions: winningCount,
		SwingCounts:       swings,
		RawBanzhaf:        rawBanzhaf,
		NormalizedBanzhaf: normBanzhaf,
		ShapleyShubik:     shapRes.ShapleyValues,
	}, nil
}
