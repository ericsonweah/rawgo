package waf

import (
	"errors"
	"math"
)

// PayloadKolmogorovAnomalyScore holds the Lempel-Ziv complexity and Cilibrasi-Vitányi NCD distance
// of an inspected HTTP payload against baseline benign traffic templates.
type PayloadKolmogorovAnomalyScore struct {
	PayloadLength        int     `json:"payload_length"`
	LZPhraseCount        int     `json:"lz_phrase_count"`
	NormalizedComplexity float64 `json:"normalized_complexity"`
	MinBaselineNCD       float64 `json:"min_baseline_ncd"`
	IsAnomalous          bool    `json:"is_anomalous"`
}

func lz76Bits(data []byte) (int, float64, float64) {
	n := len(data)
	if n == 0 {
		return 0, 0, 0
	}
	seen := make(map[string]bool)
	c := 0
	i := 0
	for i < n {
		j := i + 1
		for j <= n {
			sub := string(data[i:j])
			if !seen[sub] || j == n {
				seen[sub] = true
				c++
				break
			}
			j++
		}
		i = j
	}
	norm := 1.0
	if n > 1 {
		norm = float64(c) * math.Log2(float64(n)) / float64(n)
	}
	bits := float64(c) * (math.Log2(float64(c+1)) + 8.0)
	return c, norm, bits
}

// ScorePayloadKolmogorovNCDAnomaly computes the parameter-free Normalized Compression Distance (NCD)
// between a candidate request payload and a corpus of benign baseline payloads, flagging obfuscated/polymorphic payloads.
func ScorePayloadKolmogorovNCDAnomaly(payload []byte, benignBaselines [][]byte, ncdThreshold float64) (PayloadKolmogorovAnomalyScore, error) {
	if len(payload) == 0 || len(benignBaselines) == 0 {
		return PayloadKolmogorovAnomalyScore{}, errors.New("waf: payload and benignBaselines must not be empty")
	}
	if ncdThreshold <= 0 {
		ncdThreshold = 0.72
	}
	c, norm, zx := lz76Bits(payload)
	minNCD := 1e18

	for _, base := range benignBaselines {
		if len(base) == 0 {
			continue
		}
		_, _, zy := lz76Bits(base)
		xy := make([]byte, 0, len(payload)+len(base))
		xy = append(xy, payload...)
		xy = append(xy, base...)
		_, _, zxy := lz76Bits(xy)

		minZ := math.Min(zx, zy)
		maxZ := math.Max(zx, zy)
		ncd := 0.0
		if maxZ > 0 {
			ncd = math.Max(0, (zxy-minZ)/maxZ)
		}
		if ncd < minNCD {
			minNCD = ncd
		}
	}

	return PayloadKolmogorovAnomalyScore{
		PayloadLength:        len(payload),
		LZPhraseCount:        c,
		NormalizedComplexity: norm,
		MinBaselineNCD:       minNCD,
		IsAnomalous:          minNCD >= ncdThreshold,
	}, nil
}
