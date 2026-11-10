package ai

import (
	"fmt"
	"math"
)

// AgentEvidenceFocalSet represents a subset mask over candidate hypotheses and its BPA mass.
type AgentEvidenceFocalSet struct {
	Mask uint64  `json:"mask"`
	Mass float64 `json:"mass"`
}

// AgentDempsterShaferReport summarizes multi-agent evidence fusion via Dempster's Rule of Combination.
type AgentDempsterShaferReport struct {
	NumHypotheses       int       `json:"num_hypotheses"`
	ConflictMass        float64   `json:"conflict_mass"`
	SingletonBelief     []float64 `json:"singleton_belief"`
	SingletonPlaus      []float64 `json:"singleton_plaus"`
	PignisticBetP       []float64 `json:"pignistic_betp"`
	BestHypothesisIndex int       `json:"best_hypothesis_index"`
	SubadditiveVerified bool      `json:"subadditive_verified"`
}

// FuseMultiAgentEvidenceDempster combines two independent agent BPA mass functions over N hypotheses
// using Dempster's Orthogonal Sum Rule and computes Belief/Plausibility intervals and Smets BetP.
// Self-contained inside primitives/ai (zero sibling imports).
func FuseMultiAgentEvidenceDempster(numHypotheses int, agentA, agentB []AgentEvidenceFocalSet) (AgentDempsterShaferReport, error) {
	if numHypotheses < 1 || numHypotheses > 30 {
		return AgentDempsterShaferReport{}, fmt.Errorf("ai: numHypotheses must be in [1, 30]")
	}
	fullMask := (uint64(1) << uint(numHypotheses)) - 1

	normalize := func(src []AgentEvidenceFocalSet) (map[uint64]float64, error) {
		m := make(map[uint64]float64)
		sum := 0.0
		for _, f := range src {
			mask := f.Mask & fullMask
			if mask == 0 || f.Mass <= 0 {
				continue
			}
			m[mask] += f.Mass
			sum += f.Mass
		}
		if sum <= 1e-12 {
			return nil, fmt.Errorf("ai: empty or zero BPA source")
		}
		for k, v := range m {
			m[k] = v / sum
		}
		return m, nil
	}

	mA, err := normalize(agentA)
	if err != nil {
		return AgentDempsterShaferReport{}, err
	}
	mB, err := normalize(agentB)
	if err != nil {
		return AgentDempsterShaferReport{}, err
	}

	combined := make(map[uint64]float64)
	conflict := 0.0
	for kA, vA := range mA {
		for kB, vB := range mB {
			inter := kA & kB
			if inter == 0 {
				conflict += vA * vB
			} else {
				combined[inter] += vA * vB
			}
		}
	}
	if conflict >= 1.0-1e-12 {
		return AgentDempsterShaferReport{}, fmt.Errorf("ai: total conflict K=1 between agents")
	}
	norm := 1.0 / (1.0 - conflict)
	for k, v := range combined {
		combined[k] = v * norm
	}

	bel := make([]float64, numHypotheses)
	pl := make([]float64, numHypotheses)
	betP := make([]float64, numHypotheses)
	subadditive := true

	for i := 0; i < numHypotheses; i++ {
		bit := uint64(1) << uint(i)
		bel[i] = combined[bit]
		for mask, v := range combined {
			if (mask & bit) != 0 {
				pl[i] += v
				// Count bits in mask for Smets Pignistic share
				card := 0
				for b := 0; b < numHypotheses; b++ {
					if (mask & (uint64(1) << uint(b))) != 0 {
						card++
					}
				}
				if card > 0 {
					betP[i] += v / float64(card)
				}
			}
		}
		if bel[i] > pl[i]+1e-9 {
			subadditive = false
		}
	}

	bestIdx := 0
	for i := 1; i < numHypotheses; i++ {
		if betP[i] > betP[bestIdx] {
			bestIdx = i
		}
	}
	betSum := 0.0
	for _, p := range betP {
		betSum += p
	}
	if math.Abs(betSum-1.0) > 1e-9 {
		subadditive = false
	}

	return AgentDempsterShaferReport{
		NumHypotheses:       numHypotheses,
		ConflictMass:        conflict,
		SingletonBelief:     bel,
		SingletonPlaus:      pl,
		PignisticBetP:       betP,
		BestHypothesisIndex: bestIdx,
		SubadditiveVerified: subadditive,
	}, nil
}
