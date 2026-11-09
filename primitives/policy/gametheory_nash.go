package policy

import (
	"errors"
	"math"
)

// SecurityPostureEquilibrium represents a Stackelberg / Minimax randomized security policy
// defense allocation against an adaptive adversary across attack surfaces.
type SecurityPostureEquilibrium struct {
	DefenderAllocation []float64 `json:"defender_allocation"`
	AttackerStrategy   []float64 `json:"attacker_strategy"`
	WorstCaseLoss      float64   `json:"worst_case_loss"`
}

// ComputeMinimaxSecurityPosture computes the game-theoretic minimax defender inspection/throttling
// allocation across n targets with loss matrix lossIfUnprotected[target] and mitigationEfficacy[target]
// using Hart & Mas-Colell Regret Matching natively inside primitives/policy.
func ComputeMinimaxSecurityPosture(targetLosses, mitigationEfficacy []float64, iterations int) (SecurityPostureEquilibrium, error) {
	n := len(targetLosses)
	if n == 0 || len(mitigationEfficacy) != n {
		return SecurityPostureEquilibrium{}, errors.New("policy: invalid security target vectors")
	}
	if iterations <= 0 {
		iterations = 4000
	}
	// Defender chooses target i to fortify; Attacker chooses target j to attack.
	// If i == j, defender loss is targetLosses[j] * (1 - mitigationEfficacy[j]); else targetLosses[j].
	// Defender utility is -Loss(i, j).
	regretDef := make([]float64, n)
	regretAtk := make([]float64, n)
	sumDef := make([]float64, n)
	sumAtk := make([]float64, n)
	p := make([]float64, n)
	q := make([]float64, n)

	match := func(reg, out []float64) {
		var s float64
		for _, r := range reg {
			if r > 0 {
				s += r
			}
		}
		if s > 1e-15 {
			for i, r := range reg {
				if r > 0 {
					out[i] = r / s
				} else {
					out[i] = 0
				}
			}
			return
		}
		for i := range out {
			out[i] = 1.0 / float64(len(out))
		}
	}

	lossAt := func(defIdx, atkIdx int) float64 {
		if defIdx == atkIdx {
			return targetLosses[atkIdx] * (1.0 - mitigationEfficacy[atkIdx])
		}
		return targetLosses[atkIdx]
	}

	for it := 0; it < iterations; it++ {
		match(regretDef, p)
		match(regretAtk, q)
		for i := 0; i < n; i++ {
			sumDef[i] += p[i]
			sumAtk[i] += q[i]
		}
		defUtil := make([]float64, n)
		gameVal := 0.0
		for i := 0; i < n; i++ {
			var u float64
			for j := 0; j < n; j++ {
				u += (-lossAt(i, j)) * q[j]
			}
			defUtil[i] = u
			gameVal += p[i] * u
		}
		atkUtil := make([]float64, n)
		for j := 0; j < n; j++ {
			var u float64
			for i := 0; i < n; i++ {
				u += p[i] * lossAt(i, j)
			}
			atkUtil[j] = u
		}
		for i := 0; i < n; i++ {
			regretDef[i] = math.Max(0, regretDef[i]+(defUtil[i]-gameVal))
			regretAtk[i] = math.Max(0, regretAtk[i]+(atkUtil[i]-(-gameVal)))
		}
	}

	avgP := make([]float64, n)
	avgQ := make([]float64, n)
	for i := 0; i < n; i++ {
		avgP[i] = sumDef[i] / float64(iterations)
		avgQ[i] = sumAtk[i] / float64(iterations)
	}
	worstLoss := 0.0
	for j := 0; j < n; j++ {
		var l float64
		for i := 0; i < n; i++ {
			l += avgP[i] * lossAt(i, j)
		}
		if l > worstLoss {
			worstLoss = l
		}
	}

	return SecurityPostureEquilibrium{
		DefenderAllocation: avgP,
		AttackerStrategy:   avgQ,
		WorstCaseLoss:      worstLoss,
	}, nil
}
