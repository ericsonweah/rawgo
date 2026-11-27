// Package graph includes self-contained Chu-Liu / Jack Edmonds Minimum-Weight Rooted Directed
// Spanning Arborescence and Fulkerson dual cut-packing verification incorporated from
// github.com/ericsonweah/rawgo/primitives/chuliu per RawGo's zero-dependency policy.
package graph

import (
	"errors"
	"math"
)

// DirectedArborescenceArc represents a weighted directed arc (From -> To) for Chu-Liu / Edmonds.
type DirectedArborescenceArc struct {
	From   int     `json:"from"`
	To     int     `json:"to"`
	Weight float64 `json:"weight"`
}

// ChuLiuArborescenceReport summarizes Chu-Liu / Edmonds directed minimum spanning arborescence
// synthesis and Fulkerson strong duality inside primitives/graph.
type ChuLiuArborescenceReport struct {
	NumVertices                    int                       `json:"num_vertices"`
	Root                           int                       `json:"root"`
	SelectedArcs                   []DirectedArborescenceArc `json:"selected_arcs"`
	TotalWeight                    float64                   `json:"total_weight"`
	FulkersonDualObjective         float64                   `json:"fulkerson_dual_objective"`
	CyclesContracted               int                       `json:"cycles_contracted"`
	SpanningArborescenceVerified   bool                      `json:"spanning_arborescence_verified"`
	FulkersonStrongDualityVerified bool                      `json:"fulkerson_strong_duality_verified"`
}

type clWorkArc struct {
	origIdx int
	u, v    int
	rc      float64
}

type clDualCut struct {
	mask  []bool
	dualY float64
}

func clSolveRec(n, root int, wArcs []clWorkArc, members [][]int, origN int, cuts *[]clDualCut, cycCnt *int) []int {
	best := make([]clWorkArc, n)
	has := make([]bool, n)
	for _, e := range wArcs {
		if e.u == e.v || e.v == root {
			continue
		}
		if !has[e.v] || e.rc < best[e.v].rc || (e.rc == best[e.v].rc && e.origIdx < best[e.v].origIdx) {
			best[e.v] = e
			has[e.v] = true
		}
	}
	minC := make([]float64, n)
	for v := 0; v < n; v++ {
		if v == root {
			continue
		}
		y := best[v].rc
		minC[v] = y
		if math.Abs(y) > 1e-15 {
			m := make([]bool, origN)
			for _, ov := range members[v] {
				m[ov] = true
			}
			*cuts = append(*cuts, clDualCut{mask: m, dualY: y})
		}
	}
	vis := make([]int, n)
	comp := make([]int, n)
	for i := range comp {
		comp[i] = -1
	}
	numCyc, tag := 0, 0
	for s := 0; s < n; s++ {
		if s == root || vis[s] != 0 {
			continue
		}
		tag++
		cur := s
		for cur != root && vis[cur] == 0 {
			vis[cur] = tag
			cur = best[cur].u
		}
		if cur != root && vis[cur] == tag {
			cid := numCyc
			numCyc++
			x := cur
			for {
				comp[x] = cid
				x = best[x].u
				if x == cur {
					break
				}
			}
		}
	}
	if numCyc == 0 {
		out := make([]int, 0, n-1)
		for v := 0; v < n; v++ {
			if v != root {
				out = append(out, best[v].origIdx)
			}
		}
		return out
	}
	*cycCnt += numCyc
	newN := numCyc
	for v := 0; v < n; v++ {
		if comp[v] == -1 {
			comp[v] = newN
			newN++
		}
	}
	newMem := make([][]int, newN)
	for v := 0; v < n; v++ {
		newMem[comp[v]] = append(newMem[comp[v]], members[v]...)
	}
	var next []clWorkArc
	subTarget := make(map[int]int, len(wArcs))
	for _, e := range wArcs {
		if e.u == e.v || e.v == root {
			continue
		}
		cu, cv := comp[e.u], comp[e.v]
		if cu == cv {
			continue
		}
		next = append(next, clWorkArc{origIdx: e.origIdx, u: cu, v: cv, rc: e.rc - minC[e.v]})
		subTarget[e.origIdx] = e.v
	}
	sub := clSolveRec(newN, comp[root], next, newMem, origN, cuts, cycCnt)
	entry := make([]int, numCyc)
	for i := range entry {
		entry[i] = -1
	}
	exp := make([]int, 0, n-1)
	for _, idx := range sub {
		exp = append(exp, idx)
		sv := subTarget[idx]
		if cid := comp[sv]; cid < numCyc {
			entry[cid] = sv
		}
	}
	for v := 0; v < n; v++ {
		if cid := comp[v]; cid < numCyc && v != entry[cid] {
			exp = append(exp, best[v].origIdx)
		}
	}
	return exp
}

// ComputeChuLiuEdmondsArborescence computes the minimum-weight rooted directed spanning arborescence
// inside primitives/graph (zero sibling imports).
func ComputeChuLiuEdmondsArborescence(numVertices, root int, arcs []DirectedArborescenceArc) (ChuLiuArborescenceReport, error) {
	if numVertices < 2 || root < 0 || root >= numVertices || len(arcs) == 0 {
		return ChuLiuArborescenceReport{}, errors.New("graph: invalid Chu-Liu arborescence input")
	}
	adj := make([][]int, numVertices)
	for _, a := range arcs {
		if a.From < 0 || a.From >= numVertices || a.To < 0 || a.To >= numVertices {
			return ChuLiuArborescenceReport{}, errors.New("graph: arc endpoint out of range")
		}
		if a.From != a.To {
			adj[a.From] = append(adj[a.From], a.To)
		}
	}
	seen := make([]bool, numVertices)
	seen[root] = true
	q := []int{root}
	cnt := 1
	for len(q) > 0 {
		u := q[0]
		q = q[1:]
		for _, v := range adj[u] {
			if !seen[v] {
				seen[v] = true
				cnt++
				q = append(q, v)
			}
		}
	}
	if cnt != numVertices {
		return ChuLiuArborescenceReport{}, errors.New("graph: unreachable vertex from root")
	}
	var wArcs []clWorkArc
	for i, a := range arcs {
		if a.From != a.To && a.To != root {
			wArcs = append(wArcs, clWorkArc{origIdx: i, u: a.From, v: a.To, rc: a.Weight})
		}
	}
	members := make([][]int, numVertices)
	for v := 0; v < numVertices; v++ {
		members[v] = []int{v}
	}
	var cuts []clDualCut
	cycCnt := 0
	chosen := clSolveRec(numVertices, root, wArcs, members, numVertices, &cuts, &cycCnt)

	sel := make([]DirectedArborescenceArc, len(chosen))
	var totalW float64
	inDeg := make([]int, numVertices)
	treeAdj := make([][]int, numVertices)
	for i, idx := range chosen {
		sel[i] = arcs[idx]
		totalW += arcs[idx].Weight
		inDeg[sel[i].To]++
		treeAdj[sel[i].From] = append(treeAdj[sel[i].From], sel[i].To)
	}
	arbOK := len(sel) == numVertices-1 && inDeg[root] == 0
	for v := 0; v < numVertices && arbOK; v++ {
		if v != root && inDeg[v] != 1 {
			arbOK = false
		}
	}
	tSeen := make([]bool, numVertices)
	tSeen[root] = true
	tq := []int{root}
	tCnt := 1
	for len(tq) > 0 {
		u := tq[0]
		tq = tq[1:]
		for _, v := range treeAdj[u] {
			if !tSeen[v] {
				tSeen[v] = true
				tCnt++
				tq = append(tq, v)
			}
		}
	}
	arbOK = arbOK && tCnt == numVertices

	var dualObj float64
	for _, c := range cuts {
		dualObj += c.dualY
	}
	dualFeas := true
	for _, a := range arcs {
		if a.From == a.To || a.To == root {
			continue
		}
		var lhs float64
		for _, c := range cuts {
			if !c.mask[a.From] && c.mask[a.To] {
				lhs += c.dualY
			}
		}
		if lhs-a.Weight > 1e-10 {
			dualFeas = false
			break
		}
	}
	return ChuLiuArborescenceReport{
		NumVertices:                    numVertices,
		Root:                           root,
		SelectedArcs:                   sel,
		TotalWeight:                    totalW,
		FulkersonDualObjective:         dualObj,
		CyclesContracted:               cycCnt,
		SpanningArborescenceVerified:   arbOK,
		FulkersonStrongDualityVerified: dualFeas && math.Abs(totalW-dualObj) <= 1e-10,
	}, nil
}
