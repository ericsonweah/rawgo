package gametheory

import (
	"errors"
	"math"
)

// MCTSUCTNimReport summarizes Kocsis-Szepesvari UCT Monte Carlo Tree Search and Sprague-Grundy
// XOR Nim-sum cross-verification inside primitives/gametheory.
type MCTSUCTNimReport struct {
	Heaps                      []int   `json:"heaps"`
	NimSumXOR                  int     `json:"nim_sum_xor"`
	Iterations                 int     `json:"iterations"`
	BestAction                 int     `json:"best_action"`
	RootWinValueEstimate       float64 `json:"root_win_value_estimate"`
	VisitConservationVerified  bool    `json:"visit_conservation_verified"`
	SpragueGrundyMatchVerified bool    `json:"sprague_grundy_match_verified"`
}

type mctsNimNode struct {
	heaps    []int
	player   int // +1 or -1
	parent   *mctsNimNode
	action   int
	untried  []int
	children []*mctsNimNode
	visits   int
	valSum   float64
}

func mctsNimLegal(heaps []int) []int {
	var out []int
	for i, h := range heaps {
		for r := 1; r <= h; r++ {
			out = append(out, i*100+r)
		}
	}
	return out
}

func mctsNimApply(heaps []int, act int) []int {
	nh := make([]int, len(heaps))
	copy(nh, heaps)
	nh[act/100] -= act % 100
	return nh
}

// SearchZeroSumGameMCTSUCT runs Kocsis-Szepesvari UCT Monte Carlo Tree Search on a multi-heap
// normal-play Nim game and verifies that the chosen move achieves zero Sprague-Grundy XOR Nim-sum
// whenever the root position is winning (XOR != 0), self-contained inside primitives/gametheory.
func SearchZeroSumGameMCTSUCT(heaps []int, iterations int, seed uint64) (MCTSUCTNimReport, error) {
	if len(heaps) == 0 {
		return MCTSUCTNimReport{}, errors.New("gametheory: heaps must not be empty")
	}
	nimXOR := 0
	nonZero := false
	for _, h := range heaps {
		if h < 0 || h > 20 {
			return MCTSUCTNimReport{}, errors.New("gametheory: heap sizes must be in [0, 20]")
		}
		if h > 0 {
			nonZero = true
		}
		nimXOR ^= h
	}
	if !nonZero {
		return MCTSUCTNimReport{}, errors.New("gametheory: terminal all-zero Nim position")
	}
	if iterations <= 0 {
		iterations = 2500
	}
	if seed == 0 {
		seed = 0x9E3779B97F4A7C15
	}
	randInt := func(n int) int {
		seed ^= seed >> 12
		seed ^= seed << 25
		seed ^= seed >> 27
		return int((seed * 0x2545F4914F6CDD1D) % uint64(n))
	}

	root := &mctsNimNode{
		heaps:   append([]int(nil), heaps...),
		player:  1,
		action:  -1,
		untried: mctsNimLegal(heaps),
	}

	for it := 0; it < iterations; it++ {
		n := root
		for len(n.untried) == 0 && len(n.children) > 0 {
			bestSc := -1e18
			var bestCh *mctsNimNode
			pSign := float64(n.player)
			for _, ch := range n.children {
				sc := pSign*(ch.valSum/float64(ch.visits)) + math.Sqrt2*math.Sqrt(math.Log(float64(n.visits))/float64(ch.visits))
				if sc > bestSc {
					bestSc = sc
					bestCh = ch
				}
			}
			n = bestCh
		}
		if len(n.untried) > 0 {
			ix := randInt(len(n.untried))
			act := n.untried[ix]
			n.untried[ix] = n.untried[len(n.untried)-1]
			n.untried = n.untried[:len(n.untried)-1]
			nh := mctsNimApply(n.heaps, act)
			ch := &mctsNimNode{
				heaps:   nh,
				player:  -n.player,
				parent:  n,
				action:  act,
				untried: mctsNimLegal(nh),
			}
			n.children = append(n.children, ch)
			n = ch
		}

		simH := append([]int(nil), n.heaps...)
		simP := n.player
		for {
			acts := mctsNimLegal(simH)
			if len(acts) == 0 {
				break
			}
			act := acts[randInt(len(acts))]
			simH[act/100] -= act % 100
			simP = -simP
		}
		outcome := float64(-simP)
		for cur := n; cur != nil; cur = cur.parent {
			cur.visits++
			cur.valSum += outcome
		}
	}

	bestVisits := -1
	bestAct := -1
	childSum := 0
	for _, ch := range root.children {
		childSum += ch.visits
		if ch.visits > bestVisits {
			bestVisits = ch.visits
			bestAct = ch.action
		}
	}
	sgOK := true
	if nimXOR != 0 {
		after := mctsNimApply(heaps, bestAct)
		afterXOR := 0
		for _, h := range after {
			afterXOR ^= h
		}
		sgOK = afterXOR == 0
	}

	return MCTSUCTNimReport{
		Heaps:                      heaps,
		NimSumXOR:                  nimXOR,
		Iterations:                 iterations,
		BestAction:                 bestAct,
		RootWinValueEstimate:       root.valSum / float64(root.visits),
		VisitConservationVerified:  root.visits == iterations && childSum == iterations,
		SpragueGrundyMatchVerified: sgOK,
	}, nil
}
