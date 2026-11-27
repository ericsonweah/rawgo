package gomoryhu

import "fmt"

// Edge represents an undirected weighted edge {U, V} with capacity Capacity >= 0.
type Edge struct {
	U        int   `json:"u"`
	V        int   `json:"v"`
	Capacity int64 `json:"capacity"`
}

// TreeEdge represents one of the N-1 edges of the Gomory-Hu cut tree T,
// together with the two vertex partition sides induced by removing this tree edge.
type TreeEdge struct {
	U             int   `json:"u"`
	V             int   `json:"v"`
	CutWeight     int64 `json:"cut_weight"`
	SideU         []int `json:"side_u"`
	SideV         []int `json:"side_v"`
	GraphCutValue int64 `json:"graph_cut_value"`
}

// CutTreeRequest specifies an undirected graph for Gomory-Hu all-pairs min-cut tree construction.
type CutTreeRequest struct {
	NumVertices int    `json:"num_vertices"`
	Edges       []Edge `json:"edges"`
}

// CutTreeResult reports the N-1 Gomory-Hu tree edges, the N x N all-pairs min-cut matrix,
// the global minimum cut, and exact verification against all N*(N-1)/2 pairwise min-cuts.
type CutTreeResult struct {
	NumVertices                   int        `json:"num_vertices"`
	MaxFlowCallsUsed              int        `json:"max_flow_calls_used"`
	BruteForcePairsCount          int        `json:"brute_force_pairs_count"`
	TreeEdges                     []TreeEdge `json:"tree_edges"`
	AllPairsMinCutMatrix          [][]int64  `json:"all_pairs_min_cut_matrix"`
	GlobalMinCut                  int64      `json:"global_min_cut"`
	GlobalMinCutPair              [2]int     `json:"global_min_cut_pair"`
	TreeEdgeCutEqualityVerified   bool       `json:"tree_edge_cut_equality_verified"`
	AllPairsCutExactMatchVerified bool       `json:"all_pairs_cut_exact_match_verified"`
	UltrametricInequalityVerified bool       `json:"ultrametric_inequality_verified"`
}

func edmondsKarpUndirected(capMat [][]int64, s, t int) (int64, []bool) {
	n := len(capMat)
	res := make([][]int64, n)
	for i := 0; i < n; i++ {
		res[i] = make([]int64, n)
		copy(res[i], capMat[i])
	}
	var maxFlow int64
	for {
		parent := make([]int, n)
		for i := range parent {
			parent[i] = -1
		}
		parent[s] = s
		q := []int{s}
		for len(q) > 0 && parent[t] == -1 {
			u := q[0]
			q = q[1:]
			for v := 0; v < n; v++ {
				if parent[v] == -1 && res[u][v] > 0 {
					parent[v] = u
					q = append(q, v)
				}
			}
		}
		if parent[t] == -1 {
			// Reachable set from s in residual graph
			inS := make([]bool, n)
			for i := 0; i < n; i++ {
				inS[i] = parent[i] != -1
			}
			return maxFlow, inS
		}
		var aug int64 = 1<<62 - 1
		for v := t; v != s; v = parent[v] {
			u := parent[v]
			if res[u][v] < aug {
				aug = res[u][v]
			}
		}
		for v := t; v != s; v = parent[v] {
			u := parent[v]
			res[u][v] -= aug
			res[v][u] += aug
		}
		maxFlow += aug
	}
}

// BuildGomoryHuTree constructs the Gomory-Hu all-pairs minimum s-t cut tree using Gusfield's
// N-1 max-flow algorithm and verifies tree-cut partitions and all-pairs ultrametric properties.
func BuildGomoryHuTree(req CutTreeRequest) (CutTreeResult, error) {
	n := req.NumVertices
	if n < 2 {
		return CutTreeResult{}, fmt.Errorf("gomoryhu: at least 2 vertices are required")
	}
	capMat := make([][]int64, n)
	for i := 0; i < n; i++ {
		capMat[i] = make([]int64, n)
	}
	for _, e := range req.Edges {
		if e.U < 0 || e.U >= n || e.V < 0 || e.V >= n || e.Capacity < 0 {
			return CutTreeResult{}, fmt.Errorf("gomoryhu: invalid edge %+v", e)
		}
		if e.U == e.V {
			continue
		}
		capMat[e.U][e.V] += e.Capacity
		capMat[e.V][e.U] += e.Capacity
	}

	// Gusfield's Gomory-Hu Tree construction (1990):
	// parent[i] initialized to 0 for all i in 1..n-1; fl[i] stores the weight of tree edge (i, parent[i])
	parent := make([]int, n)
	fl := make([]int64, n)
	for i := 1; i < n; i++ {
		t := parent[i]
		cutVal, inS := edmondsKarpUndirected(capMat, i, t)
		fl[i] = cutVal
		for j := i + 1; j < n; j++ {
			if parent[j] == t && inS[j] {
				parent[j] = i
			}
		}
		if inS[parent[t]] {
			parent[i] = parent[t]
			parent[t] = i
			fl[i] = fl[t]
			fl[t] = cutVal
		}
	}

	// Build adjacency list of the Gomory-Hu tree T
	type tAdj struct {
		to int
		w  int64
		id int
	}
	treeAdj := make([][]tAdj, n)
	treeEdges := make([]TreeEdge, 0, n-1)
	for i := 1; i < n; i++ {
		u := i
		v := parent[i]
		w := fl[i]
		id := len(treeEdges)
		treeAdj[u] = append(treeAdj[u], tAdj{to: v, w: w, id: id})
		treeAdj[v] = append(treeAdj[v], tAdj{to: u, w: w, id: id})
		treeEdges = append(treeEdges, TreeEdge{U: u, V: v, CutWeight: w})
	}

	// For each tree edge e = (u, v), find the two connected components SideU and SideV in T \ {e}
	// and verify whether the cut value in G equals e.CutWeight (Gomory-Hu property).
	treeCutOK := true
	for eid := range treeEdges {
		te := &treeEdges[eid]
		inSideU := make([]bool, n)
		q := []int{te.U}
		inSideU[te.U] = true
		for len(q) > 0 {
			cur := q[0]
			q = q[1:]
			for _, nb := range treeAdj[cur] {
				if nb.id == eid || inSideU[nb.to] {
					continue
				}
				inSideU[nb.to] = true
				q = append(q, nb.to)
			}
		}
		for x := 0; x < n; x++ {
			if inSideU[x] {
				te.SideU = append(te.SideU, x)
			} else {
				te.SideV = append(te.SideV, x)
			}
		}
		var gCut int64
		for u := 0; u < n; u++ {
			if !inSideU[u] {
				continue
			}
			for v := 0; v < n; v++ {
				if !inSideU[v] {
					gCut += capMat[u][v]
				}
			}
		}
		te.GraphCutValue = gCut
		if gCut != te.CutWeight {
			treeCutOK = false
		}
	}

	// Compute all-pairs bottleneck min-cut matrix M[i][j] from tree paths
	M := make([][]int64, n)
	for s := 0; s < n; s++ {
		M[s] = make([]int64, n)
		vis := make([]bool, n)
		vis[s] = true
		type qItem struct {
			u    int
			bneck int64
		}
		q := []qItem{{u: s, bneck: 1<<62 - 1}}
		for len(q) > 0 {
			it := q[0]
			q = q[1:]
			for _, nb := range treeAdj[it.u] {
				if vis[nb.to] {
					continue
				}
				vis[nb.to] = true
				bn := it.bneck
				if nb.w < bn {
					bn = nb.w
				}
				M[s][nb.to] = bn
				q = append(q, qItem{u: nb.to, bneck: bn})
			}
		}
	}

	// Verify all N*(N-1)/2 pairs against independent s-t max-flow and identify global minimum cut
	allPairsOK := true
	var globalMin int64 = 1<<62 - 1
	var globalPair [2]int
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			exactIJ, _ := edmondsKarpUndirected(capMat, i, j)
			if M[i][j] != exactIJ {
				allPairsOK = false
			}
			if M[i][j] < globalMin {
				globalMin = M[i][j]
				globalPair = [2]int{i, j}
			}
		}
	}

	// Verify ultrametric triangle inequality: M[i][k] >= min(M[i][j], M[j][k]) for all distinct i, j, k
	ultraOK := true
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			if j == i {
				continue
			}
			for k := 0; k < n; k++ {
				if k == i || k == j {
					continue
				}
				minIJJK := M[i][j]
				if M[j][k] < minIJJK {
					minIJJK = M[j][k]
				}
				if M[i][k] < minIJJK {
					ultraOK = false
				}
			}
		}
	}

	return CutTreeResult{
		NumVertices:                   n,
		MaxFlowCallsUsed:              n - 1,
		BruteForcePairsCount:          n * (n - 1) / 2,
		TreeEdges:                     treeEdges,
		AllPairsMinCutMatrix:          M,
		GlobalMinCut:                  globalMin,
		GlobalMinCutPair:              globalPair,
		TreeEdgeCutEqualityVerified:   treeCutOK,
		AllPairsCutExactMatchVerified: allPairsOK,
		UltrametricInequalityVerified: ultraOK,
	}, nil
}
