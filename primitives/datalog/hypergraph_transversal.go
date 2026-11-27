package datalog

import (
	"errors"
	"math/bits"
)

// MinimalDiagnosisTransversalReport summarizes Berge minimal hitting-set dualization
// over conflict sets (unsatisfiable Datalog derivation cores).
type MinimalDiagnosisTransversalReport struct {
	NumAtoms            int     `json:"numAtoms"`
	NumConflictCores    int     `json:"numConflictCores"`
	MinimalDiagnoses    [][]int `json:"minimalDiagnoses"`
	MinDiagnosisSize    int     `json:"minDiagnosisSize"`
	SmallestRepairAtoms []int   `json:"smallestRepairAtoms"`
}

// ComputeMinimalDiagnosisHittingSets applies Reiter's hitting-set tree / Berge hypergraph
// transversal dualization to find all minimal base-fact repairs that resolve every conflict core.
func ComputeMinimalDiagnosisHittingSets(numAtoms int, conflictCores [][]int) (MinimalDiagnosisTransversalReport, error) {
	if numAtoms <= 0 || numAtoms > 24 || len(conflictCores) == 0 {
		return MinimalDiagnosisTransversalReport{}, errors.New("datalog: invalid atoms or conflict cores")
	}
	edgeMasks := make([]uint64, len(conflictCores))
	for i, core := range conflictCores {
		if len(core) == 0 {
			return MinimalDiagnosisTransversalReport{}, errors.New("datalog: empty conflict core")
		}
		var m uint64
		for _, a := range core {
			if a < 0 || a >= numAtoms {
				return MinimalDiagnosisTransversalReport{}, errors.New("datalog: atom index out of bounds")
			}
			m |= 1 << uint(a)
		}
		edgeMasks[i] = m
	}

	trans := []uint64{0}
	for _, em := range edgeMasks {
		var next []uint64
		for _, tm := range trans {
			if (tm & em) != 0 {
				next = append(next, tm)
			} else {
				for v := 0; v < numAtoms; v++ {
					b := uint64(1) << uint(v)
					if (em & b) != 0 {
						next = append(next, tm|b)
					}
				}
			}
		}
		seen := make(map[uint64]bool, len(next))
		var uniq []uint64
		for _, m := range next {
			if !seen[m] {
				seen[m] = true
				uniq = append(uniq, m)
			}
		}
		var minOnly []uint64
		for i, a := range uniq {
			dom := false
			for j, b := range uniq {
				if i != j && (b&a) == b && b != a {
					dom = true
					break
				}
			}
			if !dom {
				minOnly = append(minOnly, a)
			}
		}
		trans = minOnly
	}

	minSz := numAtoms + 1
	var minMask uint64
	diags := make([][]int, len(trans))
	for i, tm := range trans {
		var s []int
		for v := 0; v < numAtoms; v++ {
			if (tm & (1 << uint(v))) != 0 {
				s = append(s, v)
			}
		}
		diags[i] = s
		if c := bits.OnesCount64(tm); c < minSz {
			minSz = c
			minMask = tm
		}
	}
	var best []int
	for v := 0; v < numAtoms; v++ {
		if (minMask & (1 << uint(v))) != 0 {
			best = append(best, v)
		}
	}
	return MinimalDiagnosisTransversalReport{
		NumAtoms:            numAtoms,
		NumConflictCores:    len(conflictCores),
		MinimalDiagnoses:    diags,
		MinDiagnosisSize:    minSz,
		SmallestRepairAtoms: best,
	}, nil
}
