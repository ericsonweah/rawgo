package treewidth

import (
	"errors"
	"sort"
)

var (
	// ErrInvalidGraph indicates an empty or invalid vertex count.
	ErrInvalidGraph = errors.New("treewidth: graph must have at least 1 vertex")
)

// Edge represents an undirected edge {U, V}.
type Edge struct {
	U int `json:"u"`
	V int `json:"v"`
}

// Bag represents a node t in the tree decomposition with vertex subset Vertices and parent Bag ID.
type Bag struct {
	ID       int   `json:"id"`
	Vertices []int `json:"vertices"`
	ParentID int   `json:"parent_id"` // -1 for root
	Children []int `json:"children"`
}

// TreeDecomposition holds the elimination ordering, bags, width, and Running Intersection verification.
type TreeDecomposition struct {
	NumVertices              int   `json:"num_vertices"`
	EliminationOrder         []int `json:"elimination_order"`
	FillEdgesAdded           int   `json:"fill_edges_added"`
	Width                    int   `json:"width"` // max(|Bag| - 1)
	Bags                     []Bag `json:"bags"`
	ValidRunningIntersection bool  `json:"valid_running_intersection"`
}

// MWISResult holds the exact Maximum Weight Independent Set computed via tree-decomposition DP.
type MWISResult struct {
	SelectedVertices []int   `json:"selected_vertices"`
	TotalWeight      float64 `json:"total_weight"`
	TreewidthUsed    int     `json:"treewidth_used"`
	IsIndependent    bool    `json:"is_independent"`
}

// BuildTreeDecomposition constructs aRobertson-Seymour tree decomposition of an undirected graph
// using the Minimum-Fill-In (Greedy Fill-In) elimination heuristic and verifies the Running Intersection Property.
func BuildTreeDecomposition(numVertices int, edges []Edge) (TreeDecomposition, error) {
	if numVertices <= 0 {
		return TreeDecomposition{}, ErrInvalidGraph
	}
	adj := make([][]bool, numVertices)
	origAdj := make([][]bool, numVertices)
	for i := 0; i < numVertices; i++ {
		adj[i] = make([]bool, numVertices)
		origAdj[i] = make([]bool, numVertices)
	}
	for _, e := range edges {
		if e.U >= 0 && e.U < numVertices && e.V >= 0 && e.V < numVertices && e.U != e.V {
			adj[e.U][e.V] = true
			adj[e.V][e.U] = true
			origAdj[e.U][e.V] = true
			origAdj[e.V][e.U] = true
		}
	}

	eliminated := make([]bool, numVertices)
	elimTime := make([]int, numVertices)
	order := make([]int, 0, numVertices)
	rawBags := make([][]int, 0, numVertices)
	fillAdded := 0

	for step := 0; step < numVertices; step++ {
		bestV := -1
		bestFill := 1 << 30
		bestDeg := 1 << 30

		for v := 0; v < numVertices; v++ {
			if eliminated[v] {
				continue
			}
			var nbrs []int
			for u := 0; u < numVertices; u++ {
				if !eliminated[u] && adj[v][u] {
					nbrs = append(nbrs, u)
				}
			}
			fill := 0
			for i := 0; i < len(nbrs); i++ {
				for j := i + 1; j < len(nbrs); j++ {
					if !adj[nbrs[i]][nbrs[j]] {
						fill++
					}
				}
			}
			if fill < bestFill || (fill == bestFill && len(nbrs) < bestDeg) {
				bestFill = fill
				bestDeg = len(nbrs)
				bestV = v
			}
		}

		var bag []int
		bag = append(bag, bestV)
		var nbrs []int
		for u := 0; u < numVertices; u++ {
			if !eliminated[u] && adj[bestV][u] {
				nbrs = append(nbrs, u)
				bag = append(bag, u)
			}
		}
		sort.Ints(bag)
		rawBags = append(rawBags, bag)

		for i := 0; i < len(nbrs); i++ {
			for j := i + 1; j < len(nbrs); j++ {
				u, w := nbrs[i], nbrs[j]
				if !adj[u][w] {
					adj[u][w] = true
					adj[w][u] = true
					fillAdded++
				}
			}
		}
		eliminated[bestV] = true
		elimTime[bestV] = step
		order = append(order, bestV)
	}

	// Build tree structure: bag i (created when eliminating order[i]) connects to bag j > i
	// where order[j] is the earliest-eliminated neighbor of order[i] in bag i.
	bags := make([]Bag, numVertices)
	width := 0
	for i := 0; i < numVertices; i++ {
		if len(rawBags[i])-1 > width {
			width = len(rawBags[i]) - 1
		}
		bags[i] = Bag{
			ID:       i,
			Vertices: rawBags[i],
			ParentID: -1,
		}
	}
	for i := 0; i < numVertices-1; i++ {
		elimV := order[i]
		earliestStep := numVertices + 1
		for _, u := range rawBags[i] {
			if u == elimV {
				continue
			}
			if elimTime[u] > i && elimTime[u] < earliestStep {
				earliestStep = elimTime[u]
			}
		}
		parent := numVertices - 1
		if earliestStep < numVertices {
			parent = earliestStep
		}
		bags[i].ParentID = parent
		bags[parent].Children = append(bags[parent].Children, i)
	}

	valid := verifyRunningIntersection(numVertices, bags)
	return TreeDecomposition{
		NumVertices:              numVertices,
		EliminationOrder:         order,
		FillEdgesAdded:           fillAdded,
		Width:                    width,
		Bags:                     bags,
		ValidRunningIntersection: valid,
	}, nil
}

func verifyRunningIntersection(numVertices int, bags []Bag) bool {
	if len(bags) == 0 {
		return false
	}
	treeAdj := make([][]int, len(bags))
	for i, b := range bags {
		if b.ParentID >= 0 {
			treeAdj[i] = append(treeAdj[i], b.ParentID)
			treeAdj[b.ParentID] = append(treeAdj[b.ParentID], i)
		}
	}
	for v := 0; v < numVertices; v++ {
		inBag := make([]bool, len(bags))
		first := -1
		count := 0
		for i, b := range bags {
			for _, u := range b.Vertices {
				if u == v {
					inBag[i] = true
					if first == -1 {
						first = i
					}
					count++
					break
				}
			}
		}
		if count == 0 {
			return false
		}
		visited := make([]bool, len(bags))
		queue := []int{first}
		visited[first] = true
		reached := 0
		for len(queue) > 0 {
			curr := queue[0]
			queue = queue[1:]
			reached++
			for _, nxt := range treeAdj[curr] {
				if inBag[nxt] && !visited[nxt] {
					visited[nxt] = true
					queue = append(queue, nxt)
				}
			}
		}
		if reached != count {
			return false
		}
	}
	return true
}

// SolveExactMWISOnTreeDecomposition solves Maximum Weight Independent Set via bottom-up dynamic
// programming over the tree decomposition bags (root = NumVertices - 1).
func SolveExactMWISOnTreeDecomposition(td TreeDecomposition, edges []Edge, weights []float64) (MWISResult, error) {
	n := td.NumVertices
	if n <= 0 || len(weights) != n {
		return MWISResult{}, ErrInvalidGraph
	}
	adj := make([][]bool, n)
	for i := range adj {
		adj[i] = make([]bool, n)
	}
	for _, e := range edges {
		if e.U >= 0 && e.U < n && e.V >= 0 && e.V < n && e.U != e.V {
			adj[e.U][e.V] = true
			adj[e.V][e.U] = true
		}
	}

	numBags := len(td.Bags)
	// dpVal[b][mask] = best total weight in subtree rooted at bag b when intersection with bag b is mask
	// dpSet[b][mask] = optimal vertex list in subtree rooted at bag b
	dpVal := make([][]float64, numBags)
	dpSet := make([][][]int, numBags)

	// Because bag i's parent is always > i, iterating i = 0 .. numBags-1 is a valid post-order traversal!
	for b := 0; b < numBags; b++ {
		verts := td.Bags[b].Vertices
		k := len(verts)
		numMasks := 1 << k
		dpVal[b] = make([]float64, numMasks)
		dpSet[b] = make([][]int, numMasks)

		for mask := 0; mask < numMasks; mask++ {
			// Check if mask is independent in G
			indep := true
			var bagWeight float64
			var chosen []int
			for i := 0; i < k && indep; i++ {
				if (mask & (1 << i)) == 0 {
					continue
				}
				u := verts[i]
				bagWeight += weights[u]
				chosen = append(chosen, u)
				for j := i + 1; j < k; j++ {
					if (mask&(1<<j)) != 0 && adj[u][verts[j]] {
						indep = false
						break
					}
				}
			}
			if !indep {
				dpVal[b][mask] = -1e18
				continue
			}

			totalW := bagWeight
			vertexInSolution := make(map[int]bool)
			for _, u := range chosen {
				vertexInSolution[u] = true
			}

			possible := true
			for _, ch := range td.Bags[b].Children {
				chVerts := td.Bags[ch].Vertices
				// Find shared vertices between bag b and child ch
				bestChildVal := -1e18
				var bestChildSet []int

				chMasks := 1 << len(chVerts)
				for cMask := 0; cMask < chMasks; cMask++ {
					if dpVal[ch][cMask] < -1e17 {
						continue
					}
					// Check consistency on shared vertices
					consistent := true
					var sharedWeight float64
					for ci, cv := range chVerts {
						cHas := (cMask & (1 << ci)) != 0
						// Check if cv is inverts
						inParent := false
						pHas := false
						for pi, pv := range verts {
							if pv == cv {
								inParent = true
								pHas = (mask & (1 << pi)) != 0
								break
							}
						}
						if inParent {
							if cHas != pHas {
								consistent = false
								break
							}
							if cHas {
								sharedWeight += weights[cv]
							}
						}
					}
					if !consistent {
						continue
					}
					cand := dpVal[ch][cMask] - sharedWeight
					if cand > bestChildVal {
						bestChildVal = cand
						bestChildSet = dpSet[ch][cMask]
					}
				}
				if bestChildVal < -1e17 {
					possible = false
					break
				}
				totalW += bestChildVal
				for _, u := range bestChildSet {
					vertexInSolution[u] = true
				}
			}
			if !possible {
				dpVal[b][mask] = -1e18
				continue
			}
			dpVal[b][mask] = totalW
			merged := make([]int, 0, len(vertexInSolution))
			for u := range vertexInSolution {
				merged = append(merged, u)
			}
			sort.Ints(merged)
			dpSet[b][mask] = merged
		}
	}

	root := numBags - 1
	bestW := -1e18
	var bestSet []int
	for mask, val := range dpVal[root] {
		if val > bestW {
			bestW = val
			bestSet = dpSet[root][mask]
		}
	}

	isIndep := true
	for i := 0; i < len(bestSet); i++ {
		for j := i + 1; j < len(bestSet); j++ {
			if adj[bestSet[i]][bestSet[j]] {
				isIndep = false
			}
		}
	}

	return MWISResult{
		SelectedVertices: bestSet,
		TotalWeight:      bestW,
		TreewidthUsed:    td.Width,
		IsIndependent:    isIndep,
	}, nil
}
