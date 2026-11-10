// Package hypergraph implements a zero-dependency Berge hypergraph transversal
// (all minimal hitting sets) solver, minimum hitting set finder, Lovasz Property B
// 2-colorability solver, and pairwise Helly property verifier.
package hypergraph

import (
	"errors"
	"math/bits"
)

// Config parameterizes a hypergraph over vertices [0, NumVertices).
type Config struct {
	NumVertices int     `json:"numVertices"`
	Hyperedges  [][]int `json:"hyperedges"`
}

// Analysis summarizes all minimal transversals, minimum hitting set, 2-colorability, and Helly status.
type Analysis struct {
	NumVertices          int     `json:"numVertices"`
	NumHyperedges        int     `json:"numHyperedges"`
	MinimalTransversals  [][]int `json:"minimalTransversals"`
	MinHittingSetSize    int     `json:"minHittingSetSize"`
	MinHittingSet        []int   `json:"minHittingSet"`
	HasPropertyB2Color   bool    `json:"hasPropertyB2Color"`
	TwoColoringWitness   []int   `json:"twoColoringWitness,omitempty"` // 0 or 1 per vertex
	PairwiseIntersecting bool    `json:"pairwiseIntersecting"`
	HasCommonVertex      bool    `json:"hasCommonVertex"`
}

func maskToSlice(m uint64, n int) []int {
	var out []int
	for i := 0; i < n; i++ {
		if (m & (1 << uint(i))) != 0 {
			out = append(out, i)
		}
	}
	return out
}

// keepMinimal removes any bitmask in masks that is a proper superset of another bitmask in masks.
func keepMinimal(masks []uint64) []uint64 {
	var unique []uint64
	seen := make(map[uint64]bool, len(masks))
	for _, m := range masks {
		if !seen[m] {
			seen[m] = true
			unique = append(unique, m)
		}
	}
	var minimal []uint64
	for i, a := range unique {
		dominated := false
		for j, b := range unique {
			if i != j && (b&a) == b && b != a {
				dominated = true
				break
			}
		}
		if !dominated {
			minimal = append(minimal, a)
		}
	}
	return minimal
}

// AnalyzeHypergraph computes Berge's minimal transversals, minimum hitting set, Property B 2-coloring, and intersection properties.
func AnalyzeHypergraph(cfg Config) (Analysis, error) {
	n := cfg.NumVertices
	if n <= 0 || n > 24 {
		return Analysis{}, errors.New("hypergraph: numVertices must be in [1, 24]")
	}
	if len(cfg.Hyperedges) == 0 || len(cfg.Hyperedges) > 32 {
		return Analysis{}, errors.New("hypergraph: hyperedges count must be in [1, 32]")
	}

	edgeMasks := make([]uint64, len(cfg.Hyperedges))
	for idx, e := range cfg.Hyperedges {
		if len(e) == 0 {
			return Analysis{}, errors.New("hypergraph: empty hyperedge has no transversal")
		}
		var m uint64
		for _, v := range e {
			if v < 0 || v >= n {
				return Analysis{}, errors.New("hypergraph: vertex out of bounds")
			}
			m |= 1 << uint(v)
		}
		edgeMasks[idx] = m
	}

	// 1. Berge's incremental hypergraph transversal algorithm
	transversals := []uint64{0}
	for _, eMask := range edgeMasks {
		var next []uint64
		for _, tMask := range transversals {
			if (tMask & eMask) != 0 {
				next = append(next, tMask)
			} else {
				for v := 0; v < n; v++ {
					bit := uint64(1) << uint(v)
					if (eMask & bit) != 0 {
						next = append(next, tMask|bit)
					}
				}
			}
		}
		transversals = keepMinimal(next)
	}

	minSize := n + 1
	var minMask uint64
	transSlices := make([][]int, len(transversals))
	for i, tm := range transversals {
		transSlices[i] = maskToSlice(tm, n)
		sz := bits.OnesCount64(tm)
		if sz < minSize {
			minSize = sz
			minMask = tm
		}
	}

	// 2. Pairwise intersection & Helly common vertex check
	pairwise := true
	commonMask := (uint64(1) << uint(n)) - 1
	for i := 0; i < len(edgeMasks); i++ {
		commonMask &= edgeMasks[i]
		for j := i + 1; j < len(edgeMasks); j++ {
			if (edgeMasks[i] & edgeMasks[j]) == 0 {
				pairwise = false
			}
		}
	}

	// 3. Property B (2-colorability: every hyperedge with |e| >= 2 contains both color 0 and color 1)
	hasPropB := false
	var witness []int
	color := make([]int, n)
	for i := range color {
		color[i] = -1
	}

	var backtrackColor func(v int) bool
	backtrackColor = func(v int) bool {
		// Prune if any fully assigned hyperedge is monochromatic
		for _, em := range edgeMasks {
			if bits.OnesCount64(em) < 2 {
				return false // singleton hyperedge cannot be 2-colored properly
			}
			has0, has1, unassigned := false, false, false
			for u := 0; u < n; u++ {
				if (em & (1 << uint(u))) != 0 {
					if color[u] == -1 {
						unassigned = true
					} else if color[u] == 0 {
						has0 = true
					} else {
						has1 = true
					}
				}
			}
			if !unassigned && (!has0 || !has1) {
				return false
			}
		}
		if v == n {
			return true
		}
		for c := 0; c <= 1; c++ {
			color[v] = c
			if backtrackColor(v + 1) {
				return true
			}
		}
		color[v] = -1
		return false
	}

	if backtrackColor(0) {
		hasPropB = true
		witness = append([]int(nil), color...)
	}

	return Analysis{
		NumVertices:          n,
		NumHyperedges:        len(edgeMasks),
		MinimalTransversals:  transSlices,
		MinHittingSetSize:    minSize,
		MinHittingSet:        maskToSlice(minMask, n),
		HasPropertyB2Color:   hasPropB,
		TwoColoringWitness:   witness,
		PairwiseIntersecting: pairwise,
		HasCommonVertex:      commonMask != 0,
	}, nil
}
