package mesh

import "fmt"

// MeshGomoryHuBottleneckReport summarizes a Gusfield/Gomory-Hu all-pairs min-cut tree analysis on a mesh topology.
type MeshGomoryHuBottleneckReport struct {
	NumNodes                      int       `json:"num_nodes"`
	MaxFlowCallsUsed              int       `json:"max_flow_calls_used"`
	AllPairsMinCutMatrix          [][]int64 `json:"all_pairs_min_cut_matrix"`
	GlobalMinCutBandwidth         int64     `json:"global_min_cut_bandwidth"`
	AllPairsCutExactMatchVerified bool      `json:"all_pairs_cut_exact_match_verified"`
	UltrametricInequalityVerified bool      `json:"ultrametric_inequality_verified"`
}

func meshEdmondsKarp(capMat [][]int64, s, t int) (int64, []bool) {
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

// ComputeMeshAllPairsGomoryHuCuts constructs the Gusfield/Gomory-Hu all-pairs min-cut tree
// over a symmetric mesh link-capacity matrix in N-1 max-flow calls.
// Self-contained inside primitives/mesh (zero sibling imports).
func ComputeMeshAllPairsGomoryHuCuts(capMat [][]int64) (MeshGomoryHuBottleneckReport, error) {
	n := len(capMat)
	if n < 2 {
		return MeshGomoryHuBottleneckReport{}, fmt.Errorf("mesh: at least 2 nodes required")
	}
	for i := 0; i < n; i++ {
		if len(capMat[i]) != n {
			return MeshGomoryHuBottleneckReport{}, fmt.Errorf("mesh: capacity matrix must be square")
		}
	}
	parent := make([]int, n)
	fl := make([]int64, n)
	for i := 1; i < n; i++ {
		t := parent[i]
		cutVal, inS := meshEdmondsKarp(capMat, i, t)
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

	type tEdge struct {
		to int
		w  int64
	}
	adj := make([][]tEdge, n)
	for i := 1; i < n; i++ {
		adj[i] = append(adj[i], tEdge{to: parent[i], w: fl[i]})
		adj[parent[i]] = append(adj[parent[i]], tEdge{to: i, w: fl[i]})
	}

	M := make([][]int64, n)
	for s := 0; s < n; s++ {
		M[s] = make([]int64, n)
		vis := make([]bool, n)
		vis[s] = true
		type qItem struct {
			u  int
			bn int64
		}
		q := []qItem{{u: s, bn: 1<<62 - 1}}
		for len(q) > 0 {
			it := q[0]
			q = q[1:]
			for _, nb := range adj[it.u] {
				if vis[nb.to] {
					continue
				}
				vis[nb.to] = true
				bn := it.bn
				if nb.w < bn {
					bn = nb.w
				}
				M[s][nb.to] = bn
				q = append(q, qItem{u: nb.to, bn: bn})
			}
		}
	}

	allOK := true
	var globalMin int64 = 1<<62 - 1
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			c, _ := meshEdmondsKarp(capMat, i, j)
			if c != M[i][j] {
				allOK = false
			}
			if M[i][j] < globalMin {
				globalMin = M[i][j]
			}
		}
	}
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
				mn := M[i][j]
				if M[j][k] < mn {
					mn = M[j][k]
				}
				if M[i][k] < mn {
					ultraOK = false
				}
			}
		}
	}

	return MeshGomoryHuBottleneckReport{
		NumNodes:                      n,
		MaxFlowCallsUsed:              n - 1,
		AllPairsMinCutMatrix:          M,
		GlobalMinCutBandwidth:         globalMin,
		AllPairsCutExactMatchVerified: allOK,
		UltrametricInequalityVerified: ultraOK,
	}, nil
}
