package graph

import (
	"fmt"
	"math"
	"sort"
)

// GraphKargerSteinCutReport summarizes Karger-Stein O(N^2 log^3 N) recursive randomized contraction
// and Stoer-Wagner cross-verification on an undirected capacity matrix in primitives/graph.
type GraphKargerSteinCutReport struct {
	NumVertices                    int     `json:"num_vertices"`
	OuterTreesExecuted             int     `json:"outer_trees_executed"`
	RecursiveBranchesCount         int     `json:"recursive_branches_count"`
	MinCutWeight                   float64 `json:"min_cut_weight"`
	DeterministicStoerWagnerWeight float64 `json:"deterministic_stoer_wagner_weight"`
	SideA                          []int   `json:"side_a"`
	SideB                          []int   `json:"side_b"`
	PartitionValidVerified         bool    `json:"partition_valid_verified"`
	CutCapacityExactVerified       bool    `json:"cut_capacity_exact_verified"`
	StoerWagnerMatchVerified       bool    `json:"stoer_wagner_match_verified"`
}

type ksState struct {
	active  []int
	members [][]int
	adj     [][]float64
	deg     []float64
}

func cloneKSState(s *ksState) *ksState {
	n := len(s.adj)
	act := make([]int, len(s.active))
	copy(act, s.active)
	mem := make([][]int, n)
	for _, u := range s.active {
		cp := make([]int, len(s.members[u]))
		copy(cp, s.members[u])
		mem[u] = cp
	}
	adj := make([][]float64, n)
	for _, u := range s.active {
		row := make([]float64, n)
		for _, v := range s.active {
			row[v] = s.adj[u][v]
		}
		adj[u] = row
	}
	deg := make([]float64, n)
	copy(deg, s.deg)
	return &ksState{active: act, members: mem, adj: adj, deg: deg}
}

// ComputeGraphMinCutKargerStein executes Karger & Stein's recursive randomized contraction algorithm
// over a symmetric undirected capacity matrix inside primitives/graph with zero sibling dependencies.
func ComputeGraphMinCutKargerStein(capacityMatrix [][]float64, outerTrees int, seed uint64) (GraphKargerSteinCutReport, error) {
	n := len(capacityMatrix)
	if n < 2 {
		return GraphKargerSteinCutReport{}, fmt.Errorf("graph: at least 2 vertices required")
	}
	capMat := make([][]float64, n)
	for i := 0; i < n; i++ {
		if len(capacityMatrix[i]) != n {
			return GraphKargerSteinCutReport{}, fmt.Errorf("graph: capacity matrix must be square")
		}
		capMat[i] = make([]float64, n)
	}
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			v := capacityMatrix[i][j]
			if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
				return GraphKargerSteinCutReport{}, fmt.Errorf("graph: invalid capacity [%d][%d]=%v", i, j, v)
			}
			if i != j && v > 0 {
				capMat[i][j] += 0.5 * v
				capMat[j][i] += 0.5 * v
			}
		}
	}

	if seed == 0 {
		seed = 0x20261110b330001
	}
	nextU64 := func() uint64 {
		seed += 0x9e3779b97f4a7c15
		z := seed
		z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
		z = (z ^ (z >> 27)) * 0x94d049bb133111eb
		return z ^ (z >> 31)
	}
	nextF64 := func() float64 {
		return float64(nextU64()>>11) / float64(uint64(1)<<53)
	}

	contractDown := func(s *ksState, target int) {
		for len(s.active) > target {
			var twoW float64
			for _, u := range s.active {
				twoW += s.deg[u]
			}
			var uIdx, vIdx int
			if twoW <= 1e-15 {
				uIdx = int(nextU64() % uint64(len(s.active)))
				vIdx = (uIdx + 1 + int(nextU64()%uint64(len(s.active)-1))) % len(s.active)
			} else {
				pu := nextF64() * twoW
				uIdx = len(s.active) - 1
				for idx, u := range s.active {
					pu -= s.deg[u]
					if pu <= 0 {
						uIdx = idx
						break
					}
				}
				u := s.active[uIdx]
				pv := nextF64() * s.deg[u]
				vIdx = -1
				for idx, v := range s.active {
					if idx == uIdx || s.adj[u][v] <= 0 {
						continue
					}
					pv -= s.adj[u][v]
					if pv <= 0 {
						vIdx = idx
						break
					}
				}
				if vIdx < 0 {
					for idx, v := range s.active {
						if idx != uIdx && s.adj[u][v] > 0 {
							vIdx = idx
						}
					}
					if vIdx < 0 {
						vIdx = (uIdx + 1) % len(s.active)
					}
				}
			}
			if uIdx > vIdx {
				uIdx, vIdx = vIdx, uIdx
			}
			u := s.active[uIdx]
			v := s.active[vIdx]
			last := len(s.active) - 1
			s.active[vIdx] = s.active[last]
			s.active = s.active[:last]

			wUV := s.adj[u][v]
			s.adj[u][v] = 0
			s.adj[v][u] = 0
			s.deg[u] -= wUV
			for _, x := range s.active {
				if x == u {
					continue
				}
				wVX := s.adj[v][x]
				if wVX > 0 {
					s.adj[u][x] += wVX
					s.adj[x][u] = s.adj[u][x]
					s.deg[u] += wVX
				}
				s.adj[v][x] = 0
				s.adj[x][v] = 0
			}
			s.deg[v] = 0
			s.members[u] = append(s.members[u], s.members[v]...)
			s.members[v] = nil
		}
	}

	branches := 0
	var recurse func(s *ksState) (float64, []int)
	recurse = func(s *ksState) (float64, []int) {
		k := len(s.active)
		if k <= 6 {
			if k <= 2 {
				u, v := s.active[0], s.active[1]
				return s.adj[u][v], append([]int(nil), s.members[u]...)
			}
			bestW := math.Inf(1)
			var bestS []int
			limit := (1 << (k - 1)) - 1
			for mask := 1; mask <= limit; mask++ {
				var cw float64
				for i := 0; i < k; i++ {
					inI := (mask & (1 << i)) != 0
					for j := i + 1; j < k; j++ {
						if inI != ((mask & (1 << j)) != 0) {
							cw += s.adj[s.active[i]][s.active[j]]
						}
					}
				}
				if cw < bestW {
					bestW = cw
					bestS = bestS[:0]
					for i := 0; i < k; i++ {
						if (mask & (1 << i)) != 0 {
							bestS = append(bestS, s.members[s.active[i]]...)
						}
					}
				}
			}
			return bestW, bestS
		}
		t := int(math.Ceil(1.0 + float64(k)/math.Sqrt2))
		if t >= k {
			t = k - 1
		}
		branches += 2
		b1 := cloneKSState(s)
		contractDown(b1, t)
		w1, s1 := recurse(b1)

		b2 := cloneKSState(s)
		contractDown(b2, t)
		w2, s2 := recurse(b2)
		if w1 <= w2 {
			return w1, s1
		}
		return w2, s2
	}

	if outerTrees <= 0 {
		ln := math.Max(1.0, math.Log(float64(n)))
		outerTrees = int(math.Ceil(2.0 * ln * ln))
		if outerTrees < 8 {
			outerTrees = 8
		}
	}

	base := &ksState{
		active:  make([]int, n),
		members: make([][]int, n),
		adj:     make([][]float64, n),
		deg:     make([]float64, n),
	}
	for i := 0; i < n; i++ {
		base.active[i] = i
		base.members[i] = []int{i}
		base.adj[i] = append([]float64(nil), capMat[i]...)
		for j := 0; j < n; j++ {
			if i != j {
				base.deg[i] += capMat[i][j]
			}
		}
	}

	bestW := math.Inf(1)
	var bestSide []int
	for tr := 0; tr < outerTrees; tr++ {
		branches++
		w, side := recurse(cloneKSState(base))
		if w < bestW-1e-12 {
			bestW = w
			bestSide = append([]int(nil), side...)
		}
	}

	sort.Ints(bestSide)
	inSideA := make([]bool, n)
	for _, u := range bestSide {
		inSideA[u] = true
	}
	var sideA, sideB []int
	for u := 0; u < n; u++ {
		if inSideA[u] {
			sideA = append(sideA, u)
		} else {
			sideB = append(sideB, u)
		}
	}
	if len(sideA) > 0 && len(sideB) > 0 && sideB[0] < sideA[0] {
		sideA, sideB = sideB, sideA
	}

	inA := make([]bool, n)
	for _, u := range sideA {
		inA[u] = true
	}
	var directCut float64
	for u := 0; u < n; u++ {
		if !inA[u] {
			continue
		}
		for v := 0; v < n; v++ {
			if !inA[v] {
				directCut += capMat[u][v]
			}
		}
	}

	// Independent deterministic Stoer-Wagner MAS verification
	work := make([][]float64, n)
	actSW := make([]bool, n)
	for i := 0; i < n; i++ {
		work[i] = append([]float64(nil), capMat[i]...)
		actSW[i] = true
	}
	swBest := math.Inf(1)
	for phase := 1; phase <= n-1; phase++ {
		rem := n - phase + 1
		inMAS := make([]bool, n)
		conn := make([]float64, n)
		order := make([]int, 0, rem)
		for step := 0; step < rem; step++ {
			bn := -1
			bc := -1.0
			for v := 0; v < n; v++ {
				if actSW[v] && !inMAS[v] && conn[v] > bc {
					bc = conn[v]
					bn = v
				}
			}
			inMAS[bn] = true
			order = append(order, bn)
			for v := 0; v < n; v++ {
				if actSW[v] && !inMAS[v] {
					conn[v] += work[bn][v]
				}
			}
		}
		sNode := order[len(order)-2]
		tNode := order[len(order)-1]
		if conn[tNode] < swBest {
			swBest = conn[tNode]
		}
		actSW[tNode] = false
		for v := 0; v < n; v++ {
			if actSW[v] && v != sNode {
				work[sNode][v] += work[tNode][v]
				work[v][sNode] = work[sNode][v]
			}
		}
	}

	return GraphKargerSteinCutReport{
		NumVertices:                    n,
		OuterTreesExecuted:             outerTrees,
		RecursiveBranchesCount:         branches,
		MinCutWeight:                   bestW,
		DeterministicStoerWagnerWeight: swBest,
		SideA:                          sideA,
		SideB:                          sideB,
		PartitionValidVerified:         len(sideA) > 0 && len(sideB) > 0 && len(sideA)+len(sideB) == n,
		CutCapacityExactVerified:       math.Abs(directCut-bestW) <= 1e-9,
		StoerWagnerMatchVerified:       math.Abs(bestW-swBest) <= 1e-9,
	}, nil
}
