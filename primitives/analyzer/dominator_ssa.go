package analyzer

import (
	"fmt"
	"sort"
)

// DominatorCFGEdge represents a directed Control-Flow Graph edge From -> To.
type DominatorCFGEdge struct {
	From int `json:"from"`
	To   int `json:"to"`
}

// AnalyzerDominatorSSAReport summarizes Lengauer-Tarjan Dominator Tree & SSA Iterated Dominance Frontier analysis.
type AnalyzerDominatorSSAReport struct {
	NumVertices                    int              `json:"num_vertices"`
	ReachableVertices              int              `json:"reachable_vertices"`
	EntryVertex                    int              `json:"entry_vertex"`
	ImmediateDominators            map[int]int      `json:"immediate_dominators"`
	Semidominators                 map[int]int      `json:"semidominators"`
	DominanceFrontiers             map[int][]int    `json:"dominance_frontiers"`
	SSAPhiNodes                    map[string][]int `json:"ssa_phi_nodes"`
	DominatorTreeCrossVerified     bool             `json:"dominator_tree_cross_verified"`
	StrictDominancePathVerified    bool             `json:"strict_dominance_path_verified"`
	SSAPhiPlacementMinimalVerified bool             `json:"ssa_phi_placement_minimal_verified"`
}

// ComputeCFGDominatorTreeAndSSA computes Lengauer-Tarjan immediate dominators, dominance frontiers,
// and SSA phi-node placement inside primitives/analyzer.
func ComputeCFGDominatorTreeAndSSA(numVertices, entryVertex int, edges []DominatorCFGEdge, varDefs map[string][]int) (AnalyzerDominatorSSAReport, error) {
	if numVertices <= 0 || entryVertex < 0 || entryVertex >= numVertices {
		return AnalyzerDominatorSSAReport{}, fmt.Errorf("analyzer: invalid CFG vertex parameters")
	}

	succ := make([][]int, numVertices)
	pred := make([][]int, numVertices)
	seen := make(map[[2]int]bool)
	for _, e := range edges {
		if e.From < 0 || e.From >= numVertices || e.To < 0 || e.To >= numVertices {
			return AnalyzerDominatorSSAReport{}, fmt.Errorf("analyzer: edge %+v out of bounds", e)
		}
		k := [2]int{e.From, e.To}
		if !seen[k] {
			seen[k] = true
			succ[e.From] = append(succ[e.From], e.To)
			pred[e.To] = append(pred[e.To], e.From)
		}
	}
	for v := 0; v < numVertices; v++ {
		sort.Ints(succ[v])
		sort.Ints(pred[v])
	}

	dfnum := make([]int, numVertices)
	vertex := make([]int, 1, numVertices+1)
	parent := make([]int, numVertices)
	for i := range parent {
		parent[i] = -1
	}

	clock := 0
	var dfs func(u int)
	dfs = func(u int) {
		clock++
		dfnum[u] = clock
		vertex = append(vertex, u)
		for _, w := range succ[u] {
			if dfnum[w] == 0 {
				parent[w] = u
				dfs(w)
			}
		}
	}
	dfs(entryVertex)
	rCount := clock

	semi := make([]int, numVertices)
	idom := make([]int, numVertices)
	ancestor := make([]int, numVertices)
	label := make([]int, numVertices)
	bucket := make([][]int, numVertices)
	for v := 0; v < numVertices; v++ {
		semi[v] = dfnum[v]
		label[v] = v
		ancestor[v] = -1
		idom[v] = -1
	}

	var compress func(v int)
	compress = func(v int) {
		a := ancestor[v]
		if ancestor[a] != -1 {
			compress(a)
			if semi[label[a]] < semi[label[v]] {
				label[v] = label[a]
			}
			ancestor[v] = ancestor[a]
		}
	}
	eval := func(v int) int {
		if ancestor[v] == -1 {
			return v
		}
		compress(v)
		return label[v]
	}
	link := func(v, w int) {
		ancestor[w] = v
	}

	for i := rCount; i >= 2; i-- {
		w := vertex[i]
		for _, v := range pred[w] {
			if dfnum[v] == 0 {
				continue
			}
			u := eval(v)
			if semi[u] < semi[w] {
				semi[w] = semi[u]
			}
		}
		sdomV := vertex[semi[w]]
		bucket[sdomV] = append(bucket[sdomV], w)
		p := parent[w]
		link(p, w)
		for _, v := range bucket[p] {
			u := eval(v)
			if semi[u] < semi[v] {
				idom[v] = u
			} else {
				idom[v] = p
			}
		}
		bucket[p] = nil
	}

	idom[entryVertex] = entryVertex
	for i := 2; i <= rCount; i++ {
		w := vertex[i]
		if idom[w] != vertex[semi[w]] {
			idom[w] = idom[idom[w]]
		}
	}

	idomMap := make(map[int]int, rCount)
	sdomMap := make(map[int]int, rCount)
	for i := 1; i <= rCount; i++ {
		v := vertex[i]
		idomMap[v] = idom[v]
		sdomMap[v] = vertex[semi[v]]
	}

	dominates := make([][]bool, numVertices)
	for i := 0; i < numVertices; i++ {
		dominates[i] = make([]bool, numVertices)
	}
	for i := 1; i <= rCount; i++ {
		v := vertex[i]
		curr := v
		for {
			dominates[curr][v] = true
			if curr == entryVertex {
				break
			}
			curr = idom[curr]
		}
	}

	dfSet := make([]map[int]bool, numVertices)
	for i := 0; i < numVertices; i++ {
		dfSet[i] = make(map[int]bool)
	}
	for i := 1; i <= rCount; i++ {
		b := vertex[i]
		var reachPreds []int
		for _, p := range pred[b] {
			if dfnum[p] > 0 {
				reachPreds = append(reachPreds, p)
			}
		}
		if len(reachPreds) >= 2 {
			for _, p := range reachPreds {
				runner := p
				for runner != idom[b] {
					dfSet[runner][b] = true
					if runner == entryVertex {
						break
					}
					runner = idom[runner]
				}
			}
		}
	}

	dfMap := make(map[int][]int, rCount)
	for i := 1; i <= rCount; i++ {
		v := vertex[i]
		var list []int
		for w := range dfSet[v] {
			list = append(list, w)
		}
		sort.Ints(list)
		dfMap[v] = list
	}

	ssaPhi := make(map[string][]int, len(varDefs))
	ssaOK := true
	for varName, defs := range varDefs {
		hasPhi := make([]bool, numVertices)
		inWork := make([]bool, numVertices)
		var work []int
		for _, d := range defs {
			if d >= 0 && d < numVertices && dfnum[d] > 0 && !inWork[d] {
				inWork[d] = true
				work = append(work, d)
			}
		}
		for len(work) > 0 {
			x := work[0]
			work = work[1:]
			for _, y := range dfMap[x] {
				if !hasPhi[y] {
					hasPhi[y] = true
					if !inWork[y] {
						inWork[y] = true
						work = append(work, y)
					}
				}
			}
		}
		var phiList []int
		for v := 0; v < numVertices; v++ {
			if hasPhi[v] {
				phiList = append(phiList, v)
				rc := 0
				for _, p := range pred[v] {
					if dfnum[p] > 0 {
						rc++
					}
				}
				if rc < 2 {
					ssaOK = false
				}
			}
		}
		ssaPhi[varName] = phiList
	}

	crossOK := true
	strictOK := true
	for i := 1; i <= rCount; i++ {
		d := vertex[i]
		reachWithoutD := analyzerBFSWithout(numVertices, entryVertex, d, succ)
		for j := 1; j <= rCount; j++ {
			v := vertex[j]
			if dominates[d][v] != !reachWithoutD[v] {
				crossOK = false
			}
		}
		if d != entryVertex {
			reachWithoutIdom := analyzerBFSWithout(numVertices, entryVertex, idom[d], succ)
			if reachWithoutIdom[d] {
				strictOK = false
			}
		}
	}

	return AnalyzerDominatorSSAReport{
		NumVertices:                    numVertices,
		ReachableVertices:              rCount,
		EntryVertex:                    entryVertex,
		ImmediateDominators:            idomMap,
		Semidominators:                 sdomMap,
		DominanceFrontiers:             dfMap,
		SSAPhiNodes:                    ssaPhi,
		DominatorTreeCrossVerified:     crossOK,
		StrictDominancePathVerified:    strictOK,
		SSAPhiPlacementMinimalVerified: ssaOK,
	}, nil
}

func analyzerBFSWithout(n, entry, blocked int, succ [][]int) []bool {
	reach := make([]bool, n)
	if entry == blocked {
		return reach
	}
	reach[entry] = true
	q := []int{entry}
	for len(q) > 0 {
		u := q[0]
		q = q[1:]
		for _, w := range succ[u] {
			if w != blocked && !reach[w] {
				reach[w] = true
				q = append(q, w)
			}
		}
	}
	return reach
}
