package vass

import (
	"errors"
)

// Omega represents an unbounded token count (infinity) in a Karp-Miller coverability marking.
const Omega = -1

// VASSNet defines a Vector Addition System / Place-Transition Net.
type VASSNet struct {
	Places      []string `json:"places"`
	Transitions []string `json:"transitions"`
	Pre         [][]int  `json:"pre"`     // Pre[t][p]
	Post        [][]int  `json:"post"`    // Post[t][p]
	Initial     []int    `json:"initial"` // Initial[p]
}

// KarpMillerReport summarizes Karp-Miller omega-coverability analysis and Farkas place invariants.
type KarpMillerReport struct {
	TreeNodes        int     `json:"tree_nodes"`
	Bounded          bool    `json:"bounded"`
	PlaceBounds      []int   `json:"place_bounds"`
	DeadlockFree     bool    `json:"deadlock_free"`
	DeadlockMarkings [][]int `json:"deadlock_markings"`
	PlaceInvariants  [][]int `json:"place_invariants"`
}

func markingEqual(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// lessOrEqualOmega returns true if a[p] <= b[p] in (N U {omega})^m, and strict=true if at least one coordinate is strictly smaller.
func dominatesOmega(anc, cur []int) bool {
	strict := false
	for p := range anc {
		ap, cp := anc[p], cur[p]
		if ap == Omega {
			if cp != Omega {
				return false
			}
			continue
		}
		if cp == Omega {
			strict = true
			continue
		}
		if ap > cp {
			return false
		}
		if cp > ap {
			strict = true
		}
	}
	return strict
}

func isTransitionEnabled(net *VASSNet, m []int, t int) bool {
	for p := 0; p < len(net.Places); p++ {
		if m[p] != Omega && m[p] < net.Pre[t][p] {
			return false
		}
	}
	return true
}

func fireTransition(net *VASSNet, m []int, t int) []int {
	next := make([]int, len(m))
	for p := range m {
		if m[p] == Omega {
			next[p] = Omega
		} else {
			next[p] = m[p] - net.Pre[t][p] + net.Post[t][p]
		}
	}
	return next
}

// BuildKarpMillerTree constructs the Karp-Miller omega-coverability tree and computes Farkas place invariants.
func BuildKarpMillerTree(net *VASSNet, maxNodes int) (*KarpMillerReport, error) {
	if net == nil || len(net.Places) == 0 || len(net.Initial) != len(net.Places) {
		return nil, errors.New("vass: invalid VASSNet")
	}
	if len(net.Pre) != len(net.Transitions) || len(net.Post) != len(net.Transitions) {
		return nil, errors.New("vass: Pre/Post dimensions must match Transitions")
	}
	if maxNodes <= 0 {
		maxNodes = 2000
	}

	type kmNode struct {
		marking []int
		parent  int
	}
	nodes := []kmNode{{
		marking: append([]int(nil), net.Initial...),
		parent:  -1,
	}}
	queue := []int{0}

	placeBounds := append([]int(nil), net.Initial...)
	bounded := true
	var deadlocks [][]int

	hasAncestorEqual := func(idx int, m []int) bool {
		for cur := nodes[idx].parent; cur >= 0; cur = nodes[cur].parent {
			if markingEqual(nodes[cur].marking, m) {
				return true
			}
		}
		return false
	}

	for len(queue) > 0 && len(nodes) < maxNodes {
		u := queue[0]
		queue = queue[1:]
		m := nodes[u].marking

		for p, v := range m {
			if v == Omega {
				placeBounds[p] = Omega
				bounded = false
			} else if placeBounds[p] != Omega && v > placeBounds[p] {
				placeBounds[p] = v
			}
		}

		if hasAncestorEqual(u, m) {
			continue
		}

		enabledCount := 0
		for t := 0; t < len(net.Transitions); t++ {
			if !isTransitionEnabled(net, m, t) {
				continue
			}
			enabledCount++
			nextM := fireTransition(net, m, t)

			// Accelerate against all ancestors along path from root to u
			for anc := u; anc >= 0; anc = nodes[anc].parent {
				ancM := nodes[anc].marking
				if dominatesOmega(ancM, nextM) {
					for p := range nextM {
						if nextM[p] != Omega && (ancM[p] != Omega && nextM[p] > ancM[p]) {
							nextM[p] = Omega
						}
					}
				}
			}

			childIdx := len(nodes)
			nodes = append(nodes, kmNode{
				marking: nextM,
				parent:  u,
			})
			queue = append(queue, childIdx)
			if len(nodes) >= maxNodes {
				break
			}
		}

		if enabledCount == 0 {
			alreadyRecorded := false
			for _, dl := range deadlocks {
				if markingEqual(dl, m) {
					alreadyRecorded = true
					break
				}
			}
			if !alreadyRecorded {
				deadlocks = append(deadlocks, append([]int(nil), m...))
			}
		}
	}

	for _, n := range nodes {
		for p, v := range n.marking {
			if v == Omega {
				placeBounds[p] = Omega
				bounded = false
			} else if placeBounds[p] != Omega && v > placeBounds[p] {
				placeBounds[p] = v
			}
		}
	}

	invs := ComputePlaceInvariants(net)
	return &KarpMillerReport{
		TreeNodes:        len(nodes),
		Bounded:          bounded,
		PlaceBounds:      placeBounds,
		DeadlockFree:     len(deadlocks) == 0,
		DeadlockMarkings: deadlocks,
		PlaceInvariants:  invs,
	}, nil
}

func gcd(a, b int) int {
	if a < 0 {
		a = -a
	}
	if b < 0 {
		b = -b
	}
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

func normalizeRow(y []int) []int {
	g := 0
	for _, v := range y {
		if v != 0 {
			g = gcd(g, v)
		}
	}
	out := make([]int, len(y))
	if g <= 1 {
		copy(out, y)
		return out
	}
	for i, v := range y {
		out[i] = v / g
	}
	return out
}

func supportSubset(a, b []int) bool {
	for i := range a {
		if a[i] > 0 && b[i] == 0 {
			return false
		}
	}
	return true
}

// ComputePlaceInvariants computes minimal semipositive place invariants (P-semiflows y >= 0, y^T C = 0)
// using Farkas' Fourier-Motzkin elimination over the incidence matrix C[p][t] = Post[t][p] - Pre[t][p].
func ComputePlaceInvariants(net *VASSNet) [][]int {
	numP := len(net.Places)
	numT := len(net.Transitions)
	if numP == 0 {
		return nil
	}

	type row struct {
		c []int // length numT
		y []int // length numP (initially identity)
	}
	rows := make([]row, numP)
	for p := 0; p < numP; p++ {
		cVec := make([]int, numT)
		for t := 0; t < numT; t++ {
			cVec[t] = net.Post[t][p] - net.Pre[t][p]
		}
		yVec := make([]int, numP)
		yVec[p] = 1
		rows[p] = row{c: cVec, y: yVec}
	}

	for t := 0; t < numT; t++ {
		var zeroRows, posRows, negRows []row
		for _, r := range rows {
			switch {
			case r.c[t] == 0:
				zeroRows = append(zeroRows, r)
			case r.c[t] > 0:
				posRows = append(posRows, r)
			default:
				negRows = append(negRows, r)
			}
		}
		nextRows := append([]row(nil), zeroRows...)
		for _, rp := range posRows {
			for _, rn := range negRows {
				a := -rn.c[t]
				b := rp.c[t]
				g := gcd(a, b)
				a /= g
				b /= g
				newC := make([]int, numT)
				for k := 0; k < numT; k++ {
					newC[k] = a*rp.c[k] + b*rn.c[k]
				}
				newY := make([]int, numP)
				for p := 0; p < numP; p++ {
					newY[p] = a*rp.y[p] + b*rn.y[p]
				}
				newY = normalizeRow(newY)
				nextRows = append(nextRows, row{c: newC, y: newY})
			}
		}

		// Prune non-minimal support rows to prevent combinatorial explosion
		var minimal []row
		for i, cand := range nextRows {
			redundant := false
			for j, other := range nextRows {
				if i == j {
					continue
				}
				if supportSubset(other.y, cand.y) {
					if supportSubset(cand.y, other.y) && j > i {
						continue
					}
					redundant = true
					break
				}
			}
			if !redundant {
				minimal = append(minimal, cand)
			}
		}
		rows = minimal
	}

	out := make([][]int, 0, len(rows))
	for _, r := range rows {
		allZeroC := true
		for _, v := range r.c {
			if v != 0 {
				allZeroC = false
				break
			}
		}
		if allZeroC {
			out = append(out, r.y)
		}
	}
	return out
}
