package gossip

import (
	"errors"
	"math"
)

// GossipMixingReport holds the stationary rumor distribution, Kemeny constant, and TV mixing steps
// of a peer-to-peer gossip walk matrix.
type GossipMixingReport struct {
	NumPeers               int       `json:"num_peers"`
	StationaryDistribution []float64 `json:"stationary_distribution"`
	KemenyConstant         float64   `json:"kemeny_constant"`
	MixingSteps            int       `json:"mixing_steps"`
	EntropyRateBits        float64   `json:"entropy_rate_bits"`
}

// AnalyzeGossipErgodicMixingAndKemeny computes the stationary peer-selection distribution,
// Kemeny's constant, and total-variation mixing steps of a row-stochastic gossip fan-out matrix.
func AnalyzeGossipErgodicMixingAndKemeny(transitionMatrix [][]float64, epsilon float64) (GossipMixingReport, error) {
	n := len(transitionMatrix)
	if n == 0 {
		return GossipMixingReport{}, errors.New("gossip: empty transition matrix")
	}
	for i := 0; i < n; i++ {
		if len(transitionMatrix[i]) != n {
			return GossipMixingReport{}, errors.New("gossip: non-square transition matrix")
		}
	}
	if epsilon <= 0 || epsilon >= 1 {
		epsilon = 1e-3
	}

	pi := make([]float64, n)
	for i := range pi {
		pi[i] = 1.0 / float64(n)
	}
	nxt := make([]float64, n)
	for it := 0; it < 1500; it++ {
		for j := 0; j < n; j++ {
			s := 0.5 * pi[j]
			for i := 0; i < n; i++ {
				s += 0.5 * pi[i] * transitionMatrix[i][j]
			}
			nxt[j] = s
		}
		var diff float64
		for j := 0; j < n; j++ {
			diff += math.Abs(nxt[j] - pi[j])
			pi[j] = nxt[j]
		}
		if diff < 1e-13 {
			break
		}
	}

	// Invert Z = (I - P + 1*pi^T)^{-1}
	aug := make([][]float64, n)
	for i := 0; i < n; i++ {
		aug[i] = make([]float64, 2*n)
		for j := 0; j < n; j++ {
			v := -transitionMatrix[i][j] + pi[j]
			if i == j {
				v += 1.0
			}
			aug[i][j] = v
		}
		aug[i][n+i] = 1.0
	}
	for col := 0; col < n; col++ {
		piv := col
		for r := col + 1; r < n; r++ {
			if math.Abs(aug[r][col]) > math.Abs(aug[piv][col]) {
				piv = r
			}
		}
		aug[col], aug[piv] = aug[piv], aug[col]
		div := aug[col][col]
		for j := 0; j < 2*n; j++ {
			aug[col][j] /= div
		}
		for r := 0; r < n; r++ {
			if r != col {
				f := aug[r][col]
				for j := 0; j < 2*n; j++ {
					aug[r][j] -= f * aug[col][j]
				}
			}
		}
	}
	var traceZ float64
	for i := 0; i < n; i++ {
		traceZ += aug[i][n+i]
	}

	var entropy float64
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			if transitionMatrix[i][j] > 1e-15 {
				entropy -= pi[i] * transitionMatrix[i][j] * math.Log2(transitionMatrix[i][j])
			}
		}
	}

	pt := make([][]float64, n)
	ptNxt := make([][]float64, n)
	for i := 0; i < n; i++ {
		pt[i] = make([]float64, n)
		ptNxt[i] = make([]float64, n)
		copy(pt[i], transitionMatrix[i])
	}
	mix := 1
	for step := 1; step <= 250; step++ {
		maxTV := 0.0
		for i := 0; i < n; i++ {
			var l1 float64
			for j := 0; j < n; j++ {
				l1 += math.Abs(pt[i][j] - pi[j])
			}
			if 0.5*l1 > maxTV {
				maxTV = 0.5 * l1
			}
		}
		mix = step
		if maxTV <= epsilon {
			break
		}
		for i := 0; i < n; i++ {
			for j := 0; j < n; j++ {
				var s float64
				for k := 0; k < n; k++ {
					s += pt[i][k] * transitionMatrix[k][j]
				}
				ptNxt[i][j] = s
			}
		}
		for i := 0; i < n; i++ {
			copy(pt[i], ptNxt[i])
		}
	}

	return GossipMixingReport{
		NumPeers:               n,
		StationaryDistribution: pi,
		KemenyConstant:         traceZ - 1.0,
		MixingSteps:            mix,
		EntropyRateBits:        entropy,
	}, nil
}
