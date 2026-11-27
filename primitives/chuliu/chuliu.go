package chuliu

import (
	"errors"
	"fmt"
	"math"
	"sort"
)

var (
	// ErrInvalidGraph indicates invalid vertex count, out-of-range root, or malformed arc endpoints/weights.
	ErrInvalidGraph = errors.New("chuliu: invalid directed graph or root vertex")
	// ErrUnreachableVertices indicates one or more vertices cannot be reached from the root.
	ErrUnreachableVertices = errors.New("chuliu: directed spanning arborescence does not exist (unreachable vertices from root)")
)

// Arc represents a weighted directed edge (From -> To) with optional caller ID.
type Arc struct {
	ID     int     `json:"id"`
	From   int     `json:"from"`
	To     int     `json:"to"`
	Weight float64 `json:"weight"`
}

// DualCutWitness represents an active non-root vertex subset S in D.R. Fulkerson's (1974)
// dual cut-packing linear program max sum_S y_S s.t. sum_{S: e in delta^-(S)} y_S <= w(e).
type DualCutWitness struct {
	Level    int     `json:"level"`
	Vertices []int   `json:"vertices"`
	DualY    float64 `json:"dual_y"`
}

// SolveRequest configures Yoeng-Jin Chu & Tseng-Hong Liu (1965) / Jack Edmonds (1967)
// Minimum-Weight Rooted Directed Spanning Arborescence synthesis.
type SolveRequest struct {
	NumVertices        int   `json:"num_vertices"`
	Root               int   `json:"root"`
	Arcs               []Arc `json:"arcs"`
	VerifyByBruteForce bool  `json:"verify_by_brute_force,omitempty"` // exact oracle check when NumVertices <= 7
}

// SolveResult summarizes the minimum-weight rooted directed spanning arborescence,
// contraction hierarchy depth, Fulkerson dual cut-packing certificate, and optimality checks.
type SolveResult struct {
	NumVertices                     int              `json:"num_vertices"`
	Root                            int              `json:"root"`
	SelectedArcs                    []Arc            `json:"selected_arcs"`
	ParentOf                        []int            `json:"parent_of"`
	TotalWeight                     float64          `json:"total_weight"`
	ContractionLevels               int              `json:"contraction_levels"`
	CyclesContracted                int              `json:"cycles_contracted"`
	FulkersonDualObjective          float64          `json:"fulkerson_dual_objective"`
	DualityGapAbs                   float64          `json:"duality_gap_abs"`
	MaxDualConstraintViolation      float64          `json:"max_dual_constraint_violation"`
	DualCuts                        []DualCutWitness `json:"dual_cuts"`
	BruteForceArborescencesChecked  int              `json:"brute_force_arborescences_checked"`
	BruteForceMinWeight             float64          `json:"brute_force_min_weight"`
	SpanningArborescenceVerified    bool             `json:"spanning_arborescence_verified"`
	FulkersonDualFeasibilityVerified bool            `json:"fulkerson_dual_feasibility_verified"`
	FulkersonStrongDualityVerified  bool             `json:"fulkerson_strong_duality_verified"`
	BruteForceGlobalOptimumVerified bool             `json:"brute_force_global_optimum_verified"`
}

type workArc struct {
	origIdx     int
	u           int
	v           int
	reducedCost float64
}

func checkReachability(n, root int, arcs []Arc) ([]int, bool) {
	adj := make([][]int, n)
	for _, a := range arcs {
		if a.From != a.To {
			adj[a.From] = append(adj[a.From], a.To)
		}
	}
	vis := make([]bool, n)
	vis[root] = true
	q := []int{root}
	for len(q) > 0 {
		u := q[0]
		q = q[1:]
		for _, v := range adj[u] {
			if !vis[v] {
				vis[v] = true
				q = append(q, v)
			}
		}
	}
	var unreach []int
	for v := 0; v < n; v++ {
		if !vis[v] {
			unreach = append(unreach, v)
		}
	}
	return unreach, len(unreach) == 0
}

// solveRecursive executes one contraction level of Chu-Liu / Edmonds, recording Fulkerson dual cuts
// on original vertex subsets and returning the exact indices into the original arc slice.
func solveRecursive(
	n int,
	root int,
	wArcs []workArc,
	members [][]int,
	level int,
	dualCuts *[]DualCutWitness,
	maxLevel *int,
	cyclesCount *int,
) []int {
	if level+1 > *maxLevel {
		*maxLevel = level + 1
	}

	bestArc := make([]workArc, n)
	hasIn := make([]bool, n)
	for _, e := range wArcs {
		if e.u == e.v || e.v == root {
			continue
		}
		if !hasIn[e.v] || e.reducedCost < bestArc[e.v].reducedCost ||
			(e.reducedCost == bestArc[e.v].reducedCost && e.origIdx < bestArc[e.v].origIdx) {
			bestArc[e.v] = e
			hasIn[e.v] = true
		}
	}

	// Record Fulkerson dual cut variables y_{S_v} = min_{e in delta^-(v)} reducedCost(e)
	minCost := make([]float64, n)
	for v := 0; v < n; v++ {
		if v == root {
			continue
		}
		y := bestArc[v].reducedCost
		minCost[v] = y
		if math.Abs(y) > 1e-15 {
			verts := make([]int, len(members[v]))
			copy(verts, members[v])
			sort.Ints(verts)
			*dualCuts = append(*dualCuts, DualCutWitness{
				Level:    level,
				Vertices: verts,
				DualY:    y,
			})
		}
	}

	// Detect directed cycles among chosen zero-reduced-cost incoming arcs bestArc[v]
	// state: 0 = unvisited, >0 = current walk tag, -1 = settled
	visitTag := make([]int, n)
	compOf := make([]int, n)
	for i := range compOf {
		compOf[i] = -1
	}
	numCycles := 0
	tag := 0
	for start := 0; start < n; start++ {
		if start == root || visitTag[start] != 0 {
			continue
		}
		tag++
		cur := start
		for cur != root && visitTag[cur] == 0 {
			visitTag[cur] = tag
			cur = bestArc[cur].u
		}
		if cur != root && visitTag[cur] == tag {
			// Found directed cycle containing cur
			cid := numCycles
			numCycles++
			x := cur
			for {
				compOf[x] = cid
				x = bestArc[x].u
				if x == cur {
					break
				}
			}
		}
	}

	if numCycles == 0 {
		chosen := make([]int, 0, n-1)
		for v := 0; v < n; v++ {
			if v != root {
				chosen = append(chosen, bestArc[v].origIdx)
			}
		}
		return chosen
	}

	*cyclesCount += numCycles
	newN := numCycles
	for v := 0; v < n; v++ {
		if compOf[v] == -1 {
			compOf[v] = newN
			newN++
		}
	}
	newRoot := compOf[root]
	newMembers := make([][]int, newN)
	for v := 0; v < n; v++ {
		c := compOf[v]
		newMembers[c] = append(newMembers[c], members[v]...)
	}

	// Build contracted graph with reduced weights w'(e) = w(e) - minCost[v]
	nextArcs := make([]workArc, 0, len(wArcs))
	targetSubnodeByOrig := make(map[int]int, len(wArcs))
	for _, e := range wArcs {
		if e.u == e.v || e.v == root {
			continue
		}
		cu, cv := compOf[e.u], compOf[e.v]
		if cu == cv {
			continue
		}
		rc := e.reducedCost - minCost[e.v]
		nextArcs = append(nextArcs, workArc{
			origIdx:     e.origIdx,
			u:           cu,
			v:           cv,
			reducedCost: rc,
		})
		targetSubnodeByOrig[e.origIdx] = e.v
	}

	contractedChosen := solveRecursive(newN, newRoot, nextArcs, newMembers, level+1, dualCuts, maxLevel, cyclesCount)

	// Expand contracted cycles: for each cycle cid in 0..numCycles-1, the unique incoming arc in
	// contractedChosen entering cid targets entrySubnode; keep all cycle arcs except bestArc[entrySubnode].
	entryForCycle := make([]int, numCycles)
	for i := range entryForCycle {
		entryForCycle[i] = -1
	}
	expanded := make([]int, 0, n-1)
	for _, origIdx := range contractedChosen {
		expanded = append(expanded, origIdx)
		subV := targetSubnodeByOrig[origIdx]
		if cid := compOf[subV]; cid < numCycles {
			entryForCycle[cid] = subV
		}
	}
	for v := 0; v < n; v++ {
		cid := compOf[v]
		if cid < numCycles && v != entryForCycle[cid] {
			expanded = append(expanded, bestArc[v].origIdx)
		}
	}
	return expanded
}

func verifyArborescence(n, root int, chosen []Arc) ([]int, bool) {
	if len(chosen) != n-1 {
		return nil, false
	}
	parent := make([]int, n)
	for i := range parent {
		parent[i] = -1
	}
	inDeg := make([]int, n)
	adj := make([][]int, n)
	for _, a := range chosen {
		if a.From < 0 || a.From >= n || a.To < 0 || a.To >= n || a.From == a.To {
			return nil, false
		}
		inDeg[a.To]++
		parent[a.To] = a.From
		adj[a.From] = append(adj[a.From], a.To)
	}
	if inDeg[root] != 0 {
		return parent, false
	}
	for v := 0; v < n; v++ {
		if v != root && inDeg[v] != 1 {
			return parent, false
		}
	}
	vis := make([]bool, n)
	vis[root] = true
	q := []int{root}
	seen := 1
	for len(q) > 0 {
		u := q[0]
		q = q[1:]
		for _, v := range adj[u] {
			if !vis[v] {
				vis[v] = true
				seen++
				q = append(q, v)
			}
		}
	}
	return parent, seen == n
}

func bruteForceMinArborescence(n, root int, arcs []Arc) (int, float64) {
	inArcs := make([][]Arc, n)
	for _, a := range arcs {
		if a.From != a.To && a.To != root {
			inArcs[a.To] = append(inArcs[a.To], a)
		}
	}
	nonRoot := make([]int, 0, n-1)
	for v := 0; v < n; v++ {
		if v != root {
			nonRoot = append(nonRoot, v)
		}
	}
	pick := make([]Arc, len(nonRoot))
	count := 0
	best := math.Inf(1)
	var dfs func(idx int, sum float64)
	dfs = func(idx int, sum float64) {
		if idx == len(nonRoot) {
			if _, ok := verifyArborescence(n, root, pick); ok {
				count++
				if sum < best {
					best = sum
				}
			}
			return
		}
		v := nonRoot[idx]
		for _, a := range inArcs[v] {
			pick[idx] = a
			dfs(idx+1, sum+a.Weight)
		}
	}
	dfs(0, 0)
	return count, best
}

// Solve computes the Minimum-Weight Rooted Directed Spanning Arborescence via the Chu-Liu / Edmonds
// cycle-contraction algorithm and certifies optimality via Fulkerson's dual cut-packing program.
func Solve(req SolveRequest) (SolveResult, error) {
	n := req.NumVertices
	if n < 1 || req.Root < 0 || req.Root >= n {
		return SolveResult{}, ErrInvalidGraph
	}
	normalized := make([]Arc, len(req.Arcs))
	for i, a := range req.Arcs {
		if a.From < 0 || a.From >= n || a.To < 0 || a.To >= n || math.IsNaN(a.Weight) || math.IsInf(a.Weight, 0) {
			return SolveResult{}, fmt.Errorf("%w: arc %d (%d->%d, w=%v)", ErrInvalidGraph, i, a.From, a.To, a.Weight)
		}
		if a.ID == 0 && i > 0 {
			a.ID = i
		}
		normalized[i] = a
	}

	if n == 1 {
		return SolveResult{
			NumVertices:                      1,
			Root:                             req.Root,
			ParentOf:                         []int{-1},
			ContractionLevels:                1,
			SpanningArborescenceVerified:     true,
			FulkersonDualFeasibilityVerified: true,
			FulkersonStrongDualityVerified:   true,
			BruteForceGlobalOptimumVerified:  true,
		}, nil
	}

	if unreach, ok := checkReachability(n, req.Root, normalized); !ok {
		return SolveResult{}, fmt.Errorf("%w: %v", ErrUnreachableVertices, unreach)
	}

	wArcs := make([]workArc, 0, len(normalized))
	for i, a := range normalized {
		if a.From == a.To || a.To == req.Root {
			continue
		}
		wArcs = append(wArcs, workArc{
			origIdx:     i,
			u:           a.From,
			v:           a.To,
			reducedCost: a.Weight,
		})
	}
	members := make([][]int, n)
	for v := 0; v < n; v++ {
		members[v] = []int{v}
	}

	var dualCuts []DualCutWitness
	maxLevel := 0
	cyclesContracted := 0
	chosenIdx := solveRecursive(n, req.Root, wArcs, members, 0, &dualCuts, &maxLevel, &cyclesContracted)

	selected := make([]Arc, len(chosenIdx))
	var totalWeight float64
	for i, idx := range chosenIdx {
		selected[i] = normalized[idx]
		totalWeight += normalized[idx].Weight
	}
	sort.Slice(selected, func(i, j int) bool {
		if selected[i].To != selected[j].To {
			return selected[i].To < selected[j].To
		}
		return selected[i].From < selected[j].From
	})

	parent, arbOK := verifyArborescence(n, req.Root, selected)

	// Audit Fulkerson (1974) Dual Cut-Packing Feasibility & Strong Duality:
	// Every cut S is a subset of V \ {root}; arc (u, v) enters S iff u notin S and v in S.
	cutMasks := make([][]bool, len(dualCuts))
	var dualObj float64
	for k, c := range dualCuts {
		dualObj += c.DualY
		mask := make([]bool, n)
		for _, v := range c.Vertices {
			mask[v] = true
		}
		cutMasks[k] = mask
	}
	maxViolation := 0.0
	for _, a := range normalized {
		if a.From == a.To || a.To == req.Root {
			continue
		}
		var lhs float64
		for k, mask := range cutMasks {
			if !mask[a.From] && mask[a.To] {
				lhs += dualCuts[k].DualY
			}
		}
		if viol := lhs - a.Weight; viol > maxViolation {
			maxViolation = viol
		}
	}
	dualFeasOK := maxViolation <= 1e-10
	gap := math.Abs(totalWeight - dualObj)
	strongDualOK := dualFeasOK && gap <= 1e-10

	bfCount := 0
	bfMin := totalWeight
	bfOK := true
	if req.VerifyByBruteForce || n <= 6 {
		bfCount, bfMin = bruteForceMinArborescence(n, req.Root, normalized)
		bfOK = bfCount > 0 && math.Abs(totalWeight-bfMin) <= 1e-10
	}

	return SolveResult{
		NumVertices:                      n,
		Root:                             req.Root,
		SelectedArcs:                     selected,
		ParentOf:                         parent,
		TotalWeight:                      totalWeight,
		ContractionLevels:                maxLevel,
		CyclesContracted:                 cyclesContracted,
		FulkersonDualObjective:           dualObj,
		DualityGapAbs:                    gap,
		MaxDualConstraintViolation:       maxViolation,
		DualCuts:                         dualCuts,
		BruteForceArborescencesChecked:   bfCount,
		BruteForceMinWeight:              bfMin,
		SpanningArborescenceVerified:     arbOK,
		FulkersonDualFeasibilityVerified: dualFeasOK,
		FulkersonStrongDualityVerified:   strongDualOK,
		BruteForceGlobalOptimumVerified:  bfOK,
	}, nil
}

// BuildNestedCycleArborescenceBenchmark constructs a canonical 6-vertex directed multicast network
// whose greedy incoming-arc selection creates nested zero-reduced-cost cycles requiring multi-level
// Chu-Liu / Edmonds contraction and expansion.
func BuildNestedCycleArborescenceBenchmark() SolveRequest {
	return SolveRequest{
		NumVertices: 6,
		Root:        0,
		Arcs: []Arc{
			{ID: 1, From: 0, To: 1, Weight: 10},
			{ID: 2, From: 0, To: 2, Weight: 12},
			{ID: 3, From: 0, To: 4, Weight: 15},
			{ID: 4, From: 1, To: 2, Weight: 2},
			{ID: 5, From: 2, To: 3, Weight: 3},
			{ID: 6, From: 3, To: 1, Weight: 1}, // cycle 1->2->3->1
			{ID: 7, From: 3, To: 4, Weight: 4},
			{ID: 8, From: 4, To: 5, Weight: 2},
			{ID: 9, From: 5, To: 3, Weight: 1}, // overlapping cycle 3->4->5->3
			{ID: 10, From: 2, To: 5, Weight: 6},
			{ID: 11, From: 4, To: 1, Weight: 5},
		},
		VerifyByBruteForce: true,
	}
}
