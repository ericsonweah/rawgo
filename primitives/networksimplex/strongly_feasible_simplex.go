package networksimplex

import (
	"errors"
	"fmt"
	"math"
	"math/big"
)

// Version identifies the standalone release version of primitives/networksimplex.
const Version = "v0.2.0"

// InfiniteCapacity denotes an uncapacitated (+infinity) upper arc bound in NetworkSimplexArc.
const InfiniteCapacity int64 = math.MaxInt64

var (
	// ErrUnbalancedSupply indicates that the sum of node supplies/demands across all vertices is non-zero.
	ErrUnbalancedSupply = errors.New("networksimplex: sum of node supplies must equal zero")
	// ErrNegativeCostCycle indicates an unbounded problem containing a reachable/feasible negative-cost cycle with infinite capacity.
	ErrNegativeCostCycle = errors.New("networksimplex: unbounded negative-cost cycle with infinite capacity")
	// ErrComplementarySlacknessViolation indicates a primal feasibility or dual reduced-cost optimality violation.
	ErrComplementarySlacknessViolation = errors.New("networksimplex: primal feasibility or dual complementary slackness violated")
)

// NetworkSimplexArc defines a directed multigraph arc Tail -> Head with lower bound, upper capacity, and signed unit cost.
type NetworkSimplexArc struct {
	Tail       int    `json:"tail"`
	Head       int    `json:"head"`
	LowerBound int64  `json:"lower_bound,omitempty"`
	Capacity   int64  `json:"capacity"` // Upper bound u_e (use InfiniteCapacity for +infinity)
	UnitCost   int64  `json:"unit_cost"`
	Label      string `json:"label,omitempty"`
}

// NetworkSimplexProblem configures a Cunningham Strongly-Feasible Spanning-Tree Primal Network Simplex instance.
type NetworkSimplexProblem struct {
	NumNodes  int                 `json:"num_nodes"`
	Supply    []int64             `json:"supply"` // >0 net outflow supply, <0 net inflow demand; sum(Supply) == 0
	Arcs      []NetworkSimplexArc `json:"arcs"`
	BlockSize int                 `json:"block_size,omitempty"` // Block-search pricing window (0 = adaptive sqrt(|Arcs|))
}

// NetworkSimplexResult reports the exact primal flows, node potentials, reduced costs, pivot counts,
// and problem metadata for exact complementary slackness certification.
type NetworkSimplexResult struct {
	NumNodes         int                 `json:"num_nodes"`
	OptimalCost      int64               `json:"optimal_cost"`
	DualObjective    int64               `json:"dual_objective"`
	Flows            []int64             `json:"flows"`
	Potentials       []int64             `json:"potentials"`
	ReducedCosts     []int64             `json:"reduced_costs"`
	BasisStates      []string            `json:"basis_states"`
	Pivots           int                 `json:"pivots"`
	DegeneratePivots int                 `json:"degenerate_pivots"`
	Supply           []int64             `json:"supply"`
	Arcs             []NetworkSimplexArc `json:"arcs"`
}

type cunninghamArc struct {
	tail     int
	head     int
	cap      int64
	flow     int64
	cost     int64
	state    int8
	infinite bool
	artif    bool
	origIdx  int
}

type cycleArcStep struct {
	eid      int
	forward  bool
	onBranch int8 // 1 = join..pNode, 0 = entering arc, 2 = qNode..join
	childEnd int  // child endpoint in current rooted tree (for basic arcs)
}

// SolveNetworkSimplex solves a minimum-cost network flow / transshipment / circulation problem on a
// directed multigraph using Cunningham's Strongly-Feasible Spanning-Tree Primal Network Simplex
// with incremental preorder thread/revThread/subtreeSize maintenance, smaller-subtree potential updates,
// and configurable block-search pivot pricing.
func SolveNetworkSimplex(prob NetworkSimplexProblem) (*NetworkSimplexResult, error) {
	n := prob.NumNodes
	if n < 1 {
		return nil, ErrInvalidNetwork
	}
	supply := make([]int64, n)
	if len(prob.Supply) > 0 {
		if len(prob.Supply) != n {
			return nil, fmt.Errorf("%w: len(Supply)=%d != NumNodes=%d", ErrInvalidNetwork, len(prob.Supply), n)
		}
		sum := new(big.Int)
		var tmp big.Int
		for i, b := range prob.Supply {
			supply[i] = b
			sum.Add(sum, tmp.SetInt64(b))
		}
		if sum.Sign() != 0 {
			return nil, fmt.Errorf("%w: net supply sum=%s != 0", ErrUnbalancedSupply, sum.String())
		}
	}

	hasInfinite := false
	hasNegInfSelfLoop := false
	for i, a := range prob.Arcs {
		if a.Tail < 0 || a.Tail >= n || a.Head < 0 || a.Head >= n ||
			a.LowerBound > a.Capacity || a.LowerBound == InfiniteCapacity {
			return nil, fmt.Errorf("%w: arc %d (%d -> %d, [%d, %d])",
				ErrInvalidArcBounds, i, a.Tail, a.Head, a.LowerBound, a.Capacity)
		}
		if a.Capacity == InfiniteCapacity {
			if a.Tail == a.Head {
				if a.UnitCost < 0 {
					hasNegInfSelfLoop = true
				}
			} else {
				hasInfinite = true
			}
		}
	}

	// If any arc has infinite capacity (or a negative-cost infinite self-loop exists), verify Phase-1
	// network feasibility first so infeasible networks always return ErrInfeasibleNetwork before ErrNegativeCostCycle.
	if hasInfinite || hasNegInfSelfLoop {
		if err := checkPhase1Feasibility(n, supply, prob.Arcs, prob.BlockSize); err != nil {
			return nil, err
		}
		if hasNegInfSelfLoop {
			return nil, ErrNegativeCostCycle
		}
	}

	return runStronglyFeasibleSimplex(n, supply, prob.Arcs, prob.BlockSize, false)
}

func checkPhase1Feasibility(n int, supply []int64, arcs []NetworkSimplexArc, blockSize int) error {
	var boundCap int64 = 1
	for _, b := range supply {
		boundCap += abs64(b)
	}
	for _, a := range arcs {
		boundCap += abs64(a.LowerBound)
		if a.Capacity < InfiniteCapacity {
			boundCap += a.Capacity - a.LowerBound
		}
	}
	p1Arcs := make([]NetworkSimplexArc, len(arcs))
	for i, a := range arcs {
		capVal := a.Capacity
		if capVal == InfiniteCapacity {
			capVal = a.LowerBound + boundCap
		}
		p1Arcs[i] = NetworkSimplexArc{
			Tail:       a.Tail,
			Head:       a.Head,
			LowerBound: a.LowerBound,
			Capacity:   capVal,
			UnitCost:   0,
		}
	}
	_, err := runStronglyFeasibleSimplex(n, supply, p1Arcs, blockSize, true)
	return err
}

func runStronglyFeasibleSimplex(
	n int,
	supply []int64,
	origArcs []NetworkSimplexArc,
	reqBlockSize int,
	phase1Only bool,
) (*NetworkSimplexResult, error) {
	shiftedB := make([]int64, n+1)
	copy(shiftedB, supply)

	selfLoopFlows := make([]int64, len(origArcs))
	selfLoopStates := make([]int8, len(origArcs))
	cArcs := make([]cunninghamArc, 0, len(origArcs)+n)

	var maxAbsCost int64
	var sumFiniteCap int64
	for i, a := range origArcs {
		if a.Tail == a.Head {
			if a.UnitCost < 0 && a.Capacity < InfiniteCapacity {
				selfLoopFlows[i] = a.Capacity
				selfLoopStates[i] = stateUpper
			} else {
				selfLoopFlows[i] = a.LowerBound
				selfLoopStates[i] = stateLower
			}
			continue
		}

		shiftedB[a.Tail] -= a.LowerBound
		shiftedB[a.Head] += a.LowerBound

		inf := a.Capacity == InfiniteCapacity
		var capShift int64
		if inf {
			capShift = InfiniteCapacity
		} else {
			capShift = a.Capacity - a.LowerBound
			sumFiniteCap += capShift
		}
		if abs64(a.UnitCost) > maxAbsCost {
			maxAbsCost = abs64(a.UnitCost)
		}

		cArcs = append(cArcs, cunninghamArc{
			tail:     a.Tail,
			head:     a.Head,
			cap:      capShift,
			flow:     0,
			cost:     a.UnitCost,
			state:    stateLower,
			infinite: inf,
			artif:    false,
			origIdx:  i,
		})
	}

	mReal := len(cArcs)
	var sumAbsB int64
	for v := 0; v < n; v++ {
		sumAbsB += abs64(shiftedB[v])
	}
	artifCap := sumFiniteCap + sumAbsB + 1
	if artifCap <= 0 {
		artifCap = math.MaxInt64 / 4
	}
	bigM := int64(n+1)*maxAbsCost + 1
	if phase1Only {
		bigM = 1
	}

	// Build initial strongly-feasible Cunningham star spanning tree rooted at artificial vertex `root = n`.
	root := n
	totalNodes := n + 1
	parent := make([]int, totalNodes)
	predArc := make([]int, totalNodes)
	depth := make([]int, totalNodes)
	thread := make([]int, totalNodes)
	revThread := make([]int, totalNodes)
	lastSucc := make([]int, totalNodes)
	subtreeSize := make([]int, totalNodes)
	pi := make([]int64, totalNodes)

	parent[root] = -1
	predArc[root] = -1
	depth[root] = 0
	subtreeSize[root] = totalNodes
	pi[root] = 0

	if n == 0 {
		thread[root] = root
		revThread[root] = root
		lastSucc[root] = root
	} else {
		thread[root] = 0
		revThread[0] = root
		lastSucc[root] = n - 1
	}

	for v := 0; v < n; v++ {
		eid := mReal + v
		if shiftedB[v] >= 0 {
			// Upward arc v -> root: flow = shiftedB[v] >= 0, flow < artifCap (strongly feasible!).
			cArcs = append(cArcs, cunninghamArc{
				tail:    v,
				head:    root,
				cap:     artifCap,
				flow:    shiftedB[v],
				cost:    bigM,
				state:   stateBasic,
				artif:   true,
				origIdx: -1,
			})
			// v -> root: cost + pi[v] - pi[root] == 0 => pi[v] = -bigM
			pi[v] = -bigM
		} else {
			// Downward arc root -> v: flow = -shiftedB[v] > 0 (strictly positive -> strongly feasible!).
			cArcs = append(cArcs, cunninghamArc{
				tail:    root,
				head:    v,
				cap:     artifCap,
				flow:    -shiftedB[v],
				cost:    bigM,
				state:   stateBasic,
				artif:   true,
				origIdx: -1,
			})
			// root -> v: cost + pi[root] - pi[v] == 0 => pi[v] = +bigM
			pi[v] = bigM
		}
		parent[v] = root
		predArc[v] = eid
		depth[v] = 1
		subtreeSize[v] = 1
		lastSucc[v] = v
		if v+1 < n {
			thread[v] = v + 1
			revThread[v+1] = v
		} else {
			thread[v] = root
			revThread[root] = v
		}
	}

	totalArcs := len(cArcs)
	blockSize := reqBlockSize
	if blockSize <= 0 {
		// Classic Kelly-Oneill / LEMON block-search pricing window ~ max(32, sqrt(|E|)).
		bs := int(math.Sqrt(float64(totalArcs)))
		if bs < 32 {
			bs = 32
		}
		if bs > totalArcs && totalArcs > 0 {
			bs = totalArcs
		}
		if bs < 1 {
			bs = 1
		}
		blockSize = bs
	}

	cursor := 0
	pivots := 0
	degPivots := 0

	pathP := make([]int, 0, 64)
	pathQ := make([]int, 0, 64)
	cycle := make([]cycleArcStep, 0, 128)
	spine := make([]int, 0, 64)
	oldSpineSize := make([]int, 0, 64)
	oldSpinePred := make([]int, 0, 64)

	selectEntering := func() int {
		bestEid := -1
		var bestViol int64
		scanned := 0
		for scanned < totalArcs {
			chunk := blockSize
			if totalArcs-scanned < chunk {
				chunk = totalArcs - scanned
			}
			for k := 0; k < chunk; k++ {
				eid := cursor
				cursor++
				if cursor >= totalArcs {
					cursor = 0
				}
				e := &cArcs[eid]
				if e.state == stateBasic || e.cap == 0 {
					continue
				}
				rc := e.cost + pi[e.tail] - pi[e.head]
				var viol int64
				if e.state == stateLower && rc < 0 {
					viol = -rc
				} else if e.state == stateUpper && rc > 0 {
					viol = rc
				}
				if viol > bestViol {
					bestViol = viol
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
		inEid := selectEntering()
		if inEid < 0 {
			break
		}
		eIn := cArcs[inEid]

		var pNode, qNode int
		if eIn.state == stateLower {
			pNode, qNode = eIn.tail, eIn.head
		} else {
			pNode, qNode = eIn.head, eIn.tail
		}

		// Walk tree paths from pNode and qNode up to their Lowest Common Ancestor (join).
		pathP = pathP[:0]
		pathQ = pathQ[:0]
		u, v := pNode, qNode
		for depth[u] > depth[v] {
			pathP = append(pathP, u)
			u = parent[u]
		}
		for depth[v] > depth[u] {
			pathQ = append(pathQ, v)
			v = parent[v]
		}
		for u != v {
			pathP = append(pathP, u)
			pathQ = append(pathQ, v)
			u = parent[u]
			v = parent[v]
		}
		join := u

		// Build cycle walk in Cunningham order: join -> ... -> pNode -> (inEid) -> qNode -> ... -> join.
		cycle = cycle[:0]
		for i := len(pathP) - 1; i >= 0; i-- {
			ch := pathP[i]
			par := parent[ch]
			aid := predArc[ch]
			cycle = append(cycle, cycleArcStep{
				eid:      aid,
				forward:  cArcs[aid].tail == par, // push goes parent -> child
				onBranch: 1,
				childEnd: ch,
			})
		}
		cycle = append(cycle, cycleArcStep{
			eid:      inEid,
			forward:  eIn.tail == pNode,
			onBranch: 0,
			childEnd: -1,
		})
		for _, ch := range pathQ {
			aid := predArc[ch]
			cycle = append(cycle, cycleArcStep{
				eid:      aid,
				forward:  cArcs[aid].tail == ch, // push goes child -> parent
				onBranch: 2,
				childEnd: ch,
			})
		}

		// Cunningham's rule: select the LAST blocking arc along join -> pNode -> qNode -> join.
		delta := InfiniteCapacity
		leavePos := -1
		for idx, st := range cycle {
			a := &cArcs[st.eid]
			var rem int64
			if st.forward {
				if a.infinite {
					rem = InfiniteCapacity
				} else {
					rem = a.cap - a.flow
				}
			} else {
				rem = a.flow
			}
			if rem < InfiniteCapacity && rem <= delta {
				delta = rem
				leavePos = idx
			}
		}

		if leavePos < 0 || delta == InfiniteCapacity {
			return nil, ErrNegativeCostCycle
		}

		// Augment primal flow along the fundamental cycle.
		if delta > 0 {
			for _, st := range cycle {
				if st.forward {
					cArcs[st.eid].flow += delta
				} else {
					cArcs[st.eid].flow -= delta
				}
			}
		} else {
			degPivots++
		}
		pivots++

		leaveStep := cycle[leavePos]
		leaveEid := leaveStep.eid
		if leaveEid == inEid {
			// Opposite bound hit immediately on non-basic entering arc; tree basis T and potentials pi unchanged.
			if cArcs[inEid].state == stateLower {
				cArcs[inEid].state = stateUpper
			} else {
				cArcs[inEid].state = stateLower
			}
			continue
		}

		// Update basis states for entering and leaving arcs.
		cArcs[inEid].state = stateBasic
		if leaveStep.forward {
			cArcs[leaveEid].state = stateUpper
		} else {
			cArcs[leaveEid].state = stateLower
		}

		// Identify detached subtree T1 rooted at uOut (child endpoint of leaving tree arc)
		// and attachment arc endpoints u0 in T0, v1 in T1.
		uOut := leaveStep.childEnd
		pOut := parent[uOut]
		var u0, v1 int
		if leaveStep.onBranch == 1 {
			// Leaving arc is on join -> ... -> pNode, so pNode is inside T1 and qNode is inside T0.
			v1 = pNode
			u0 = qNode
		} else {
			// Leaving arc is on qNode -> ... -> join, so qNode is inside T1 and pNode is inside T0.
			v1 = qNode
			u0 = pNode
		}

		sizeT1 := subtreeSize[uOut]
		lastT1 := lastSucc[uOut]

		// Step 1: Detach contiguous preorder block [uOut .. lastT1] from T0.
		beforeT1 := revThread[uOut]
		afterT1 := thread[lastT1]
		thread[beforeT1] = afterT1
		revThread[afterT1] = beforeT1
		for a := pOut; a != -1 && lastSucc[a] == lastT1; a = parent[a] {
			lastSucc[a] = beforeT1
		}
		for a := pOut; a != join; a = parent[a] {
			subtreeSize[a] -= sizeT1
		}

		// Step 2: Re-root T1 from uOut to v1 along the spine y_0=v1, y_1=parent[y_0], ..., y_k=uOut.
		var newHead, newTail int
		if v1 == uOut {
			newHead = uOut
			newTail = lastT1
			parent[uOut] = u0
			predArc[uOut] = inEid
		} else {
			spine = spine[:0]
			oldSpineSize = oldSpineSize[:0]
			oldSpinePred = oldSpinePred[:0]
			for x := v1; ; x = parent[x] {
				spine = append(spine, x)
				oldSpineSize = append(oldSpineSize, subtreeSize[x])
				oldSpinePred = append(oldSpinePred, predArc[x])
				if x == uOut {
					break
				}
			}
			k := len(spine) - 1

			// Temporarily close [uOut .. lastT1] into a self-contained ring to peel spine blocks cleanly.
			thread[lastT1] = uOut
			revThread[uOut] = lastT1

			// Peel i = 0 (subtree of y_0 = v1).
			y0 := spine[0]
			l0 := lastSucc[y0]
			prev0 := revThread[y0]
			next0 := thread[l0]
			thread[prev0] = next0
			revThread[next0] = prev0
			for j := 1; j <= k; j++ {
				if lastSucc[spine[j]] == l0 {
					lastSucc[spine[j]] = prev0
				}
			}
			newHead = y0
			newTail = l0

			// Peel intermediate spine nodes i = 1 .. k-1.
			for i := 1; i < k; i++ {
				yi := spine[i]
				li := lastSucc[yi]
				previ := revThread[yi]
				nexti := thread[li]
				thread[previ] = nexti
				revThread[nexti] = previ
				for j := i + 1; j <= k; j++ {
					if lastSucc[spine[j]] == li {
						lastSucc[spine[j]] = previ
					}
				}
				thread[newTail] = yi
				revThread[yi] = newTail
				newTail = li
			}

			// Append final remaining block y_k = uOut.
			yk := spine[k]
			lk := lastSucc[yk]
			thread[newTail] = yk
			revThread[yk] = newTail
			newTail = lk

			for i := 0; i < k; i++ {
				lastSucc[spine[i]] = newTail
			}

			// Reverse parent, predArc, and exact subtree sizes along the spine.
			for i := k; i >= 1; i-- {
				yi := spine[i]
				parent[yi] = spine[i-1]
				predArc[yi] = oldSpinePred[i-1]
				subtreeSize[yi] = sizeT1 - oldSpineSize[i-1]
			}
			parent[y0] = u0
			predArc[y0] = inEid
			subtreeSize[y0] = sizeT1
		}

		// Step 3: Insert re-rooted T1 = [newHead .. newTail] immediately after u0 in T0.
		for a := u0; a != join; a = parent[a] {
			subtreeSize[a] += sizeT1
		}
		wasLeafU0 := lastSucc[u0] == u0
		afterU0 := thread[u0]
		thread[u0] = newHead
		revThread[newHead] = u0
		thread[newTail] = afterU0
		revThread[afterU0] = newTail
		if wasLeafU0 {
			for a := u0; a != -1 && lastSucc[a] == u0; a = parent[a] {
				lastSucc[a] = newTail
			}
		}

		// Step 4: Refresh depths across [newHead .. newTail] in preorder (parent always precedes child).
		depth[newHead] = depth[u0] + 1
		for x := newHead; x != newTail; {
			x = thread[x]
			depth[x] = depth[parent[x]] + 1
		}

		// Step 5: Update node potentials pi along ONLY the smaller of T1 (sizeT1) and T0 (totalNodes - sizeT1).
		var desiredPiNewHead int64
		if cArcs[inEid].tail == u0 {
			// u0 -> newHead: cost + pi[u0] - pi[newHead] == 0 => pi[newHead] = pi[u0] + cost
			desiredPiNewHead = pi[u0] + cArcs[inEid].cost
		} else {
			// newHead -> u0: cost + pi[newHead] - pi[u0] == 0 => pi[newHead] = pi[u0] - cost
			desiredPiNewHead = pi[u0] - cArcs[inEid].cost
		}
		deltaPi := desiredPiNewHead - pi[newHead]
		if deltaPi != 0 {
			if sizeT1 <= totalNodes-sizeT1 {
				for x := newHead; ; x = thread[x] {
					pi[x] += deltaPi
					if x == newTail {
						break
					}
				}
			} else {
				stop := newHead
				for x := afterU0; x != stop; x = thread[x] {
					pi[x] -= deltaPi
				}
			}
		}
	}

	// Verify all artificial arcs carry zero flow; otherwise the supply/bound system is infeasible.
	for v := 0; v < n; v++ {
		if cArcs[mReal+v].flow != 0 {
			return nil, ErrInfeasibleNetwork
		}
	}
	if phase1Only {
		return &NetworkSimplexResult{NumNodes: n, Pivots: pivots, DegeneratePivots: degPivots}, nil
	}

	// Normalize potentials so Potentials[0] (or root shift) stays well-scaled by subtracting pi[root].
	rootShift := pi[root]
	pots := make([]int64, n)
	for v := 0; v < n; v++ {
		pots[v] = pi[v] - rootShift
	}

	mOrig := len(origArcs)
	flows := make([]int64, mOrig)
	redCosts := make([]int64, mOrig)
	states := make([]string, mOrig)

	for i, orig := range origArcs {
		if orig.Tail == orig.Head {
			flows[i] = selfLoopFlows[i]
			redCosts[i] = orig.UnitCost
			if selfLoopStates[i] == stateUpper {
				states[i] = "upper"
			} else {
				states[i] = "lower"
			}
		}
	}
	for k := 0; k < mReal; k++ {
		ca := cArcs[k]
		orig := origArcs[ca.origIdx]
		flows[ca.origIdx] = ca.flow + orig.LowerBound
		redCosts[ca.origIdx] = orig.UnitCost + pots[orig.Tail] - pots[orig.Head]
		switch ca.state {
		case stateBasic:
			states[ca.origIdx] = "basic"
		case stateUpper:
			states[ca.origIdx] = "upper"
		default:
			states[ca.origIdx] = "lower"
		}
	}

	var optCost int64
	var dualObj int64
	for v := 0; v < n; v++ {
		dualObj -= supply[v] * pots[v]
	}
	for i, orig := range origArcs {
		optCost += orig.UnitCost * flows[i]
		rc := redCosts[i]
		if rc > 0 {
			dualObj += orig.LowerBound * rc
		} else if rc < 0 && orig.Capacity < InfiniteCapacity {
			dualObj += orig.Capacity * rc
		}
	}

	arcsCopy := make([]NetworkSimplexArc, mOrig)
	copy(arcsCopy, origArcs)

	res := &NetworkSimplexResult{
		NumNodes:         n,
		OptimalCost:      optCost,
		DualObjective:    dualObj,
		Flows:            flows,
		Potentials:       pots,
		ReducedCosts:     redCosts,
		BasisStates:      states,
		Pivots:           pivots,
		DegeneratePivots: degPivots,
		Supply:           supply,
		Arcs:             arcsCopy,
	}
	if err := VerifyComplementarySlackness(res); err != nil {
		return nil, err
	}
	return res, nil
}

// VerifyComplementarySlackness certifies to zero exact integer tolerance (using math/big.Int to prevent
// intermediate overflow):
//  1. Primal bound feasibility: LowerBound <= f_e <= Capacity for all arcs e.
//  2. Primal flow conservation: sum_{e in delta^+(v)} f_e - sum_{e in delta^-(v)} f_e == Supply[v] for all nodes v.
//  3. Dual reduced-cost optimality with respect to Potentials pi (c_e^pi = c_e + pi[Tail] - pi[Head]):
//     - if LowerBound < Capacity and f_e == LowerBound: c_e^pi >= 0
//     - if LowerBound < Capacity < +inf and f_e == Capacity: c_e^pi <= 0
//     - if Capacity == +inf: c_e^pi >= 0, and if f_e > LowerBound then c_e^pi == 0
//     - if LowerBound < f_e < Capacity: c_e^pi == 0
//  4. Strong LP duality zero gap: exact PrimalCost == DualObjective.
func VerifyComplementarySlackness(res *NetworkSimplexResult) error {
	if res == nil || res.NumNodes < 1 {
		return fmt.Errorf("%w: nil or empty NetworkSimplexResult", ErrComplementarySlacknessViolation)
	}
	n := res.NumNodes
	m := len(res.Arcs)
	if len(res.Flows) != m || len(res.Potentials) != n || len(res.Supply) != n {
		return fmt.Errorf("%w: mismatched result slice lengths", ErrComplementarySlacknessViolation)
	}

	var supplySum, primalCost, dualObj, tmp1, tmp2, rcBig big.Int
	balance := make([]big.Int, n)
	for v := 0; v < n; v++ {
		supplySum.Add(&supplySum, tmp1.SetInt64(res.Supply[v]))
	}
	if supplySum.Sign() != 0 {
		return fmt.Errorf("%w: unbalanced supply sum=%s", ErrComplementarySlacknessViolation, supplySum.String())
	}

	for v := 0; v < n; v++ {
		tmp1.Mul(tmp1.SetInt64(res.Supply[v]), tmp2.SetInt64(res.Potentials[v]))
		dualObj.Sub(&dualObj, &tmp1)
	}

	for i, a := range res.Arcs {
		if a.Tail < 0 || a.Tail >= n || a.Head < 0 || a.Head >= n {
			return fmt.Errorf("%w: arc %d endpoint out of range", ErrComplementarySlacknessViolation, i)
		}
		f := res.Flows[i]
		if f < a.LowerBound || (a.Capacity < InfiniteCapacity && f > a.Capacity) {
			return fmt.Errorf("%w: arc %d flow=%d violates bounds [%d, %d]",
				ErrComplementarySlacknessViolation, i, f, a.LowerBound, a.Capacity)
		}

		tmp1.SetInt64(f)
		balance[a.Tail].Add(&balance[a.Tail], &tmp1)
		balance[a.Head].Sub(&balance[a.Head], &tmp1)
		primalCost.Add(&primalCost, tmp2.Mul(tmp2.SetInt64(a.UnitCost), &tmp1))

		rcBig.SetInt64(a.UnitCost)
		rcBig.Add(&rcBig, tmp2.SetInt64(res.Potentials[a.Tail]))
		rcBig.Sub(&rcBig, tmp2.SetInt64(res.Potentials[a.Head]))

		if len(res.ReducedCosts) == m && rcBig.IsInt64() && rcBig.Int64() != res.ReducedCosts[i] {
			return fmt.Errorf("%w: arc %d reported ReducedCost=%d != exact %s",
				ErrComplementarySlacknessViolation, i, res.ReducedCosts[i], rcBig.String())
		}

		if a.LowerBound < a.Capacity {
			if a.Capacity == InfiniteCapacity {
				if rcBig.Sign() < 0 {
					return fmt.Errorf("%w: uncapacitated arc %d has negative reduced cost %s",
						ErrComplementarySlacknessViolation, i, rcBig.String())
				}
				if f > a.LowerBound && rcBig.Sign() != 0 {
					return fmt.Errorf("%w: interior uncapacitated arc %d (f=%d > l=%d) has non-zero reduced cost %s",
						ErrComplementarySlacknessViolation, i, f, a.LowerBound, rcBig.String())
				}
			} else {
				if f == a.LowerBound && rcBig.Sign() < 0 {
					return fmt.Errorf("%w: lower-bound arc %d (f=%d) has negative reduced cost %s",
						ErrComplementarySlacknessViolation, i, f, rcBig.String())
				}
				if f == a.Capacity && rcBig.Sign() > 0 {
					return fmt.Errorf("%w: upper-bound arc %d (f=%d) has positive reduced cost %s",
						ErrComplementarySlacknessViolation, i, f, rcBig.String())
				}
				if f > a.LowerBound && f < a.Capacity && rcBig.Sign() != 0 {
					return fmt.Errorf("%w: strictly interior arc %d (f=%d in (%d, %d)) has non-zero reduced cost %s",
						ErrComplementarySlacknessViolation, i, f, a.LowerBound, a.Capacity, rcBig.String())
				}
			}
		}

		if rcBig.Sign() > 0 {
			dualObj.Add(&dualObj, tmp2.Mul(tmp2.SetInt64(a.LowerBound), &rcBig))
		} else if rcBig.Sign() < 0 && a.Capacity < InfiniteCapacity {
			dualObj.Add(&dualObj, tmp2.Mul(tmp2.SetInt64(a.Capacity), &rcBig))
		}
	}

	for v := 0; v < n; v++ {
		if balance[v].Cmp(tmp1.SetInt64(res.Supply[v])) != 0 {
			return fmt.Errorf("%w: node %d flow divergence=%s != supply=%d",
				ErrComplementarySlacknessViolation, v, balance[v].String(), res.Supply[v])
		}
	}

	if primalCost.Cmp(&dualObj) != 0 {
		return fmt.Errorf("%w: non-zero LP duality gap (primal=%s != dual=%s)",
			ErrComplementarySlacknessViolation, primalCost.String(), dualObj.String())
	}
	if primalCost.IsInt64() && primalCost.Int64() != res.OptimalCost {
		return fmt.Errorf("%w: OptimalCost=%d != exact primal=%s",
			ErrComplementarySlacknessViolation, res.OptimalCost, primalCost.String())
	}
	return nil
}
