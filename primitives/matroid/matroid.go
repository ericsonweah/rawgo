package matroid

import (
	"errors"
	"sort"
)

var (
	// ErrInvalidMatroid indicates an empty ground set or invalid vertex/color specification.
	ErrInvalidMatroid = errors.New("matroid: invalid ground set or matroid specification")
)

//ColoredEdge represents an element of the ground set E with endpoints (U, V), Color class, and Weight.
type ColoredEdge struct {
	ID     int     `json:"id"`
	U      int     `json:"u"`
	V      int     `json:"v"`
	Color  int     `json:"color"`
	Weight float64 `json:"weight"`
}

// IntersectionResult holds the Edmonds-Lawler matroid intersection solution S in I_1 intersect I_2.
type IntersectionResult struct {
	SelectedEdgeIDs []int         `json:"selected_edge_ids"`
	SelectedEdges   []ColoredEdge `json:"selected_edges"`
	Rank            int           `json:"rank"`
	Augmentations   int           `json:"augmentations"`
	IsForest        bool          `json:"is_forest"`
	ColorCounts     map[int]int   `json:"color_counts"`
}

// GreedyMatroidResult holds the Rado-Edmonds maximum-weight independent set.
type GreedyMatroidResult struct {
	SelectedEdgeIDs []int   `json:"selected_edge_ids"`
	TotalWeight     float64 `json:"total_weight"`
	Rank            int     `json:"rank"`
}

// SubmodularResult holds the Nemhauser-Wolsey-Fisher greedy submodular maximization output.
type SubmodularResult struct {
	SelectedIndices []int     `json:"selected_indices"`
	TotalValue      float64   `json:"total_value"`
	MarginalGains   []float64 `json:"marginal_gains"`
}

func isGraphicIndependent(numVertices int, edges []ColoredEdge, inSet []bool) bool {
	parent := make([]int, numVertices)
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(x int) int {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	for idx, keep := range inSet {
		if !keep {
			continue
		}
		e := edges[idx]
		ru, rv := find(e.U), find(e.V)
		if ru == rv {
			return false
		}
		parent[ru] = rv
	}
	return true
}

func isPartitionIndependent(edges []ColoredEdge, colorCaps map[int]int, inSet []bool) bool {
	counts := make(map[int]int)
	for idx, keep := range inSet {
		if !keep {
			continue
		}
		c := edges[idx].Color
		counts[c]++
		if capLim, ok := colorCaps[c]; ok && counts[c] > capLim {
			return false
		}
	}
	return true
}

// IntersectGraphicAndPartitionMatroids computes the maximum-cardinality common independent set
// S in I_1 intersect I_2 of a Graphic Matroid (over numVertices) and a Partition Matroid (colorCaps)
// using Lawler's shortest-augmenting-path matroid intersection algorithm.
func IntersectGraphicAndPartitionMatroids(numVertices int, edges []ColoredEdge, colorCaps map[int]int) (*IntersectionResult, error) {
	m := len(edges)
	if numVertices <= 0 || m == 0 {
		return nil, ErrInvalidMatroid
	}
	for _, e := range edges {
		if e.U < 0 || e.U >= numVertices || e.V < 0 || e.V >= numVertices || e.U == e.V {
			return nil, ErrInvalidMatroid
		}
	}

	inS := make([]bool, m)
	augmentations := 0

	for {
		// Identify source set X1 = { y in E \ S : S U {y} in I1 }
		// and sink set X2 = { y in E \ S : S U {y} in I2 }
		x1 := make([]bool, m)
		x2 := make([]bool, m)
		adj := make([][]int, m)

		for y := 0; y < m; y++ {
			if inS[y] {
				continue
			}
			inS[y] = true
			if isGraphicIndependent(numVertices, edges, inS) {
				x1[y] = true
			}
			if isPartitionIndependent(edges, colorCaps, inS) {
				x2[y] = true
			}
			inS[y] = false
		}

		// Build exchange bipartite digraph:
		// For x in S and y in E \ S:
		//   x -> y if (S \ {x}) U {y} in I1
		//   y -> x if (S \ {x}) U {y} in I2
		for x := 0; x < m; x++ {
			if !inS[x] {
				continue
			}
			inS[x] = false
			for y := 0; y < m; y++ {
				if inS[y] || y == x {
					continue
				}
				inS[y] = true
				if isGraphicIndependent(numVertices, edges, inS) {
					adj[x] = append(adj[x], y)
				}
				if isPartitionIndependent(edges, colorCaps, inS) {
					adj[y] = append(adj[y], x)
				}
				inS[y] = false
			}
			inS[x] = true
		}

		// Shortest augmenting path from X1 to X2 via BFS
		dist := make([]int, m)
		prev := make([]int, m)
		for i := 0; i < m; i++ {
			dist[i] = -1
			prev[i] = -1
		}
		var queue []int
		targetSink := -1
		for y := 0; y < m; y++ {
			if x1[y] {
				dist[y] = 0
				queue = append(queue, y)
				if x2[y] {
					targetSink = y
					break
				}
			}
		}

		for len(queue) > 0 && targetSink == -1 {
			u := queue[0]
			queue = queue[1:]
			for _, v := range adj[u] {
				if dist[v] == -1 {
					dist[v] = dist[u] + 1
					prev[v] = u
					if x2[v] {
						targetSink = v
						break
					}
					queue = append(queue, v)
				}
			}
		}

		if targetSink == -1 {
			break
		}

		// Symmetric difference S <- S \Delta V(P)
		for cur := targetSink; cur != -1; cur = prev[cur] {
			inS[cur] = !inS[cur]
		}
		augmentations++
	}

	var selIDs []int
	var selEdges []ColoredEdge
	colorCounts := make(map[int]int)
	for i, keep := range inS {
		if keep {
			selIDs = append(selIDs, edges[i].ID)
			selEdges = append(selEdges, edges[i])
			colorCounts[edges[i].Color]++
		}
	}

	return &IntersectionResult{
		SelectedEdgeIDs: selIDs,
		SelectedEdges:   selEdges,
		Rank:            len(selEdges),
		Augmentations:   augmentations,
		IsForest:        isGraphicIndependent(numVertices, edges, inS),
		ColorCounts:     colorCounts,
	}, nil
}

// SolveRadoEdmondsGreedy computes the maximum-weight independent set of a Graphic Matroid
// using the Rado-Edmonds greedy algorithm.
func SolveRadoEdmondsGreedy(numVertices int, edges []ColoredEdge) (*GreedyMatroidResult, error) {
	if numVertices <= 0 || len(edges) == 0 {
		return nil, ErrInvalidMatroid
	}
	order := make([]int, len(edges))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(i, j int) bool {
		if edges[order[i]].Weight != edges[order[j]].Weight {
			return edges[order[i]].Weight > edges[order[j]].Weight
		}
		return edges[order[i]].ID < edges[order[j]].ID
	})

	inS := make([]bool, len(edges))
	var selIDs []int
	var totalWeight float64
	for _, idx := range order {
		if edges[idx].Weight <= 0 {
			continue
		}
		inS[idx] = true
		if isGraphicIndependent(numVertices, edges, inS) {
			selIDs = append(selIDs, edges[idx].ID)
			totalWeight += edges[idx].Weight
		} else {
			inS[idx] = false
		}
	}

	return &GreedyMatroidResult{
		SelectedEdgeIDs: selIDs,
		TotalWeight:     totalWeight,
		Rank:            len(selIDs),
	}, nil
}

// MaximizeSubmodularCoverage greedily selects up to budget subsets from subsets to maximize
// weighted element coverage sum_{e in U_{i in S} subsets[i]} elementWeights[e].
func MaximizeSubmodularCoverage(elementWeights []float64, subsets [][]int, budget int) (*SubmodularResult, error) {
	if len(elementWeights) == 0 || len(subsets) == 0 || budget <= 0 {
		return nil, ErrInvalidMatroid
	}
	covered := make([]bool, len(elementWeights))
	usedSet := make([]bool, len(subsets))

	var selected []int
	var gains []float64
	var total float64

	for step := 0; step < budget && step < len(subsets); step++ {
		bestIdx := -1
		bestGain := -1.0
		for i, sub := range subsets {
			if usedSet[i] {
				continue
			}
			var gain float64
			for _, elem := range sub {
				if elem >= 0 && elem < len(elementWeights) && !covered[elem] {
					gain += elementWeights[elem]
				}
			}
			if gain > bestGain {
				bestGain = gain
				bestIdx = i
			}
		}
		if bestIdx == -1 || bestGain <= 0 {
			break
		}
		usedSet[bestIdx] = true
		selected = append(selected, bestIdx)
		gains = append(gains, bestGain)
		total += bestGain
		for _, elem := range subsets[bestIdx] {
			if elem >= 0 && elem < len(elementWeights) {
				covered[elem] = true
			}
		}
	}

	return &SubmodularResult{
		SelectedIndices: selected,
		TotalValue:      total,
		MarginalGains:   gains,
	}, nil
}
