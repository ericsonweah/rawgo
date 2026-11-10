package karger

import (
	"fmt"
	"math"
	"sort"
)

// WeightedEdge represents an undirected weighted edge (or multi-edge) between U and V.
type WeightedEdge struct {
	U      int     `json:"u"`
	V      int     `json:"v"`
	Weight float64 `json:"weight"`
}

// MinCutRequest configures David Karger's Randomized Contraction or Karger-Stein's
// O(N^2 log^3 N) recursive global minimum cut solver.
type MinCutRequest struct {
	NumVertices    int            `json:"num_vertices"`
	Edges          []WeightedEdge `json:"edges,omitempty"`
	CapacityMatrix [][]float64    `json:"capacity_matrix,omitempty"`
	Algorithm      string         `json:"algorithm,omitempty"` // "karger_stein" (default) or "karger"
	Trials         int            `json:"trials,omitempty"`
	Seed           uint64         `json:"seed,omitempty"`
}

// MinCutResult summarizes the discovered global minimum cut, high-probability amplification
// statistics, and deterministic Stoer-Wagner / cut-capacity cross-verification certificates.
type MinCutResult struct {
	NumVertices                    int       `json:"num_vertices"`
	Algorithm                      string    `json:"algorithm"`
	TrialsExecuted                 int       `json:"trials_executed"`
	RecursiveBranchesCount         int       `json:"recursive_branches_count"`
	ContractionStepsCount          int       `json:"contraction_steps_count"`
	MinCutWeight                   float64   `json:"min_cut_weight"`
	DeterministicStoerWagnerWeight float64   `json:"deterministic_stoer_wagner_weight"`
	MinVertexWeightedDegree        float64   `json:"min_vertex_weighted_degree"`
	SideA                          []int     `json:"side_a"`
	SideB                          []int     `json:"side_b"`
	TrialCutWeights                []float64 `json:"trial_cut_weights"`
	EmpiricalOptimalHitRate        float64   `json:"empirical_optimal_hit_rate"`
	TheoreticalSuccessLowerBound   float64   `json:"theoretical_success_lower_bound"`
	PartitionValidVerified         bool      `json:"partition_valid_verified"`
	CutCapacityExactVerified       bool      `json:"cut_capacity_exact_verified"`
	DegreeUpperBoundVerified       bool      `json:"degree_upper_bound_verified"`
	StoerWagnerMatchVerified       bool      `json:"stoer_wagner_match_verified"`
}

type splitMixRNG struct {
	state uint64
}

func newRNG(seed uint64) *splitMixRNG {
	if seed == 0 {
		seed = 0x20261110b33cafe1
	}
	return &splitMixRNG{state: seed}
}

func (r *splitMixRNG) nextFloat64() float64 {
	r.state += 0x9e3779b97f4a7c15
	z := r.state
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	z = z ^ (z >> 31)
	return float64(z>>11) / float64(uint64(1)<<53)
}

func (r *splitMixRNG) nextIntn(n int) int {
	if n <= 1 {
		return 0
	}
	r.state += 0x9e3779b97f4a7c15
	z := r.state
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	z = z ^ (z >> 31)
	return int(z % uint64(n))
}

type contractionState struct {
	active  []int
	members [][]int
	adj     [][]float64
	deg     []float64
}

func newContractionState(capMat [][]float64) *contractionState {
	n := len(capMat)
	active := make([]int, n)
	members := make([][]int, n)
	adj := make([][]float64, n)
	deg := make([]float64, n)
	for i := 0; i < n; i++ {
		active[i] = i
		members[i] = []int{i}
		adj[i] = make([]float64, n)
		copy(adj[i], capMat[i])
		adj[i][i] = 0
		var sum float64
		for j := 0; j < n; j++ {
			if i != j {
				sum += adj[i][j]
			}
		}
		deg[i] = sum
	}
	return &contractionState{
		active:  active,
		members: members,
		adj:     adj,
		deg:     deg,
	}
}

func (s *contractionState) clone() *contractionState {
	n := len(s.adj)
	active := make([]int, len(s.active))
	copy(active, s.active)
	members := make([][]int, n)
	for _, u := range s.active {
		cp := make([]int, len(s.members[u]))
		copy(cp, s.members[u])
		members[u] = cp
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
	return &contractionState{
		active:  active,
		members: members,
		adj:     adj,
		deg:     deg,
	}
}

// contractToK contracts random edges proportional to edge capacity until at most targetK supernodes remain.
func contractToK(s *contractionState, targetK int, rng *splitMixRNG, stepsCounter *int) {
	if targetK < 2 {
		targetK = 2
	}
	for len(s.active) > targetK {
		var totalDoubleWeight float64
		for _, u := range s.active {
			totalDoubleWeight += s.deg[u]
		}
		var uIdx, vIdx int
		if totalDoubleWeight <= 1e-15 {
			// Remaining supernodes have zero edges; merge two distinct active supernodes uniformly
			uIdx = rng.nextIntn(len(s.active))
			vIdx = (uIdx + 1 + rng.nextIntn(len(s.active)-1)) % len(s.active)
		} else {
			pickU := rng.nextFloat64() * totalDoubleWeight
			uIdx = len(s.active) - 1
			for idx, u := range s.active {
				pickU -= s.deg[u]
				if pickU <= 0 {
					uIdx = idx
					break
				}
			}
			u := s.active[uIdx]
			pickV := rng.nextFloat64() * s.deg[u]
			vIdx = -1
			for idx, v := range s.active {
				if idx == uIdx || s.adj[u][v] <= 0 {
					continue
				}
				pickV -= s.adj[u][v]
				if pickV <= 0 {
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

		// Remove v from active list by swap-delete
		last := len(s.active) - 1
		s.active[vIdx] = s.active[last]
		s.active = s.active[:last]

		// Eliminate self-loop weight w(u, v) and merge v's incident capacities into u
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
		*stepsCounter++
	}
}

// exactSupergraphMinCut evaluates the exact minimum cut on a small base-case supergraph (|active| <= 6).
func exactSupergraphMinCut(s *contractionState) (float64, []int) {
	k := len(s.active)
	if k <= 2 {
		u := s.active[0]
		v := s.active[1]
		side := append([]int(nil), s.members[u]...)
		return s.adj[u][v], side
	}
	bestW := math.Inf(1)
	var bestSide []int
	limit := (1 << (k - 1)) - 1
	for mask := 1; mask <= limit; mask++ {
		var w float64
		for i := 0; i < k; i++ {
			inI := (mask & (1 << i)) != 0
			ui := s.active[i]
			for j := i + 1; j < k; j++ {
				inJ := (mask & (1 << j)) != 0
				if inI != inJ {
					w += s.adj[ui][s.active[j]]
				}
			}
		}
		if w < bestW {
			bestW = w
			bestSide = bestSide[:0]
			for i := 0; i < k; i++ {
				if (mask & (1 << i)) != 0 {
					bestSide = append(bestSide, s.members[s.active[i]]...)
				}
			}
		}
	}
	return bestW, bestSide
}

// kargerSteinTree executes a single recursive Karger-Stein contraction tree.
func kargerSteinTree(s *contractionState, rng *splitMixRNG, branchesCounter, stepsCounter *int) (float64, []int) {
	n := len(s.active)
	if n <= 6 {
		return exactSupergraphMinCut(s)
	}
	t := int(math.Ceil(1.0 + float64(n)/math.Sqrt2))
	if t >= n {
		t = n - 1
	}

	*branchesCounter += 2
	left := s.clone()
	contractToK(left, t, rng, stepsCounter)
	w1, side1 := kargerSteinTree(left, rng, branchesCounter, stepsCounter)

	right := s.clone()
	contractToK(right, t, rng, stepsCounter)
	w2, side2 := kargerSteinTree(right, rng, branchesCounter, stepsCounter)

	if w1 <= w2 {
		return w1, side1
	}
	return w2, side2
}

// deterministicStoerWagner computes the exact O(V^3) global minimum cut via Maximum Adjacency Search.
func deterministicStoerWagner(capMat [][]float64) (float64, []int) {
	n := len(capMat)
	work := make([][]float64, n)
	active := make([]bool, n)
	superSet := make([][]int, n)
	for i := 0; i < n; i++ {
		work[i] = make([]float64, n)
		copy(work[i], capMat[i])
		work[i][i] = 0
		active[i] = true
		superSet[i] = []int{i}
	}

	bestWeight := math.Inf(1)
	var bestSide []int

	for phase := 1; phase <= n-1; phase++ {
		activeCount := n - phase + 1
		inA := make([]bool, n)
		conn := make([]float64, n)
		order := make([]int, 0, activeCount)

		for step := 0; step < activeCount; step++ {
			bestNode := -1
			bestConn := -1.0
			for v := 0; v < n; v++ {
				if active[v] && !inA[v] && conn[v] > bestConn {
					bestConn = conn[v]
					bestNode = v
				}
			}
			inA[bestNode] = true
			order = append(order, bestNode)
			for v := 0; v < n; v++ {
				if active[v] && !inA[v] {
					conn[v] += work[bestNode][v]
				}
			}
		}

		s := order[len(order)-2]
		t := order[len(order)-1]
		if conn[t] < bestWeight {
			bestWeight = conn[t]
			bestSide = append([]int(nil), superSet[t]...)
		}

		active[t] = false
		superSet[s] = append(superSet[s], superSet[t]...)
		for v := 0; v < n; v++ {
			if active[v] && v != s {
				work[s][v] += work[t][v]
				work[v][s] = work[s][v]
			}
		}
	}

	sort.Ints(bestSide)
	return bestWeight, bestSide
}

// ComputeGlobalMinCut executes Karger-Stein O(N^2 log^3 N) recursive contraction (or basic Karger
// contraction) with high-probability amplification and cross-verifies against Stoer-Wagner MAS.
func ComputeGlobalMinCut(req MinCutRequest) (MinCutResult, error) {
	n := req.NumVertices
	if n == 0 && len(req.CapacityMatrix) > 0 {
		n = len(req.CapacityMatrix)
	}
	if n < 2 {
		return MinCutResult{}, fmt.Errorf("karger: at least 2 vertices required (got %d)", n)
	}

	alg := req.Algorithm
	if alg == "" {
		alg = "karger_stein"
	}
	if alg != "karger_stein" && alg != "karger" {
		return MinCutResult{}, fmt.Errorf("karger: unsupported algorithm %q (expected \"karger_stein\" or \"karger\")", alg)
	}

	capMat := make([][]float64, n)
	for i := range capMat {
		capMat[i] = make([]float64, n)
	}

	if len(req.CapacityMatrix) > 0 {
		if len(req.CapacityMatrix) != n {
			return MinCutResult{}, fmt.Errorf("karger: capacity_matrix row count %d does not match num_vertices %d", len(req.CapacityMatrix), n)
		}
		for i := 0; i < n; i++ {
			if len(req.CapacityMatrix[i]) != n {
				return MinCutResult{}, fmt.Errorf("karger: ragged capacity_matrix at row %d", i)
			}
			for j := 0; j < n; j++ {
				val := req.CapacityMatrix[i][j]
				if math.IsNaN(val) || math.IsInf(val, 0) || val < 0 {
					return MinCutResult{}, fmt.Errorf("karger: invalid capacity_matrix[%d][%d]=%v", i, j, val)
				}
				if i != j && val > 0 {
					// Symmetrize undirected capacity if asymmetric matrix is supplied
					capMat[i][j] += 0.5 * val
					capMat[j][i] += 0.5 * val
				}
			}
		}
	}

	for idx, e := range req.Edges {
		if e.U < 0 || e.U >= n || e.V < 0 || e.V >= n {
			return MinCutResult{}, fmt.Errorf("karger: edge %d (%d, %d) out of bounds [0, %d)", idx, e.U, e.V, n)
		}
		if math.IsNaN(e.Weight) || math.IsInf(e.Weight, 0) || e.Weight < 0 {
			return MinCutResult{}, fmt.Errorf("karger: invalid weight %v on edge %d", e.Weight, idx)
		}
		if e.U != e.V && e.Weight > 0 {
			capMat[e.U][e.V] += e.Weight
			capMat[e.V][e.U] += e.Weight
		}
	}

	minDeg := math.Inf(1)
	for i := 0; i < n; i++ {
		var d float64
		for j := 0; j < n; j++ {
			if i != j {
				d += capMat[i][j]
			}
		}
		if d < minDeg {
			minDeg = d
		}
	}

	trials := req.Trials
	if trials <= 0 {
		logN := math.Max(1.0, math.Log(float64(n)))
		if alg == "karger_stein" {
			trials = int(math.Ceil(2.0 * logN * logN))
			if trials < 8 {
				trials = 8
			}
		} else {
			trials = int(math.Ceil(float64(n*(n-1))/2.0 * logN))
			if trials < 16 {
				trials = 16
			}
			if trials > 512 {
				trials = 512
			}
		}
	}

	rng := newRNG(req.Seed)
	baseState := newContractionState(capMat)

	bestWeight := math.Inf(1)
	var bestSide []int
	trialWeights := make([]float64, trials)
	totalBranches := 0
	totalSteps := 0

	for tr := 0; tr < trials; tr++ {
		var w float64
		var side []int
		if alg == "karger_stein" {
			totalBranches++
			w, side = kargerSteinTree(baseState.clone(), rng, &totalBranches, &totalSteps)
		} else {
			st := baseState.clone()
			contractToK(st, 2, rng, &totalSteps)
			u, v := st.active[0], st.active[1]
			w = st.adj[u][v]
			side = append([]int(nil), st.members[u]...)
		}
		trialWeights[tr] = w
		if w < bestWeight-1e-12 {
			bestWeight = w
			bestSide = append([]int(nil), side...)
		}
	}

	// Canonicalize partition so vertex 0 (or smaller side/lexicographic tie-break) is deterministic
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

	// Recompute exact cut capacity directly over original capacity matrix
	inA := make([]bool, n)
	for _, u := range sideA {
		inA[u] = true
	}
	var directCutCap float64
	for u := 0; u < n; u++ {
		if !inA[u] {
			continue
		}
		for v := 0; v < n; v++ {
			if !inA[v] {
				directCutCap += capMat[u][v]
			}
		}
	}

	swWeight, _ := deterministicStoerWagner(capMat)

	optimalHits := 0
	for _, tw := range trialWeights {
		if math.Abs(tw-swWeight) <= 1e-9 {
			optimalHits++
		}
	}
	hitRate := float64(optimalHits) / float64(trials)

	var singleSuccessLower float64
	if alg == "karger_stein" {
		if n <= 6 {
			singleSuccessLower = 1.0
		} else {
			singleSuccessLower = 1.0 / (math.Log2(float64(n)) + 1.0)
		}
	} else {
		singleSuccessLower = 2.0 / float64(n*(n-1))
	}
	ampBound := 1.0 - math.Pow(1.0-singleSuccessLower, float64(trials))

	partitionValid := len(sideA) > 0 && len(sideB) > 0 && len(sideA)+len(sideB) == n
	cutExact := math.Abs(directCutCap-bestWeight) <= 1e-9
	degBound := bestWeight <= minDeg+1e-9
	swMatch := math.Abs(bestWeight-swWeight) <= 1e-9

	return MinCutResult{
		NumVertices:                    n,
		Algorithm:                      alg,
		TrialsExecuted:                 trials,
		RecursiveBranchesCount:         totalBranches,
		ContractionStepsCount:          totalSteps,
		MinCutWeight:                   bestWeight,
		DeterministicStoerWagnerWeight: swWeight,
		MinVertexWeightedDegree:        minDeg,
		SideA:                          sideA,
		SideB:                          sideB,
		TrialCutWeights:                trialWeights,
		EmpiricalOptimalHitRate:        hitRate,
		TheoreticalSuccessLowerBound:   ampBound,
		PartitionValidVerified:         partitionValid,
		CutCapacityExactVerified:       cutExact,
		DegreeUpperBoundVerified:       degBound,
		StoerWagnerMatchVerified:       swMatch,
	}, nil
}

// BuildBarbellBridgeBenchmark constructs a canonical 10-vertex weighted barbell graph consisting of
// two dense 5-cliques (intra-cluster weight 10.0, minimum weighted degree >= 40.5) joined by three
// cross-cluster bridge edges of total global minimum cut capacity 3.0.
func BuildBarbellBridgeBenchmark() (int, []WeightedEdge) {
	var edges []WeightedEdge
	for u := 0; u < 5; u++ {
		for v := u + 1; v < 5; v++ {
			edges = append(edges, WeightedEdge{U: u, V: v, Weight: 10.0})
		}
	}
	for u := 5; u < 10; u++ {
		for v := u + 1; v < 10; v++ {
			edges = append(edges, WeightedEdge{U: u, V: v, Weight: 10.0})
		}
	}
	// Three asymmetric bridge edges across the cut ({0..4}, {5..9}) summing to 3.0
	edges = append(edges,
		WeightedEdge{U: 2, V: 5, Weight: 1.25},
		WeightedEdge{U: 4, V: 7, Weight: 1.00},
		WeightedEdge{U: 1, V: 9, Weight: 0.75},
	)
	return 10, edges
}
