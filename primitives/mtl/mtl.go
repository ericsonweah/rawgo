package mtl

import (
	"math"
	"strings"
)

// AllenRelation is a 13-bit mask representing a subset of Allen's 13 basic interval relations.
type AllenRelation uint16

const (
	AllenBefore       AllenRelation = 1 << 0  // A < B: a+ < b-
	AllenAfter        AllenRelation = 1 << 1  // A > B: a- > b+
	AllenMeets        AllenRelation = 1 << 2  // A m B: a+ == b-
	AllenMetBy        AllenRelation = 1 << 3  // A mi B: a- == b+
	AllenOverlaps     AllenRelation = 1 << 4  // A o B: a- < b- < a+ < b+
	AllenOverlappedBy AllenRelation = 1 << 5  // A oi B: b- < a- < b+ < a+
	AllenStarts       AllenRelation = 1 << 6  // A s B: a- == b- && a+ < b+
	AllenStartedBy    AllenRelation = 1 << 7  // A si B: a- == b- && a+ > b+
	AllenDuring       AllenRelation = 1 << 8  // A d B: a- > b- && a+ < b+
	AllenContains     AllenRelation = 1 << 9  // A di B: a- < b- && a+ > b+
	AllenFinishes     AllenRelation = 1 << 10 // A f B: a- > b- && a+ == b+
	AllenFinishedBy   AllenRelation = 1 << 11 // A fi B: a- < b- && a+ == b+
	AllenEquals       AllenRelation = 1 << 12 // A = B: a- == b- && a+ == b+

	AllenAll AllenRelation = (1 << 13) - 1
)

var basicRelationNames = map[AllenRelation]string{
	AllenBefore:       "Before",
	AllenAfter:        "After",
	AllenMeets:        "Meets",
	AllenMetBy:        "MetBy",
	AllenOverlaps:     "Overlaps",
	AllenOverlappedBy: "OverlappedBy",
	AllenStarts:       "Starts",
	AllenStartedBy:    "StartedBy",
	AllenDuring:       "During",
	AllenContains:     "Contains",
	AllenFinishes:     "Finishes",
	AllenFinishedBy:   "FinishedBy",
	AllenEquals:       "Equals",
}

// String formats an AllenRelation bitmask as a pipe-separated list of basic relations.
func (r AllenRelation) String() string {
	if r == 0 {
		return "Empty"
	}
	var parts []string
	for bit := uint(0); bit < 13; bit++ {
		b := AllenRelation(1 << bit)
		if r&b != 0 {
			parts = append(parts, basicRelationNames[b])
		}
	}
	return strings.Join(parts, "|")
}

// InferAllenRelation classifies the exact Allen basic relation between intervals [startA, endA] and [startB, endB].
func InferAllenRelation(startA, endA, startB, endB float64) AllenRelation {
	const eps = 1e-9
	eq := func(x, y float64) bool { return math.Abs(x-y) <= eps }
	lt := func(x, y float64) bool { return x < y-eps }
	gt := func(x, y float64) bool { return x > y+eps }

	switch {
	case lt(endA, startB):
		return AllenBefore
	case gt(startA, endB):
		return AllenAfter
	case eq(endA, startB):
		return AllenMeets
	case eq(startA, endB):
		return AllenMetBy
	case lt(startA, startB) && lt(startB, endA) && lt(endA, endB):
		return AllenOverlaps
	case lt(startB, startA) && lt(startA, endB) && lt(endB, endA):
		return AllenOverlappedBy
	case eq(startA, startB) && lt(endA, endB):
		return AllenStarts
	case eq(startA, startB) && gt(endA, endB):
		return AllenStartedBy
	case gt(startA, startB) && lt(endA, endB):
		return AllenDuring
	case lt(startA, startB) && gt(endA, endB):
		return AllenContains
	case gt(startA, startB) && eq(endA, endB):
		return AllenFinishes
	case lt(startA, startB) && eq(endA, endB):
		return AllenFinishedBy
	default:
		return AllenEquals
	}
}

// AllenConverse returns the converse relation R~ such that (A R B) <=> (B R~ A).
func AllenConverse(r AllenRelation) AllenRelation {
	var out AllenRelation
	pairs := [][2]AllenRelation{
		{AllenBefore, AllenAfter},
		{AllenAfter, AllenBefore},
		{AllenMeets, AllenMetBy},
		{AllenMetBy, AllenMeets},
		{AllenOverlaps, AllenOverlappedBy},
		{AllenOverlappedBy, AllenOverlaps},
		{AllenStarts, AllenStartedBy},
		{AllenStartedBy, AllenStarts},
		{AllenDuring, AllenContains},
		{AllenContains, AllenDuring},
		{AllenFinishes, AllenFinishedBy},
		{AllenFinishedBy, AllenFinishes},
		{AllenEquals, AllenEquals},
	}
	for _, p := range pairs {
		if r&p[0] != 0 {
			out |= p[1]
		}
	}
	return out
}

var compositionTable [13][13]AllenRelation

func init() {
	// Precompute the exact 13x13 Allen composition table over canonical integer intervals [s, e] with 0 <= s < e <= 6.
	type iv struct{ s, e int }
	var intervals []iv
	for s := 0; s <= 5; s++ {
		for e := s + 1; e <= 6; e++ {
			intervals = append(intervals, iv{s, e})
		}
	}
	bitIndex := func(r AllenRelation) int {
		for i := 0; i < 13; i++ {
			if r == (1 << i) {
				return i
			}
		}
		return 0
	}
	for _, A := range intervals {
		for _, B := range intervals {
			rAB := InferAllenRelation(float64(A.s), float64(A.e), float64(B.s), float64(B.e))
			iAB := bitIndex(rAB)
			for _, C := range intervals {
				rBC := InferAllenRelation(float64(B.s), float64(B.e), float64(C.s), float64(C.e))
				rAC := InferAllenRelation(float64(A.s), float64(A.e), float64(C.s), float64(C.e))
				iBC := bitIndex(rBC)
				compositionTable[iAB][iBC] |= rAC
			}
		}
	}
}

// AllenCompose computes the relational composition r1 o r2.
func AllenCompose(r1, r2 AllenRelation) AllenRelation {
	var res AllenRelation
	for i := 0; i < 13; i++ {
		if r1&(1<<i) == 0 {
			continue
		}
		for j := 0; j < 13; j++ {
			if r2&(1<<j) == 0 {
				continue
			}
			res |= compositionTable[i][j]
		}
	}
	return res
}

// AllenNetwork represents an N-variable temporal interval constraint network.
type AllenNetwork struct {
	NumIntervals int               `json:"num_intervals"`
	Matrix       [][]AllenRelation `json:"matrix"`
}

// NewAllenNetwork initializes an N-node Allen interval constraint network with universal constraints.
func NewAllenNetwork(n int) *AllenNetwork {
	mat := make([][]AllenRelation, n)
	for i := 0; i < n; i++ {
		mat[i] = make([]AllenRelation, n)
		for j := 0; j < n; j++ {
			if i == j {
				mat[i][j] = AllenEquals
			} else {
				mat[i][j] = AllenAll
			}
		}
	}
	return &AllenNetwork{
		NumIntervals: n,
		Matrix:       mat,
	}
}

// AddConstraint intersects R[i][j] with rel and R[j][i] with AllenConverse(rel).
func (net *AllenNetwork) AddConstraint(i, j int, rel AllenRelation) {
	if i < 0 || i >= net.NumIntervals || j < 0 || j >= net.NumIntervals {
		return
	}
	net.Matrix[i][j] &= rel
	net.Matrix[j][i] &= AllenConverse(rel)
}

// PropagatePathConsistency executes Allen's O(N^3) path-consistency closure R[i][j] = R[i][j] & (R[i][k] o R[k][j]).
func (net *AllenNetwork) PropagatePathConsistency() (bool, int) {
	n := net.NumIntervals
	iterations := 0
	for {
		changed := false
		iterations++
		for k := 0; k < n; k++ {
			for i := 0; i < n; i++ {
				for j := 0; j < n; j++ {
					composed := AllenCompose(net.Matrix[i][k], net.Matrix[k][j])
					refined := net.Matrix[i][j] & composed
					if refined == 0 {
						net.Matrix[i][j] = 0
						return false, iterations
					}
					if refined != net.Matrix[i][j] {
						net.Matrix[i][j] = refined
						net.Matrix[j][i] &= AllenConverse(refined)
						changed = true
					}
				}
			}
		}
		if !changed {
			break
		}
	}
	return true, iterations
}

// SignalSample represents a timestamped multi-channel real-valued signal observation.
type SignalSample struct {
	Time   float64            `json:"time"`
	Values map[string]float64 `json:"values"`
}

// MTLFormula defines a Metric Temporal Logic formula AST with quantitative robustness semantics.
type MTLFormula struct {
	Op        string      `json:"op"` // "geq", "leq", "not", "and", "or", "always", "eventually", "until"
	Signal    string      `json:"signal,omitempty"`
	Threshold float64     `json:"threshold,omitempty"`
	Start     float64     `json:"start,omitempty"`
	End       float64     `json:"end,omitempty"`
	Left      *MTLFormula `json:"left,omitempty"`
	Right     *MTLFormula `json:"right,omitempty"`
}

// EvaluateMTLRobustness computes the continuous quantitative robustness degree rho(formula, trace, atIndex).
// Positive robustness means the formula is satisfied with margin rho; negative means violated by |rho|.
func EvaluateMTLRobustness(trace []SignalSample, f *MTLFormula, atIndex int) float64 {
	if len(trace) == 0 || f == nil || atIndex < 0 || atIndex >= len(trace) {
		return math.Inf(-1)
	}
	t0 := trace[atIndex].Time

	switch f.Op {
	case "geq":
		return trace[atIndex].Values[f.Signal] - f.Threshold
	case "leq":
		return f.Threshold - trace[atIndex].Values[f.Signal]
	case "not":
		return -EvaluateMTLRobustness(trace, f.Left, atIndex)
	case "and":
		return math.Min(
			EvaluateMTLRobustness(trace, f.Left, atIndex),
			EvaluateMTLRobustness(trace, f.Right, atIndex),
		)
	case "or":
		return math.Max(
			EvaluateMTLRobustness(trace, f.Left, atIndex),
			EvaluateMTLRobustness(trace, f.Right, atIndex),
		)
	case "always":
		minRho := math.Inf(1)
		matched := false
		for j := atIndex; j < len(trace); j++ {
			dt := trace[j].Time - t0
			if dt+1e-9 >= f.Start && dt-1e-9 <= f.End {
				matched = true
				r := EvaluateMTLRobustness(trace, f.Left, j)
				if r < minRho {
					minRho = r
				}
			}
		}
		if !matched {
			return math.Inf(-1)
		}
		return minRho
	case "eventually":
		maxRho := math.Inf(-1)
		for j := atIndex; j < len(trace); j++ {
			dt := trace[j].Time - t0
			if dt+1e-9 >= f.Start && dt-1e-9 <= f.End {
				r := EvaluateMTLRobustness(trace, f.Left, j)
				if r > maxRho {
					maxRho = r
				}
			}
		}
		return maxRho
	case "until":
		best := math.Inf(-1)
		for j := atIndex; j < len(trace); j++ {
			dt := trace[j].Time - t0
			if dt+1e-9 >= f.Start && dt-1e-9 <= f.End {
				rRight := EvaluateMTLRobustness(trace, f.Right, j)
				minLeft := math.Inf(1)
				for k := atIndex; k <= j; k++ {
					rLeft := EvaluateMTLRobustness(trace, f.Left, k)
					if rLeft < minLeft {
						minLeft = rLeft
					}
				}
				cand := math.Min(rRight, minLeft)
				if cand > best {
					best = cand
				}
			}
		}
		return best
	default:
		return math.Inf(-1)
	}
}
