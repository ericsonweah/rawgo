package belief

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// FocalSet represents a subset A of the Frame of Discernment Omega alongside its BPA mass m(A).
type FocalSet struct {
	Elements []string `json:"elements"`
	Mass     float64  `json:"mass"`
}

// HypothesisInterval reports the Belief, Plausibility, Doubt, and Ignorance width for a subset A.
type HypothesisInterval struct {
	Elements     []string `json:"elements"`
	Key          string   `json:"key"`
	Mass         float64  `json:"mass"`
	Belief       float64  `json:"belief"`
	Plausibility float64  `json:"plausibility"`
	Doubt        float64  `json:"doubt"`
	Uncertainty  float64  `json:"uncertainty"`
}

// FusionRequest specifies the Frame of Discernment Omega, multiple BPA sources, and query subsets.
type FusionRequest struct {
	Frame   []string     `json:"frame"`
	Rule    string       `json:"rule"` // "dempster" (default) or "yager"
	Sources [][]FocalSet `json:"sources"`
	Queries [][]string   `json:"queries"`
}

// FusionResult reports the combined BPA, pairwise conflicts, query intervals, and Smets pignistic probabilities.
type FusionResult struct {
	Frame                  []string             `json:"frame"`
	Rule                   string               `json:"rule"`
	CombinedBPA            []FocalSet           `json:"combined_bpa"`
	PairwiseConflicts      []float64            `json:"pairwise_conflicts"`
	TotalConflictMass      float64              `json:"total_conflict_mass"`
	QueryIntervals         []HypothesisInterval `json:"query_intervals"`
	PignisticProbabilities map[string]float64   `json:"pignistic_probabilities"`
	MostBetPHypothesis     string               `json:"most_betp_hypothesis"`
	MaxBetP                float64              `json:"max_betp"`
	ValidMassSum           bool                 `json:"valid_mass_sum"`
	SubadditiveVerified    bool                 `json:"subadditive_verified"`
}

func normalizeSubset(elements []string, frameSet map[string]int) (uint64, []string, error) {
	var mask uint64
	seen := make(map[string]bool, len(elements))
	clean := make([]string, 0, len(elements))
	for _, el := range elements {
		el = strings.TrimSpace(el)
		if el == "" || seen[el] {
			continue
		}
		idx, ok := frameSet[el]
		if !ok {
			return 0, nil, fmt.Errorf("belief: element %q not in frame of discernment", el)
		}
		seen[el] = true
		mask |= (1 << uint(idx))
		clean = append(clean, el)
	}
	sort.Slice(clean, func(i, j int) bool {
		return frameSet[clean[i]] < frameSet[clean[j]]
	})
	return mask, clean, nil
}

func maskToElements(mask uint64, frame []string) []string {
	out := make([]string, 0)
	for i, el := range frame {
		if (mask & (1 << uint(i))) != 0 {
			out = append(out, el)
		}
	}
	return out
}

func subsetKey(elements []string) string {
	if len(elements) == 0 {
		return "∅"
	}
	return "{" + strings.Join(elements, ",") + "}"
}

// FuseEvidence combines two or more Basic Probability Assignments (BPAs) over Omega
// using Dempster's Rule of Combination (or Yager's rule) and computes [Bel(A), Pl(A)] and BetP.
func FuseEvidence(req FusionRequest) (FusionResult, error) {
	if len(req.Frame) == 0 || len(req.Frame) > 60 {
		return FusionResult{}, fmt.Errorf("belief: frame size must be in [1, 60]")
	}
	if len(req.Sources) == 0 {
		return FusionResult{}, fmt.Errorf("belief: at least one BPA source is required")
	}

	frame := make([]string, 0, len(req.Frame))
	frameSet := make(map[string]int, len(req.Frame))
	for _, el := range req.Frame {
		el = strings.TrimSpace(el)
		if el == "" {
			continue
		}
		if _, exists := frameSet[el]; !exists {
			frameSet[el] = len(frame)
			frame = append(frame, el)
		}
	}
	if len(frame) == 0 {
		return FusionResult{}, fmt.Errorf("belief: frame has no non-empty elements")
	}
	fullMask := (uint64(1) << uint(len(frame))) - 1

	rule := strings.ToLower(strings.TrimSpace(req.Rule))
	if rule == "" {
		rule = "dempster"
	}
	if rule != "dempster" && rule != "yager" {
		return FusionResult{}, fmt.Errorf("belief: unsupported combination rule %q", req.Rule)
	}

	parseSource := func(src []FocalSet) (map[uint64]float64, error) {
		bpa := make(map[uint64]float64)
		sum := 0.0
		for _, fs := range src {
			if fs.Mass < -1e-12 || math.IsNaN(fs.Mass) || math.IsInf(fs.Mass, 0) {
				return nil, fmt.Errorf("belief: invalid negative or non-finite mass %v", fs.Mass)
			}
			if fs.Mass <= 1e-14 {
				continue
			}
			mask, _, err := normalizeSubset(fs.Elements, frameSet)
			if err != nil {
				return nil, err
			}
			if mask == 0 {
				return nil, fmt.Errorf("belief: focal set cannot be empty under closed-world assumption")
			}
			bpa[mask] += fs.Mass
			sum += fs.Mass
		}
		if sum <= 1e-12 {
			return nil, fmt.Errorf("belief: BPA total mass must be positive")
		}
		// Normalize if slightly off 1.0
		for k, v := range bpa {
			bpa[k] = v / sum
		}
		return bpa, nil
	}

	current, err := parseSource(req.Sources[0])
	if err != nil {
		return FusionResult{}, err
	}

	pairwiseConflicts := make([]float64, 0, len(req.Sources)-1)
	totalConflict := 0.0

	for sIdx := 1; sIdx < len(req.Sources); sIdx++ {
		nextBPA, err := parseSource(req.Sources[sIdx])
		if err != nil {
			return FusionResult{}, err
		}
		combined := make(map[uint64]float64)
		conflict := 0.0
		for mA, vA := range current {
			for mB, vB := range nextBPA {
				inter := mA & mB
				prod := vA * vB
				if inter == 0 {
					conflict += prod
				} else {
					combined[inter] += prod
				}
			}
		}
		pairwiseConflicts = append(pairwiseConflicts, conflict)
		totalConflict = 1.0 - (1.0-totalConflict)*(1.0-conflict)

		if rule == "dempster" {
			if conflict >= 1.0-1e-12 {
				return FusionResult{}, fmt.Errorf("belief: total conflict K=1 between evidence sources at step %d", sIdx)
			}
			norm := 1.0 / (1.0 - conflict)
			for k, v := range combined {
				combined[k] = v * norm
			}
		} else {
			// Yager's rule assigns conflict mass to universal ignorance Omega
			if conflict > 0 {
				combined[fullMask] += conflict
			}
		}
		current = combined
	}

	// Build sorted CombinedBPA slice
	type maskEntry struct {
		mask uint64
		elems []string
		mass float64
	}
	entries := make([]maskEntry, 0, len(current))
	massSum := 0.0
	for m, v := range current {
		if v <= 1e-14 {
			continue
		}
		elems := maskToElements(m, frame)
		entries = append(entries, maskEntry{mask: m, elems: elems, mass: v})
		massSum += v
	}
	sort.Slice(entries, func(i, j int) bool {
		if math.Abs(entries[i].mass-entries[j].mass) > 1e-12 {
			return entries[i].mass > entries[j].mass
		}
		return entries[i].mask < entries[j].mask
	})

	combinedFocal := make([]FocalSet, len(entries))
	for i, e := range entries {
		combinedFocal[i] = FocalSet{Elements: e.elems, Mass: e.mass}
	}

	// Helper to compute [Bel(A), Pl(A)] for any subset mask A
	evalInterval := func(qMask uint64, qElems []string) HypothesisInterval {
		bel := 0.0
		pl := 0.0
		exactMass := current[qMask]
		for mB, vB := range current {
			// B subset of A: (mB & qMask) == mB
			if mB != 0 && (mB&qMask) == mB {
				bel += vB
			}
			// B intersects A: (mB & qMask) != 0
			if (mB & qMask) != 0 {
				pl += vB
			}
		}
		if bel > 1.0 {
			bel = 1.0
		}
		if pl > 1.0 {
			pl = 1.0
		}
		return HypothesisInterval{
			Elements:     qElems,
			Key:          subsetKey(qElems),
			Mass:         exactMass,
			Belief:       bel,
			Plausibility: pl,
			Doubt:        1.0 - pl,
			Uncertainty:  pl - bel,
		}
	}

	queries := req.Queries
	if len(queries) == 0 {
		// Default queries: singletons + focal sets
		for _, el := range frame {
			queries = append(queries, []string{el})
		}
		for _, e := range entries {
			if len(e.elems) > 1 {
				queries = append(queries, e.elems)
			}
		}
	}

	intervals := make([]HypothesisInterval, 0, len(queries))
	subadditiveOK := true
	for _, q := range queries {
		qMask, qElems, err := normalizeSubset(q, frameSet)
		if err != nil {
			return FusionResult{}, err
		}
		iv := evalInterval(qMask, qElems)
		// Verify Bel(A) <= Pl(A) and Bel(A) + Bel(not A) <= 1
		compMask := fullMask ^ qMask
		compIv := evalInterval(compMask, maskToElements(compMask, frame))
		if iv.Belief > iv.Plausibility+1e-9 || iv.Belief+compIv.Belief > 1.0+1e-9 {
			subadditiveOK = false
		}
		intervals = append(intervals, iv)
	}

	// Compute Smets Pignistic Probability Transform BetP(omega) = sum_{A ni omega} m(A) / |A|
	betP := make(map[string]float64, len(frame))
	for _, el := range frame {
		betP[el] = 0.0
	}
	for _, e := range entries {
		card := float64(len(e.elems))
		if card > 0 {
			share := e.mass / card
			for _, el := range e.elems {
				betP[el] += share
			}
		}
	}

	bestHyp := ""
	maxBetP := -1.0
	for _, el := range frame {
		p := betP[el]
		if p > maxBetP {
			maxBetP = p
			bestHyp = el
		}
	}

	return FusionResult{
		Frame:                  frame,
		Rule:                   rule,
		CombinedBPA:            combinedFocal,
		PairwiseConflicts:      pairwiseConflicts,
		TotalConflictMass:      totalConflict,
		QueryIntervals:         intervals,
		PignisticProbabilities: betP,
		MostBetPHypothesis:     bestHyp,
		MaxBetP:                maxBetP,
		ValidMassSum:           math.Abs(massSum-1.0) <= 1e-9,
		SubadditiveVerified:    subadditiveOK,
	}, nil
}
