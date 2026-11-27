// Package analytics includes self-contained cooperative game-theoretic Shapley Value multi-touch
// conversion attribution incorporated from github.com/ericsonweah/rawgo/primitives/shapley per RawGo's zero-dependency policy.
package analytics

import (
	"math"
	"math/bits"
)

// ShapleyChannelAttribution holds the exact Shapley multi-touch revenue attribution and Core stability check.
type ShapleyChannelAttribution struct {
	Channels        []string           `json:"channels"`
	AttributedValue map[string]float64 `json:"attributed_value"`
	TotalConversion float64            `json:"total_conversion"`
	InCore          bool               `json:"in_core"`
	EfficiencyError float64            `json:"efficiency_error"`
}

func analyticsFact(n int) float64 {
	r := 1.0
	for i := 2; i <= n; i++ {
		r *= float64(i)
	}
	return r
}

// ComputeMultiTouchShapleyAttribution computes exact Shapley values across marketing/funnel channels
// for coalition conversion table coalitionValues (size 2^n).
func ComputeMultiTouchShapleyAttribution(channels []string, coalitionValues []float64) *ShapleyChannelAttribution {
	n := len(channels)
	numMasks := 1 << n
	nFact := analyticsFact(n)
	phi := make([]float64, n)
	byCh := make(map[string]float64, n)

	for i := 0; i < n; i++ {
		bitI := 1 << i
		for mask := 0; mask < numMasks; mask++ {
			if (mask & bitI) != 0 {
				continue
			}
			s := bits.OnesCount(uint(mask))
			w := (analyticsFact(s) * analyticsFact(n-s-1)) / nFact
			phi[i] += w * (coalitionValues[mask|bitI] - coalitionValues[mask])
		}
		byCh[channels[i]] = phi[i]
	}

	inCore := true
	for mask := 1; mask < numMasks-1; mask++ {
		var sumX float64
		for i := 0; i < n; i++ {
			if (mask & (1 << i)) != 0 {
				sumX += phi[i]
			}
		}
		if coalitionValues[mask]-sumX > 1e-9 {
			inCore = false
			break
		}
	}

	var sumPhi float64
	for _, v := range phi {
		sumPhi += v
	}
	grand := coalitionValues[numMasks-1] - coalitionValues[0]

	return &ShapleyChannelAttribution{
		Channels:        channels,
		AttributedValue: byCh,
		TotalConversion: grand,
		InCore:          inCore,
		EfficiencyError: math.Abs(sumPhi - grand),
	}
}
