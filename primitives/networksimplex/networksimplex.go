package networksimplex

import (
	"errors"
	"fmt"
)

var (
	ErrInvalidNetwork    = errors.New("networksimplex: invalid vertex count or unbalanced node supplies")
	ErrInvalidArcBounds  = errors.New("networksimplex: arc has out-of-range endpoint or lower > upper")
	ErrInfeasibleNetwork = errors.New("networksimplex: network has no feasible flow satisfying supplies and bounds")
)

// Arc specifies a directed capacitated arc u -> v with lower bound, upper bound, and signed unit cost.
type Arc struct {
	ID    int    `json:"id"`
	From  int    `json:"from"`
	To    int    `json:"to"`
	Lower int64  `json:"lower,omitempty"`
	Upper int64  `json:"upper"`
	Cost  int64  `json:"cost"`
	Label string `json:"label,omitempty"`
}

// CirculationRequest configures a minimum-cost network flow / circulation problem.
// Either Supplies (len == NumVertices, sum == 0) OR Source/Sink/Demand may be supplied.
type CirculationRequest struct {
	NumVertices int     `json:"num_vertices"`
	Supplies    []int64 `json:"supplies,omitempty"` // >0 supply, <0 demand, sum == 0
	Source      int     `json:"source,omitempty"`
	Sink        int     `json:"sink,omitempty"`
	Demand      int64   `json:"demand,omitempty"`
	Arcs        []Arc   `json:"arcs"`
	BlockSize   int     `json:"block_size,omitempty"`
}

// ArcSolution reports the optimal primal flow, basis status, and reduced cost on one arc.
type ArcSolution struct {
	ID          int    `json:"id"`
	From        int    `json:"from"`
	To          int    `json:"to"`
	Lower       int64  `json:"lower"`
	Upper       int64  `json:"upper"`
	Flow        int64  `json:"flow"`
	Cost        int64  `json:"cost"`
	ReducedCost int64  `json:"reduced_cost"`
	BasisState  string `json:"basis_state"` // "basic", "lower", "upper"
}

// CirculationResult summarizes a Strongly-Feasible Spanning-Tree Network Simplex solve and LP duality certificates.
type CirculationResult struct {
	NumVertices                    int           `json:"num_vertices"`
	NumArcs                        int           `json:"num_arcs"`
	Feasible                       bool          `json:"feasible"`
	Pivots                         int           `json:"pivots"`
	DegeneratePivots               int           `json:"degenerate_pivots"`
	PrimalMinCost                  int64         `json:"primal_min_cost"`
	DualMaxObjective               int64         `json:"dual_max_objective"`
	Potentials                     []int64       `json:"potentials,omitempty"`
	ArcSolutions                   []ArcSolution `json:"arc_solutions,omitempty"`
	FlowConservationVerified       bool          `json:"flow_conservation_verified"`
	SpanningTreeBasisVerified      bool          `json:"spanning_tree_basis_verified"`
	ComplementarySlacknessVerified bool          `json:"complementary_slackness_verified"`
	StrongDualityZeroGapVerified   bool          `json:"strong_duality_zero_gap_verified"`
}

const (
	stateLower = 0
	stateUpper = 1
	stateBasic = 2
)

type simplexArc struct {
	from  int
	to    int
	cap   int64
	flow  int64
	cost  int64
	state int
	artif bool
}

func abs64(x int64) int64 {
	if x < 0 {
		return -x
	}
	return x
}

// Solve computes an exact minimum-cost flow/circulation using Cunningham's Strongly-Feasible
// Spanning-Tree Network Simplex algorithm with block-search pricing and exact primal-dual verification.
func Solve(req CirculationRequest) (CirculationResult, error) {
	n := req.NumVertices
	if n < 1 {
		return CirculationResult{}, ErrInvalidNetwork
	}
	supplies := make([]int64, n)
	if len(req.Supplies) > 0 {
		if len(req.Supplies) != n {
			return CirculationResult{}, ErrInvalidNetwork
		}
		var sum int64
		for i, b := range req.Supplies {
			supplies[i] = b
			sum += b
		}
		if sum != 0 {
			return CirculationResult{}, fmt.Errorf("%w: total supply sum=%d != 0", ErrInvalidNetwork, sum)
		}
	} else if req.Demand != 0 {
		if req.Source < 0 || req.Source >= n || req.Sink < 0 || req.Sink >= n || req.Source == req.Sink {
			return CirculationResult{}, ErrInvalidNetwork
		}
		supplies[req.Source] = req.Demand
		supplies[req.Sink] = -req.Demand
	}

	m := len(req.Arcs)
	shiftedB := make([]int64, n+1) // node n is the artificial Cunningham root
	copy(shiftedB, supplies)

	var baseCost int64
	var maxAbsCost int64
	var sumCap int64
	sArcs := make([]simplexArc, m+n)

	seenExt := make(map[int]bool, m)
	autoID := false
	for i, a := range req.Arcs {
		if a.From < 0 || a.From >= n || a.To < 0 || a.To >= n || a.Lower > a.Upper {
			return CirculationResult{}, fmt.Errorf("%w: arc %d (%d -> %d, [%d, %d])", ErrInvalidArcBounds, i, a.From, a.To, a.Lower, a.Upper)
		}
		if seenExt[a.ID] {
			autoID = true
		}
		seenExt[a.ID] = true
		capShift := a.Upper - a.Lower
		sArcs[i] = simplexArc{
			from:  a.From,
			to:    a.To,
			cap:   capShift,
			flow:  0,
			cost:  a.Cost,
			state: stateLower,
			artif: false,
		}
		shiftedB[a.From] -= a.Lower
		shiftedB[a.To] += a.Lower
		baseCost += a.Cost * a.Lower
		if abs64(a.Cost) > maxAbsCost {
			maxAbsCost = abs64(a.Cost)
		}
		sumCap += capShift
	}

	var sumB int64
	for v := 0; v < n; v++ {
		sumB += abs64(shiftedB[v])
	}
	infCap := sumCap + sumB + 1
	bigM := int64(n+1)*maxAbsCost + 1

	root := n
	for v := 0; v < n; v++ {
		idx := m + v
		if shiftedB[v] >= 0 {
			// Upward artificial arc v -> root: flow = shiftedB[v] >= 0, cap = infCap > flow (strongly feasible!).
			sArcs[idx] = simplexArc{
				from:  v,
				to:    root,
				cap:   infCap,
				flow:  shiftedB[v],
				cost:  bigM,
				state: stateBasic,
				artif: true,
			}
		} else {
			// Downward artificial arc root -> v: flow = -shiftedB[v] > 0 (strictly positive -> strongly feasible!).
			sArcs[idx] = simplexArc{
				from:  root,
				to:    v,
				cap:   infCap,
				flow:  -shiftedB[v],
				cost:  bigM,
				state: stateBasic,
				artif: true,
			}
		}
	}

	totalNodes := n + 1
	treeAdj := make([][]int, totalNodes)
	rebuildAdjacency := func() {
		for i := range treeAdj {
			treeAdj[i] = treeAdj[i][:0]
		}
		for eid := range sArcs {
			if sArcs[eid].state == stateBasic {
				u, v := sArcs[eid].from, sArcs[eid].to
				treeAdj[u] = append(treeAdj[u], eid)
				if u != v {
					treeAdj[v] = append(treeAdj[v], eid)
				}
			}
		}
	}

	parent := make([]int, totalNodes)
	parentArc := make([]int, totalNodes)
	depth := make([]int, totalNodes)
	pi := make([]int64, totalNodes)

	// Recomputes rooted tree structure (parent, parentArc, depth) and node potentials pi from root
	// where every tree arc (u -> v) satisfies c_{uv} + pi[u] - pi[v] == 0.
	recomputeTreeAndPotentials := func() bool {
		rebuildAdjacency()
		for i := 0; i < totalNodes; i++ {
			parent[i] = -1
			parentArc[i] = -1
			depth[i] = 0
			pi[i] = 0
		}
		vis := make([]bool, totalNodes)
		queue := make([]int, 0, totalNodes)
		vis[root] = true
		queue = append(queue, root)
		for head := 0; head < len(queue); head++ {
			u := queue[head]
			for _, eid := range treeAdj[u] {
				e := sArcs[eid]
				var nb int
				if e.from == u {
					nb = e.to
				} else {
					nb = e.from
				}
				if vis[nb] {
					continue
				}
				vis[nb] = true
				parent[nb] = u
				parentArc[nb] = eid
				depth[nb] = depth[u] + 1
				if e.from == u {
					// u -> nb: c + pi[u] - pi[nb] = 0 => pi[nb] = pi[u] + c
					pi[nb] = pi[u] + e.cost
				} else {
					// nb -> u: c + pi[nb] - pi[u] = 0 => pi[nb] = pi[u] - c
					pi[nb] = pi[u] - e.cost
				}
				queue = append(queue, nb)
			}
		}
		return len(queue) == totalNodes
	}

	treeOK := recomputeTreeAndPotentials()

	blockSize := req.BlockSize
	if blockSize <= 0 {
		blockSize = 64
		if m > 0 && blockSize > m {
			blockSize = m
		}
		if blockSize < 1 {
			blockSize = 1
		}
	}

	totalCandidates := len(sArcs)
	scanCursor := 0
	pivots := 0
	degPivots := 0

	reducedCost := func(eid int) int64 {
		e := sArcs[eid]
		return e.cost + pi[e.from] - pi[e.to]
	}

	selectEnteringArc := func() int {
		bestEid := -1
		var bestViolation int64
		scanned := 0
		for scanned < totalCandidates {
			chunk := blockSize
			if totalCandidates-scanned < chunk {
				chunk = totalCandidates - scanned
			}
			for k := 0; k < chunk; k++ {
				eid := scanCursor
				scanCursor++
				if scanCursor >= totalCandidates {
					scanCursor = 0
				}
				e := sArcs[eid]
				if e.state == stateBasic || e.cap == 0 || e.from == e.to {
					continue
				}
				rc := reducedCost(eid)
				var viol int64
				if e.state == stateLower && rc < 0 {
					viol = -rc
				} else if e.state == stateUpper && rc > 0 {
					viol = rc
				}
				if viol > bestViolation {
					bestViolation = viol
					bestEid = eid
				}
			}
			scanned += chunk
			if bestEid >= 0 {
				return bestEid
			}
		}
		return -1
	}

	for {
		inEid := selectEnteringArc()
		if inEid < 0 {
			break
		}
		eIn := sArcs[inEid]

		// Determine push endpoints (p -> q): flow is pushed from p to q across inEid,
		// then q -> ... -> join (LCA) -> ... -> p along T.
		var pNode, qNode int
		if eIn.state == stateLower {
			pNode, qNode = eIn.from, eIn.to
		} else {
			pNode, qNode = eIn.to, eIn.from
		}

		// Find LCA join of pNode and qNode.
		var pathP []int // arcs from pNode up to join
		var pathQ []int // arcs from qNode up to join
		u, v := pNode, qNode
		for depth[u] > depth[v] {
			pathP = append(pathP, parentArc[u])
			u = parent[u]
		}
		for depth[v] > depth[u] {
			pathQ = append(pathQ, parentArc[v])
			v = parent[v]
		}
		for u != v {
			pathP = append(pathP, parentArc[u])
			pathQ = append(pathQ, parentArc[v])
			u = parent[u]
			v = parent[v]
		}

		// Build ordered cycle walk in push direction:
		// join -> ... -> pNode -> (inEid) -> qNode -> ... -> join
		type cycleStep struct {
			eid     int
			forward bool // true if push goes along sArcs[eid].from -> sArcs[eid].to
		}
		cycle := make([]cycleStep, 0, len(pathP)+1+len(pathQ))

		// Segment 1: join -> ... -> pNode (reverse of pathP; push goes parent -> child)
		cur := u // u == join
		for i := len(pathP) - 1; i >= 0; i-- {
			aid := pathP[i]
			a := sArcs[aid]
			fwd := a.from == cur
			if fwd {
				cur = a.to
			} else {
				cur = a.from
			}
			cycle = append(cycle, cycleStep{eid: aid, forward: fwd})
		}
		// Segment 2: entering arc pNode -> qNode
		cycle = append(cycle, cycleStep{eid: inEid, forward: eIn.from == pNode})
		// Segment 3: qNode -> ... -> join (push goes child -> parent)
		cur = qNode
		for _, aid := range pathQ {
			a := sArcs[aid]
			fwd := a.from == cur
			if fwd {
				cur = a.to
			} else {
				cur = a.from
			}
			cycle = append(cycle, cycleStep{eid: aid, forward: fwd})
		}

		// Cunningham's anti-cycling rule: pick the LAST blocking arc along join -> p -> q -> join!
		var delta int64 = -1
		leavePos := -1
		for idx, st := range cycle {
			a := sArcs[st.eid]
			var rem int64
			if st.forward {
				rem = a.cap - a.flow
			} else {
				rem = a.flow
			}
			if delta < 0 || rem <= delta {
				delta = rem
				leavePos = idx
			}
		}

		// Augment flow by delta along the cycle.
		if delta > 0 {
			for _, st := range cycle {
				if st.forward {
					sArcs[st.eid].flow += delta
				} else {
					sArcs[st.eid].flow -= delta
				}
			}
		} else {
			degPivots++
		}
		pivots++

		leaveStep := cycle[leavePos]
		leaveEid := leaveStep.eid
		if leaveEid == inEid {
			// Entering arc hit its opposite bound immediately without changing T.
			if sArcs[inEid].state == stateLower {
				sArcs[inEid].state = stateUpper
			} else {
				sArcs[inEid].state = stateLower
			}
		} else {
			sArcs[inEid].state = stateBasic
			if leaveStep.forward {
				sArcs[leaveEid].state = stateUpper
			} else {
				sArcs[leaveEid].state = stateLower
			}
			treeOK = recomputeTreeAndPotentials()
		}
	}

	// Check artificial arcs for infeasibility.
	feasible := true
	for v := 0; v < n; v++ {
		if sArcs[m+v].flow != 0 {
			feasible = false
			break
		}
	}
	if !feasible {
		return CirculationResult{
			NumVertices: n,
			NumArcs:     m,
			Feasible:    false,
			Pivots:      pivots,
		}, ErrInfeasibleNetwork
	}

	nodePots := make([]int64, n)
	copy(nodePots, pi[:n])

	sols := make([]ArcSolution, m)
	var primalCost int64
	var dualBoundTerm int64
	compSlackOK := true
	balance := make([]int64, n)

	for i, orig := range req.Arcs {
		sa := sArcs[i]
		realFlow := sa.flow + orig.Lower
		rc := orig.Cost + nodePots[orig.From] - nodePots[orig.To]
		stStr := "lower"
		if sa.state == stateUpper {
			stStr = "upper"
		} else if sa.state == stateBasic {
			stStr = "basic"
		}
		extID := orig.ID
		if autoID {
			extID = i
		}
		sols[i] = ArcSolution{
			ID:          extID,
			From:        orig.From,
			To:          orig.To,
			Lower:       orig.Lower,
			Upper:       orig.Upper,
			Flow:        realFlow,
			Cost:        orig.Cost,
			ReducedCost: rc,
			BasisState:  stStr,
		}

		primalCost += orig.Cost * realFlow
		balance[orig.From] += realFlow
		balance[orig.To] -= realFlow

		if realFlow < orig.Lower || realFlow > orig.Upper {
			compSlackOK = false
		}
		if realFlow > orig.Lower && rc > 0 {
			compSlackOK = false
		}
		if realFlow < orig.Upper && rc < 0 {
			compSlackOK = false
		}
		if sa.state == stateBasic && rc != 0 {
			treeOK = false
		}

		if rc > 0 {
			dualBoundTerm += orig.Lower * rc
		} else if rc < 0 {
			dualBoundTerm += orig.Upper * rc
		}
	}
	_ = baseCost

	var dualSupplyTerm int64
	flowConsOK := true
	for v := 0; v < n; v++ {
		if balance[v] != supplies[v] {
			flowConsOK = false
		}
		dualSupplyTerm -= supplies[v] * nodePots[v]
	}
	dualObj := dualSupplyTerm + dualBoundTerm

	// Verify exact spanning tree count (n basic arcs among m+n total arcs).
	basicCount := 0
	for _, sa := range sArcs {
		if sa.state == stateBasic {
			basicCount++
		}
	}
	if basicCount != n {
		treeOK = false
	}

	return CirculationResult{
		NumVertices:                    n,
		NumArcs:                        m,
		Feasible:                       true,
		Pivots:                         pivots,
		DegeneratePivots:               degPivots,
		PrimalMinCost:                  primalCost,
		DualMaxObjective:               dualObj,
		Potentials:                     nodePots,
		ArcSolutions:                   sols,
		FlowConservationVerified:       flowConsOK,
		SpanningTreeBasisVerified:      treeOK,
		ComplementarySlacknessVerified: compSlackOK,
		StrongDualityZeroGapVerified:   primalCost == dualObj,
	}, nil
}

// BuildGlobalSupplyChainCirculationBenchmark constructs an 8-node multi-echelon global logistics
// network with non-zero contracted lower-bound commitments, multiple factories/warehouses, and signed freight tariffs.
func BuildGlobalSupplyChainCirculationBenchmark() CirculationRequest {
	return CirculationRequest{
		NumVertices: 8,
		Supplies:    []int64{45, 35, 0, 0, 0, -25, -30, -25},
		Arcs: []Arc{
			{ID: 1, From: 0, To: 2, Lower: 10, Upper: 35, Cost: 4, Label: "plantA-hub1"},
			{ID: 2, From: 0, To: 3, Lower: 0, Upper: 30, Cost: 7, Label: "plantA-hub2"},
			{ID: 3, From: 1, To: 3, Lower: 5, Upper: 30, Cost: 3, Label: "plantB-hub2"},
			{ID: 4, From: 1, To: 4, Lower: 0, Upper: 25, Cost: 6, Label: "plantB-hub3"},
			{ID: 5, From: 2, To: 3, Lower: 0, Upper: 20, Cost: -2, Label: "backhaul-rebate-1-2"},
			{ID: 6, From: 3, To: 4, Lower: 0, Upper: 20, Cost: 2, Label: "interhub-2-3"},
			{ID: 7, From: 2, To: 5, Lower: 5, Upper: 30, Cost: 5, Label: "hub1-cust1"},
			{ID: 8, From: 3, To: 5, Lower: 0, Upper: 20, Cost: 4, Label: "hub2-cust1"},
			{ID: 9, From: 3, To: 6, Lower: 5, Upper: 35, Cost: 3, Label: "hub2-cust2"},
			{ID: 10, From: 4, To: 6, Lower: 0, Upper: 25, Cost: 5, Label: "hub3-cust2"},
			{ID: 11, From: 4, To: 7, Lower: 5, Upper: 30, Cost: 4, Label: "hub3-cust3"},
			{ID: 12, From: 2, To: 7, Lower: 0, Upper: 15, Cost: 9, Label: "hub1-cust3-express"},
		},
	}
}

// BuildNegativeCycleArbitrageCirculationBenchmark constructs a zero-supply pure circulation network
// containing overlapping negative-cost cycles where Network Simplex saturates the optimal cycle combination.
func BuildNegativeCycleArbitrageCirculationBenchmark() CirculationRequest {
	return CirculationRequest{
		NumVertices: 5,
		Supplies:    []int64{0, 0, 0, 0, 0},
		Arcs: []Arc{
			{ID: 1, From: 0, To: 1, Lower: 0, Upper: 12, Cost: -5},
			{ID: 2, From: 1, To: 2, Lower: 0, Upper: 10, Cost: -4},
			{ID: 3, From: 2, To: 0, Lower: 0, Upper: 15, Cost: 3}, // cycle 0->1->2->0 net cost -6/unit
			{ID: 4, From: 1, To: 3, Lower: 0, Upper: 8, Cost: -6},
			{ID: 5, From: 3, To: 4, Lower: 0, Upper: 8, Cost: 1},
			{ID: 6, From: 4, To: 0, Lower: 0, Upper: 8, Cost: 2}, // cycle 0->1->3->4->0 net cost -8/unit
			{ID: 7, From: 2, To: 4, Lower: 0, Upper: 6, Cost: -2},
		},
	}
}
