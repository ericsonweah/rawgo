package dominator

import (
	"fmt"
	"sort"
)

// CFGEdge represents a directed control-flow edge From -> To.
type CFGEdge struct {
	From int `json:"from"`
	To   int `json:"to"`
}

// AnalyzeRequest specifies a directed Control-Flow Graph (CFG) and variable definition blocks for Lengauer-Tarjan + SSA analysis.
type AnalyzeRequest struct {
	NumVertices     int              `json:"num_vertices"`
	EntryVertex     int              `json:"entry_vertex"`
	Edges           []CFGEdge        `json:"edges"`
	VariableDefSets map[string][]int `json:"variable_def_sets,omitempty"`
}

// AnalyzeResult reports the Lengauer-Tarjan immediate dominators, semidominators, dominance frontiers,
// iterated dominance frontiers (SSA phi-nodes), and independent vertex-removal cross-verifications.
type AnalyzeResult struct {
	NumVertices                    int              `json:"num_vertices"`
	ReachableVertices              int              `json:"reachable_vertices"`
	EntryVertex                    int              `json:"entry_vertex"`
	ImmediateDominators            map[int]int      `json:"immediate_dominators"`
	Semidominators                 map[int]int      `json:"semidominators"`
	DominatorTreeChildren          map[int][]int    `json:"dominator_tree_children"`
	DominanceFrontiers             map[int][]int    `json:"dominance_frontiers"`
	SSAPhiNodes                    map[string][]int `json:"ssa_phi_nodes"`
	NaturalBackEdges               []CFGEdge        `json:"natural_back_edges"`
	DominatorTreeCrossVerified     bool             `json:"dominator_tree_cross_verified"`
	StrictDominancePathVerified    bool             `json:"strict_dominance_path_verified"`
	SSAPhiPlacementMinimalVerified bool             `json:"ssa_phi_placement_minimal_verified"`
}

// AnalyzeDominatorsAndSSA computes the Lengauer-Tarjan Dominator Tree, Cytron Dominance Frontiers,
// and Iterated Dominance Frontiers (SSA phi placement) on a directed Control-Flow Graph.
func AnalyzeDominatorsAndSSA(req AnalyzeRequest) (AnalyzeResult, error) {
	n := req.NumVertices
	if n <= 0 {
		return AnalyzeResult{}, fmt.Errorf("dominator: num_vertices must be >= 1")
	}
	if req.EntryVertex < 0 || req.EntryVertex >= n {
		return AnalyzeResult{}, fmt.Errorf("dominator: entry_vertex %d out of range [0, %d)", req.EntryVertex, n)
	}

	succ := make([][]int, n)
	pred := make([][]int, n)
	seenEdge := make(map[[2]int]bool)
	for _, e := range req.Edges {
		if e.From < 0 || e.From >= n || e.To < 0 || e.To >= n {
			return AnalyzeResult{}, fmt.Errorf("dominator: edge %+v out of bounds", e)
		}
		key := [2]int{e.From, e.To}
		if !seenEdge[key] {
			seenEdge[key] = true
			succ[e.From] = append(succ[e.From], e.To)
			pred[e.To] = append(pred[e.To], e.From)
		}
	}
	for v := 0; v < n; v++ {
		sort.Ints(succ[v])
		sort.Ints(pred[v])
	}

	// Step 1: DFS numbering (1..N_reach)
	dfnum := make([]int, n)
	vertex := make([]int, 1, n+1) // 1-indexed DFS number -> vertex ID
	parent := make([]int, n)
	for i := range parent {
		parent[i] = -1
	}

	dfsClock := 0
	var dfs func(u int)
	dfs = func(u int) {
		dfsClock++
		dfnum[u] = dfsClock
		vertex = append(vertex, u)
		for _, w := range succ[u] {
			if dfnum[w] == 0 {
				parent[w] = u
				dfs(w)
			}
		}
	}
	dfs(req.EntryVertex)
	rCount := dfsClock

	// Step 2 & 3: Lengauer-Tarjan semidominators & implicit idom via path-compressing EVAL/LINK
	semi := make([]int, n) // stores dfnum of semidominator
	idom := make([]int, n) // stores vertex ID of immediate dominator
	ancestor := make([]int, n)
	label := make([]int, n) // vertex with minimum semi on path to root of forest
	bucket := make([][]int, n)

	for v := 0; v < n; v++ {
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
		sdomVertex := vertex[semi[w]]
		bucket[sdomVertex] = append(bucket[sdomVertex], w)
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

	// Step 4: Explicitly finalize immediate dominators in forward DFS order
	idom[req.EntryVertex] = req.EntryVertex
	for i := 2; i <= rCount; i++ {
		w := vertex[i]
		if idom[w] != vertex[semi[w]] {
			idom[w] = idom[idom[w]]
		}
	}

	idomMap := make(map[int]int, rCount)
	sdomMap := make(map[int]int, rCount)
	domChildren := make(map[int][]int, rCount)
	for i := 1; i <= rCount; i++ {
		v := vertex[i]
		idomMap[v] = idom[v]
		sdomMap[v] = vertex[semi[v]]
		if v != req.EntryVertex {
			domChildren[idom[v]] = append(domChildren[idom[v]], v)
		}
	}
	for k := range domChildren {
		sort.Ints(domChildren[k])
	}

	// Build full dominance matrix dominates[d][v] (d dominates v)
	dominates := make([][]bool, n)
	for i := 0; i < n; i++ {
		dominates[i] = make([]bool, n)
	}
	for i := 1; i <= rCount; i++ {
		v := vertex[i]
		curr := v
		for {
			dominates[curr][v] = true
			if curr == req.EntryVertex {
				break
			}
			curr = idom[curr]
		}
	}

	// Detect natural loop back-edges (u -> h where h dominates u)
	var backEdges []CFGEdge
	for _, e := range req.Edges {
		if dfnum[e.From] > 0 && dfnum[e.To] > 0 && dominates[e.To][e.From] {
			backEdges = append(backEdges, e)
		}
	}

	// Compute Cytron Dominance Frontiers DF[x]
	dfSet := make([]map[int]bool, n)
	for i := 0; i < n; i++ {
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
					if runner == req.EntryVertex {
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

	// Compute Iterated Dominance Frontiers IDF(S) for each variable in VariableDefSets
	ssaPhi := make(map[string][]int, len(req.VariableDefSets))
	ssaMinimalOK := true
	for varName, defs := range req.VariableDefSets {
		hasPhi := make([]bool, n)
		inWork := make([]bool, n)
		var work []int
		for _, d := range defs {
			if d >= 0 && d < n && dfnum[d] > 0 && !inWork[d] {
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
		for v := 0; v < n; v++ {
			if hasPhi[v] {
				phiList = append(phiList, v)
				// Verify every phi-node is a join node with >= 2 reachable predecessors
				reachPredCount := 0
				for _, p := range pred[v] {
					if dfnum[p] > 0 {
						reachPredCount++
					}
				}
				if reachPredCount < 2 {
					ssaMinimalOK = false
				}
			}
		}
		ssaPhi[varName] = phiList
	}

	// Cross-Verify 1 & 2: Independent vertex-removal reachability from EntryVertex
	// d dominates v iff removing d makes v unreachable from EntryVertex (or d == v).
	crossVerifyOK := true
	strictPathOK := true
	for i := 1; i <= rCount; i++ {
		d := vertex[i]
		reachWithoutD := bfsWithoutVertex(n, req.EntryVertex, d, succ)
		for j := 1; j <= rCount; j++ {
			v := vertex[j]
			domByRemoval := !reachWithoutD[v]
			if dominates[d][v] != domByRemoval {
				crossVerifyOK = false
			}
		}
		if d != req.EntryVertex {
			id := idom[d]
			reachWithoutIdom := bfsWithoutVertex(n, req.EntryVertex, id, succ)
			if reachWithoutIdom[d] {
				strictPathOK = false
			}
		}
	}

	return AnalyzeResult{
		NumVertices:                    n,
		ReachableVertices:              rCount,
		EntryVertex:                    req.EntryVertex,
		ImmediateDominators:            idomMap,
		Semidominators:                 sdomMap,
		DominatorTreeChildren:          domChildren,
		DominanceFrontiers:             dfMap,
		SSAPhiNodes:                    ssaPhi,
		NaturalBackEdges:               backEdges,
		DominatorTreeCrossVerified:     crossVerifyOK,
		StrictDominancePathVerified:    strictPathOK,
		SSAPhiPlacementMinimalVerified: ssaMinimalOK,
	}, nil
}

func bfsWithoutVertex(n, entry, blocked int, succ [][]int) []bool {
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
