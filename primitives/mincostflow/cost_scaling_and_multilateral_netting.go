package mincostflow

import (
	"fmt"
	"math"
	"math/big"
	"sort"
	"strings"
)

// ============================================================================
// 1. Goldberg-Tarjan Cost-Scaling Push-Relabel Minimum-Cost Circulation
// ============================================================================

// CostScalingArc specifies a directed arc u -> v with lower/upper capacity bounds
// and signed integer unit cost for Goldberg-Tarjan cost-scaling minimum-cost circulation.
type CostScalingArc struct {
	From  int   `json:"from"`
	To    int   `json:"to"`
	Lower int64 `json:"lower"`
	Upper int64 `json:"upper"`
	Cost  int64 `json:"cost"`
}

// CostScalingConfig configures Goldberg-Tarjan cost-scaling push-relabel circulation solving.
type CostScalingConfig struct {
	NumNodes int              `json:"num_nodes"`
	Supplies []int64          `json:"supplies,omitempty"` // optional length NumNodes (sum == 0); nil/empty means all-zero pure circulation
	Arcs     []CostScalingArc `json:"arcs"`
	Alpha    int64            `json:"alpha,omitempty"` // epsilon scaling divisor >= 2 (default 2: iterative halving)
}

// CostScalingReport reports the optimal primal circulation flows, exact minimum cost,
// dual node potentials, and linear-programming optimality certificates.
type CostScalingReport struct {
	NumNodes                       int     `json:"num_nodes"`
	ScaleFactor                    int64   `json:"scale_factor"`
	Alpha                          int64   `json:"alpha"`
	ScalingPhases                  int     `json:"scaling_phases"`
	PushCount                      int64   `json:"push_count"`
	RelabelCount                   int64   `json:"relabel_count"`
	MinTotalCost                   int64   `json:"min_total_cost"`
	DualMaxObjective               int64   `json:"dual_max_objective"`
	ArcFlows                       []int64 `json:"arc_flows"`
	Potentials                     []int64 `json:"potentials"`
	FlowConservationVerified       bool    `json:"flow_conservation_verified"`
	ComplementarySlacknessVerified bool    `json:"complementary_slackness_verified"`
	StrongDualityZeroGapVerified   bool    `json:"strong_duality_zero_gap_verified"`
}

type dinicEdge struct {
	to     int
	rev    int
	cap    int64
	flow   int64
	arcIdx int
}

func solveInitialFeasibleCirculationDinic(n int, demands []int64, arcs []CostScalingArc, caps []int64) ([]int64, error) {
	flows := make([]int64, len(arcs))
	var totalPos int64
	for v := 0; v < n; v++ {
		if demands[v] > 0 {
			if demands[v] > math.MaxInt64-totalPos {
				return nil, fmt.Errorf("mincostflow: supply demand sum overflow")
			}
			totalPos += demands[v]
		}
	}
	if totalPos == 0 {
		return flows, nil
	}

	sNode := n
	tNode := n + 1
	totN := n + 2
	deg := make([]int, totN)
	for i, a := range arcs {
		if a.From == a.To || caps[i] == 0 {
			continue
		}
		deg[a.From]++
		deg[a.To]++
	}
	for v := 0; v < n; v++ {
		if demands[v] > 0 {
			deg[sNode]++
			deg[v]++
		} else if demands[v] < 0 {
			deg[v]++
			deg[tNode]++
		}
	}
	totalDinicEdges := 0
	for _, d := range deg {
		totalDinicEdges += d
	}
	dinicPool := make([]dinicEdge, totalDinicEdges)
	adj := make([][]dinicEdge, totN)
	off := 0
	for i, d := range deg {
		adj[i] = dinicPool[off : off : off+d]
		off += d
	}
	addEdge := func(u, v int, capVal int64, arcIdx int) {
		fwd := len(adj[u])
		rev := len(adj[v])
		adj[u] = append(adj[u], dinicEdge{to: v, rev: rev, cap: capVal, arcIdx: arcIdx})
		adj[v] = append(adj[v], dinicEdge{to: u, rev: fwd, cap: 0, arcIdx: -1})
	}

	for i, a := range arcs {
		if a.From == a.To || caps[i] == 0 {
			continue
		}
		addEdge(a.From, a.To, caps[i], i)
	}
	for v := 0; v < n; v++ {
		if demands[v] > 0 {
			addEdge(sNode, v, demands[v], -1)
		} else if demands[v] < 0 {
			addEdge(v, tNode, -demands[v], -1)
		}
	}

	level := make([]int, totN)
	ptr := make([]int, totN)
	queue := make([]int, 0, totN)

	bfs := func() bool {
		for i := range level {
			level[i] = -1
		}
		level[sNode] = 0
		queue = queue[:0]
		queue = append(queue, sNode)
		for head := 0; head < len(queue); head++ {
			u := queue[head]
			for _, e := range adj[u] {
				if e.cap-e.flow > 0 && level[e.to] < 0 {
					level[e.to] = level[u] + 1
					queue = append(queue, e.to)
				}
			}
		}
		return level[tNode] >= 0
	}

	var dfs func(u int, pushed int64) int64
	dfs = func(u int, pushed int64) int64 {
		if pushed == 0 || u == tNode {
			return pushed
		}
		for ; ptr[u] < len(adj[u]); ptr[u]++ {
			cid := ptr[u]
			e := adj[u][cid]
			rem := e.cap - e.flow
			if rem <= 0 || level[e.to] != level[u]+1 {
				continue
			}
			tr := pushed
			if rem < tr {
				tr = rem
			}
			got := dfs(e.to, tr)
			if got == 0 {
				continue
			}
			adj[u][cid].flow += got
			adj[e.to][e.rev].flow -= got
			return got
		}
		return 0
	}

	var pushedTotal int64
	for bfs() {
		for i := range ptr {
			ptr[i] = 0
		}
		for {
			pushed := dfs(sNode, totalPos-pushedTotal)
			if pushed == 0 {
				break
			}
			pushedTotal += pushed
		}
	}
	if pushedTotal != totalPos {
		return nil, fmt.Errorf("mincostflow: infeasible circulation (unmet demand %d of %d)", totalPos-pushedTotal, totalPos)
	}

	for u := 0; u < n; u++ {
		for _, e := range adj[u] {
			if e.arcIdx >= 0 {
				flows[e.arcIdx] = e.flow
			}
		}
	}
	return flows, nil
}

type csResEdge struct {
	to           int
	rev          int
	resCap       int64
	scaledCost   int64
	unscaledCost int64
	arcIdx       int
}

func checkedAdd64(a, b int64) (int64, bool) {
	if b > 0 && a > math.MaxInt64-b {
		return 0, false
	}
	if b < 0 && a < math.MinInt64-b {
		return 0, false
	}
	return a + b, true
}

func checkedSub64(a, b int64) (int64, bool) {
	if b == math.MinInt64 {
		if a >= 0 {
			return 0, false
		}
		return a - b, true
	}
	return checkedAdd64(a, -b)
}

func checkedMul64(a, b int64) (int64, bool) {
	if a == 0 || b == 0 {
		return 0, true
	}
	if (a == -1 && b == math.MinInt64) || (b == -1 && a == math.MinInt64) {
		return 0, false
	}
	res := a * b
	if res/b != a {
		return 0, false
	}
	return res, true
}

func floorDivInt64(a, b int64) int64 {
	q := a / b
	r := a % b
	if r < 0 {
		q--
	}
	return q
}

// SolveCostScalingCirculation solves minimum-cost circulation with lower/upper bounds, node supplies,
// and signed integer costs using Goldberg-Tarjan cost-scaling push-relabel:
//   - Scales arc costs by S = N + 1 in exact int64 arithmetic.
//   - Iteratively reduces epsilon <- max(floor(epsilon / alpha), 1) down to epsilon = 0 (< 1/(N+1)),
//     maintaining epsilon-optimality on residual arcs via admissible Push and Relabel updates.
//   - Extracts exact integer node potentials pi[0..N-1] and verifies both flow conservation and
//     complementary slackness (c_e + pi[u] - pi[v] >= 0 on every positive-capacity residual arc).
func SolveCostScalingCirculation(cfg CostScalingConfig) (CostScalingReport, error) {
	n := cfg.NumNodes
	if n < 1 || n > 20000 {
		return CostScalingReport{}, fmt.Errorf("mincostflow: num_nodes (%d) must be in [1, 20000]", n)
	}
	supplies := make([]int64, n)
	if len(cfg.Supplies) > 0 {
		if len(cfg.Supplies) != n {
			return CostScalingReport{}, fmt.Errorf("mincostflow: supplies length (%d) != num_nodes (%d)", len(cfg.Supplies), n)
		}
		copy(supplies, cfg.Supplies)
		var sumSupplies int64
		for _, s := range supplies {
			var ok bool
			sumSupplies, ok = checkedAdd64(sumSupplies, s)
			if !ok {
				return CostScalingReport{}, fmt.Errorf("mincostflow: supplies sum overflow")
			}
		}
		if sumSupplies != 0 {
			return CostScalingReport{}, fmt.Errorf("mincostflow: unbalanced supplies sum=%d", sumSupplies)
		}
	}

	alpha := cfg.Alpha
	if alpha == 0 {
		alpha = 2
	}
	if alpha < 2 {
		return CostScalingReport{}, fmt.Errorf("mincostflow: cost-scaling alpha (%d) must be >= 2", alpha)
	}

	m := len(cfg.Arcs)
	scale := int64(n + 1)
	demands := make([]int64, n)
	copy(demands, supplies)
	caps := make([]int64, m)
	scaledCosts := make([]int64, m)
	var maxScaledCost int64

	for i, a := range cfg.Arcs {
		if a.From < 0 || a.From >= n || a.To < 0 || a.To >= n {
			return CostScalingReport{}, fmt.Errorf("mincostflow: arc %d endpoints (%d -> %d) out of range [0, %d)", i, a.From, a.To, n)
		}
		if a.Lower > a.Upper {
			return CostScalingReport{}, fmt.Errorf("mincostflow: arc %d lower (%d) > upper (%d)", i, a.Lower, a.Upper)
		}
		capSpan, ok := checkedSub64(a.Upper, a.Lower)
		if !ok || capSpan < 0 {
			return CostScalingReport{}, fmt.Errorf("mincostflow: arc %d capacity span overflow", i)
		}
		caps[i] = capSpan

		sc, ok := checkedMul64(a.Cost, scale)
		if !ok || sc == math.MinInt64 {
			return CostScalingReport{}, fmt.Errorf("mincostflow: arc %d scaled cost overflow", i)
		}
		scaledCosts[i] = sc
		absSC := sc
		if absSC < 0 {
			absSC = -absSC
		}
		if absSC > maxScaledCost {
			maxScaledCost = absSC
		}

		if a.From != a.To && a.Lower != 0 {
			demands[a.From], ok = checkedSub64(demands[a.From], a.Lower)
			if !ok {
				return CostScalingReport{}, fmt.Errorf("mincostflow: node %d demand overflow", a.From)
			}
			demands[a.To], ok = checkedAdd64(demands[a.To], a.Lower)
			if !ok {
				return CostScalingReport{}, fmt.Errorf("mincostflow: node %d demand overflow", a.To)
			}
		}
	}

	// Guard potential range: |pot[v]| bounded by n * maxScaledCost during Refine.
	if maxScaledCost > 0 && maxScaledCost > (math.MaxInt64/4)/int64(n+2) {
		return CostScalingReport{}, fmt.Errorf("mincostflow: scaled arc cost (%d) exceeds safe int64 potential bound for %d nodes", maxScaledCost, n)
	}

	initShiftedFlows, err := solveInitialFeasibleCirculationDinic(n, demands, cfg.Arcs, caps)
	if err != nil {
		return CostScalingReport{}, err
	}

	csDeg := make([]int, n)
	totalCSEdges := 0
	for i, a := range cfg.Arcs {
		if a.From == a.To || caps[i] == 0 {
			continue
		}
		csDeg[a.From]++
		csDeg[a.To]++
		totalCSEdges += 2
	}
	csPool := make([]csResEdge, totalCSEdges)
	adj := make([][]csResEdge, n)
	csOff := 0
	for u, d := range csDeg {
		adj[u] = csPool[csOff : csOff : csOff+d]
		csOff += d
	}
	fwdNode := make([]int, m)
	fwdPos := make([]int, m)
	for i := 0; i < m; i++ {
		fwdNode[i] = -1
		fwdPos[i] = -1
	}

	for i, a := range cfg.Arcs {
		if a.From == a.To || caps[i] == 0 {
			continue
		}
		u, v := a.From, a.To
		fi := initShiftedFlows[i]
		fIdx := len(adj[u])
		rIdx := len(adj[v])
		fwdNode[i] = u
		fwdPos[i] = fIdx
		adj[u] = append(adj[u], csResEdge{
			to:           v,
			rev:          rIdx,
			resCap:       caps[i] - fi,
			scaledCost:   scaledCosts[i],
			unscaledCost: a.Cost,
			arcIdx:       i,
		})
		adj[v] = append(adj[v], csResEdge{
			to:           u,
			rev:          fIdx,
			resCap:       fi,
			scaledCost:   -scaledCosts[i],
			unscaledCost: -a.Cost,
			arcIdx:       -1,
		})
	}

	pot := make([]int64, n)
	excess := make([]int64, n)
	curArc := make([]int, n)
	inQueue := make([]bool, n)
	ringCap := n + 1
	ring := make([]int, ringCap)
	qHead, qTail := 0, 0
	enqueue := func(v int) {
		if !inQueue[v] {
			inQueue[v] = true
			ring[qTail] = v
			qTail++
			if qTail == ringCap {
				qTail = 0
			}
		}
	}
	dequeue := func() int {
		v := ring[qHead]
		qHead++
		if qHead == ringCap {
			qHead = 0
		}
		inQueue[v] = false
		return v
	}

	var pushCount, relabelCount int64
	scalingPhases := 0

	eps := maxScaledCost
	for eps > 0 {
		if eps > 1 {
			next := eps / alpha
			if next < 1 {
				next = 1
			}
			eps = next
		}

		// Refine(eps):
		// Step 1: Saturate all residual edges with negative reduced cost c_e + pot[u] - pot[v] < 0
		// so that every remaining residual edge satisfies c_e^pot >= 0 >= -eps.
		for u := 0; u < n; u++ {
			pu := pot[u]
			edges := adj[u]
			for ei := range edges {
				if edges[ei].resCap <= 0 {
					continue
				}
				v := edges[ei].to
				if edges[ei].scaledCost+pu-pot[v] < 0 {
					delta := edges[ei].resCap
					rev := edges[ei].rev
					edges[ei].resCap = 0
					adj[v][rev].resCap += delta
					excess[u] -= delta
					excess[v] += delta
					pushCount++
				}
			}
		}

		qHead, qTail = 0, 0
		for u := 0; u < n; u++ {
			curArc[u] = 0
			inQueue[u] = false
			if excess[u] > 0 {
				enqueue(u)
			}
		}

		// Step 2: Discharge active vertices along admissible edges (-eps <= c_e^pot < 0)
		// and relabel blocked vertices via pot[u] = max_{resCap > 0} (pot[v] - scaledCost - eps).
		for qHead != qTail {
			u := dequeue()
			for excess[u] > 0 {
				edges := adj[u]
				pu := pot[u]
				ei := curArc[u]
				for ei < len(edges) {
					e := edges[ei]
					if e.resCap > 0 && e.scaledCost+pu-pot[e.to] < 0 {
						delta := excess[u]
						if e.resCap < delta {
							delta = e.resCap
						}
						edges[ei].resCap -= delta
						adj[e.to][e.rev].resCap += delta
						excess[u] -= delta
						prevExcessV := excess[e.to]
						excess[e.to] += delta
						pushCount++
						if prevExcessV <= 0 && excess[e.to] > 0 {
							enqueue(e.to)
						}
						if excess[u] == 0 {
							break
						}
					}
					ei++
				}
				if excess[u] == 0 {
					curArc[u] = ei
					break
				}
				// Relabel u: decrease pot[u] maximally without violating c_e^pot >= -eps.
				bestPot := int64(math.MinInt64)
				for _, e := range edges {
					if e.resCap > 0 {
						cand := pot[e.to] - e.scaledCost - eps
						if cand > bestPot {
							bestPot = cand
						}
					}
				}
				pot[u] = bestPot
				relabelCount++
				curArc[u] = 0
			}
		}

		scalingPhases++
		if eps == 1 {
			// Refine(1) reached < 1/(N+1) unscaled cycle optimality; tighten eps -> 0.
			eps = 0
		}
	}

	// Final epsilon = 0 tightening: extract exact unscaled integer node potentials pi[0..n-1]
	// seeded from floor(pot[v] / (N+1)) so every residual edge with resCap > 0 has
	// unscaledCost + pi[u] - pi[v] >= 0.
	pi := make([]int64, n)
	qHead, qTail = 0, 0
	for v := 0; v < n; v++ {
		pi[v] = floorDivInt64(pot[v], scale)
		inQueue[v] = false
		enqueue(v)
	}
	relaxCount := make([]int, n)
	for qHead != qTail {
		u := dequeue()
		pu := pi[u]
		for _, e := range adj[u] {
			if e.resCap <= 0 {
				continue
			}
			cand := pu + e.unscaledCost
			if cand < pi[e.to] {
				pi[e.to] = cand
				relaxCount[e.to]++
				if relaxCount[e.to] > n {
					return CostScalingReport{}, fmt.Errorf("mincostflow: internal residual negative cycle detected during potential extraction")
				}
				enqueue(e.to)
			}
		}
	}
	if n > 0 && pi[0] != 0 {
		shift := pi[0]
		for v := 0; v < n; v++ {
			pi[v] -= shift
		}
	}

	// Reconstruct primal arc flows and verify certificates.
	arcFlows := make([]int64, m)
	netOutflow := make([]int64, n)
	var primalBig, dualBig, tmpA, tmpB, tmpProd big.Int
	compSlackOK := true
	flowConsOK := true

	// Verify residual-graph complementary slackness directly on every residual edge.
	for u := 0; u < n; u++ {
		for _, e := range adj[u] {
			if e.resCap > 0 && e.unscaledCost+pi[u]-pi[e.to] < 0 {
				compSlackOK = false
			}
		}
	}

	for i, a := range cfg.Arcs {
		var f int64
		if a.From == a.To {
			if a.Cost < 0 {
				f = a.Upper
			} else {
				f = a.Lower
			}
		} else if caps[i] == 0 {
			f = a.Lower
		} else {
			remFwd := adj[fwdNode[i]][fwdPos[i]].resCap
			f = a.Lower + (caps[i] - remFwd)
		}
		arcFlows[i] = f
		if f < a.Lower || f > a.Upper {
			flowConsOK = false
		}
		netOutflow[a.From] += f
		netOutflow[a.To] -= f

		if a.Cost != 0 && f != 0 {
			tmpProd.Mul(tmpA.SetInt64(a.Cost), tmpB.SetInt64(f))
			primalBig.Add(&primalBig, &tmpProd)
		}

		rc := a.Cost + pi[a.From] - pi[a.To]
		if (f > a.Lower && rc > 0) || (f < a.Upper && rc < 0) {
			compSlackOK = false
		}
		if rc > 0 && a.Lower != 0 {
			tmpProd.Mul(tmpA.SetInt64(a.Lower), tmpB.SetInt64(rc))
			dualBig.Add(&dualBig, &tmpProd)
		} else if rc < 0 && a.Upper != 0 {
			tmpProd.Mul(tmpA.SetInt64(a.Upper), tmpB.SetInt64(rc))
			dualBig.Add(&dualBig, &tmpProd)
		}
	}

	for v := 0; v < n; v++ {
		if netOutflow[v] != supplies[v] {
			flowConsOK = false
		}
		if supplies[v] != 0 && pi[v] != 0 {
			tmpProd.Mul(tmpA.SetInt64(supplies[v]), tmpB.SetInt64(pi[v]))
			dualBig.Sub(&dualBig, &tmpProd)
		}
	}

	if !primalBig.IsInt64() || !dualBig.IsInt64() {
		return CostScalingReport{}, fmt.Errorf("mincostflow: optimal objective exceeds int64 range")
	}
	minCost := primalBig.Int64()
	dualObj := dualBig.Int64()

	return CostScalingReport{
		NumNodes:                       n,
		ScaleFactor:                    scale,
		Alpha:                          alpha,
		ScalingPhases:                  scalingPhases,
		PushCount:                      pushCount,
		RelabelCount:                   relabelCount,
		MinTotalCost:                   minCost,
		DualMaxObjective:               dualObj,
		ArcFlows:                       arcFlows,
		Potentials:                     pi,
		FlowConservationVerified:       flowConsOK,
		ComplementarySlacknessVerified: compSlackOK,
		StrongDualityZeroGapVerified:   minCost == dualObj,
	}, nil
}

// ============================================================================
// 2. Multilateral Intraday Liquidity & Collateral Netting Optimizer
// ============================================================================

// NettingObligation represents a gross intraday payment obligation From -> To in integer minor units.
type NettingObligation struct {
	ObligationID string `json:"obligation_id,omitempty"`
	From         string `json:"from"`
	To           string `json:"to"`
	AmountMinor  int64  `json:"amount_minor"`
}

// CreditLineCorridor represents a bilateral credit-line or collateralized settlement corridor
// between From -> To with bounded capacity (in minor units) and liquidity funding cost (in bps).
type CreditLineCorridor struct {
	CorridorID     string `json:"corridor_id,omitempty"`
	From           string `json:"from"`
	To             string `json:"to"`
	CapacityMinor  int64  `json:"capacity_minor"`
	FundingCostBps int64  `json:"funding_cost_bps"`
	Collateralized bool   `json:"collateralized,omitempty"`
}

// ExtinguishedNettingCycle records a closed directed cycle of gross obligations cancelled without cash transfer.
type ExtinguishedNettingCycle struct {
	Participants           []string `json:"participants"`
	CycleFlowMinor         int64    `json:"cycle_flow_minor"`
	GrossExtinguishedMinor int64    `json:"gross_extinguished_minor"`
}

// NetSettlementTransfer represents a surviving settlement transfer in the optimized netting plan.
type NetSettlementTransfer struct {
	From             string `json:"from"`
	To               string `json:"to"`
	Channel          string `json:"channel"` // "CREDIT_CORRIDOR" or "RTGS_NOSTRO"
	CorridorID       string `json:"corridor_id,omitempty"`
	AmountMinor      int64  `json:"amount_minor"`
	FundingCostBps   int64  `json:"funding_cost_bps"`
	FundingCostMinor int64  `json:"funding_cost_minor"`
}

// MultilateralNettingPlan summarizes gross-to-net liquidity compression, extinguished obligation cycles,
// surviving net settlement transfers, and exact integer minor-unit funding cost savings.
type MultilateralNettingPlan struct {
	Participants              []string                   `json:"participants"`
	GrossObligationMinor      int64                      `json:"gross_obligation_minor"`
	ExtinguishedMinor         int64                      `json:"extinguished_minor"`
	SurvivingSettlementMinor  int64                      `json:"surviving_settlement_minor"`
	CreditLineSettledMinor    int64                      `json:"credit_line_settled_minor"`
	NostroRTGSSettledMinor    int64                      `json:"nostro_rtgs_settled_minor"`
	CompressionBps            int64                      `json:"compression_bps"`
	NostroFundingCostBps      int64                      `json:"nostro_funding_cost_bps"`
	GrossFundingCostMinor     int64                      `json:"gross_funding_cost_minor"`
	OptimizedFundingCostMinor int64                      `json:"optimized_funding_cost_minor"`
	FundingCostSavedMinor     int64                      `json:"funding_cost_saved_minor"`
	ExtinguishedCycles        []ExtinguishedNettingCycle `json:"extinguished_cycles"`
	SurvivingTransfers        []NetSettlementTransfer    `json:"surviving_transfers"`
	CirculationReport         CostScalingReport          `json:"circulation_report"`
}

func roundBpsCostMinorHalfEven(amountMinor, bps int64) (int64, error) {
	if amountMinor == 0 || bps == 0 {
		return 0, nil
	}
	num := new(big.Int).Mul(big.NewInt(amountMinor), big.NewInt(bps))
	return roundBigDiv10000HalfEven(num)
}

func roundBigDiv10000HalfEven(num *big.Int) (int64, error) {
	if num.Sign() == 0 {
		return 0, nil
	}
	neg := num.Sign() < 0
	absNum := new(big.Int).Abs(num)
	den := big.NewInt(10_000)
	quo, rem := new(big.Int).QuoRem(absNum, den, new(big.Int))
	twoRem := new(big.Int).Lsh(rem, 1)
	cmp := twoRem.Cmp(den)
	if cmp > 0 || (cmp == 0 && quo.Bit(0) == 1) {
		quo.Add(quo, big.NewInt(1))
	}
	if neg {
		quo.Neg(quo)
	}
	if !quo.IsInt64() {
		return 0, fmt.Errorf("mincostflow: minor-unit funding cost overflow")
	}
	return quo.Int64(), nil
}

func extractExtinguishedCyclesDeterministic(participants []string, grossMatrix [][]int64) []ExtinguishedNettingCycle {
	pCount := len(participants)
	mat := make([][]int64, pCount)
	for i := 0; i < pCount; i++ {
		mat[i] = append([]int64(nil), grossMatrix[i]...)
	}

	var cycles []ExtinguishedNettingCycle
	state := make([]uint8, pCount) // 0=unvisited, 1=on-stack, 2=done
	stack := make([]int, 0, pCount)
	posInStack := make([]int, pCount)

	for {
		for i := range state {
			state[i] = 0
			posInStack[i] = -1
		}
		foundCycle := false
		var cycNodes []int

		var dfs func(u int) bool
		dfs = func(u int) bool {
			state[u] = 1
			posInStack[u] = len(stack)
			stack = append(stack, u)
			for v := 0; v < pCount; v++ {
				if mat[u][v] <= 0 {
					continue
				}
				if state[v] == 1 {
					startIdx := posInStack[v]
					cycNodes = append([]int(nil), stack[startIdx:]...)
					return true
				}
				if state[v] == 0 {
					if dfs(v) {
						return true
					}
				}
			}
			stack = stack[:len(stack)-1]
			posInStack[u] = -1
			state[u] = 2
			return false
		}

		for s := 0; s < pCount; s++ {
			if state[s] == 0 {
				stack = stack[:0]
				if dfs(s) {
					foundCycle = true
					break
				}
			}
		}
		if !foundCycle {
			break
		}

		// Canonicalize cycle rotation to start at smallest participant index.
		minIdx := 0
		for i := 1; i < len(cycNodes); i++ {
			if cycNodes[i] < cycNodes[minIdx] {
				minIdx = i
			}
		}
		if minIdx > 0 {
			rot := make([]int, 0, len(cycNodes))
			rot = append(rot, cycNodes[minIdx:]...)
			rot = append(rot, cycNodes[:minIdx]...)
			cycNodes = rot
		}

		bottleneck := int64(math.MaxInt64)
		for i := 0; i < len(cycNodes); i++ {
			u := cycNodes[i]
			v := cycNodes[(i+1)%len(cycNodes)]
			if mat[u][v] < bottleneck {
				bottleneck = mat[u][v]
			}
		}
		names := make([]string, len(cycNodes))
		for i := 0; i < len(cycNodes); i++ {
			u := cycNodes[i]
			v := cycNodes[(i+1)%len(cycNodes)]
			mat[u][v] -= bottleneck
			names[i] = participants[u]
		}
		cycles = append(cycles, ExtinguishedNettingCycle{
			Participants:           names,
			CycleFlowMinor:         bottleneck,
			GrossExtinguishedMinor: bottleneck * int64(len(cycNodes)),
		})
	}
	return cycles
}

// OptimizeMultilateralNettingFlow models gross bilateral payment obligations, central RTGS Nostro
// liquidity funding costs (nostroFundingCostBps), and bounded bilateral credit-line/collateral corridors
// as a pure minimum-cost circulation network solved via SolveCostScalingCirculation.
func OptimizeMultilateralNettingFlow(
	obligations []NettingObligation,
	corridors []CreditLineCorridor,
	nostroFundingCostBps int64,
) (MultilateralNettingPlan, error) {
	if len(obligations) == 0 {
		return MultilateralNettingPlan{}, fmt.Errorf("mincostflow: at least one netting obligation is required")
	}
	if nostroFundingCostBps < 0 {
		return MultilateralNettingPlan{}, fmt.Errorf("mincostflow: nostro_funding_cost_bps (%d) must be >= 0", nostroFundingCostBps)
	}

	pSet := make(map[string]struct{})
	var grossMinor int64
	for i, ob := range obligations {
		from := strings.TrimSpace(ob.From)
		to := strings.TrimSpace(ob.To)
		if from == "" || to == "" || from == to {
			return MultilateralNettingPlan{}, fmt.Errorf("mincostflow: obligation %d has invalid endpoints (%q -> %q)", i, ob.From, ob.To)
		}
		if ob.AmountMinor <= 0 {
			return MultilateralNettingPlan{}, fmt.Errorf("mincostflow: obligation %d amount_minor (%d) must be > 0", i, ob.AmountMinor)
		}
		var ok bool
		grossMinor, ok = checkedAdd64(grossMinor, ob.AmountMinor)
		if !ok {
			return MultilateralNettingPlan{}, fmt.Errorf("mincostflow: gross obligation minor sum overflow")
		}
		pSet[from] = struct{}{}
		pSet[to] = struct{}{}
	}

	for i, c := range corridors {
		from := strings.TrimSpace(c.From)
		to := strings.TrimSpace(c.To)
		if from == "" || to == "" || from == to {
			return MultilateralNettingPlan{}, fmt.Errorf("mincostflow: corridor %d has invalid endpoints (%q -> %q)", i, c.From, c.To)
		}
		if c.CapacityMinor < 0 {
			return MultilateralNettingPlan{}, fmt.Errorf("mincostflow: corridor %d capacity_minor (%d) must be >= 0", i, c.CapacityMinor)
		}
		if c.FundingCostBps < 0 {
			return MultilateralNettingPlan{}, fmt.Errorf("mincostflow: corridor %d funding_cost_bps (%d) must be >= 0", i, c.FundingCostBps)
		}
		pSet[from] = struct{}{}
		pSet[to] = struct{}{}
	}

	participants := make([]string, 0, len(pSet))
	for p := range pSet {
		participants = append(participants, p)
	}
	sort.Strings(participants)
	pIdx := make(map[string]int, len(participants))
	for idx, p := range participants {
		pIdx[p] = idx
	}

	pCount := len(participants)
	grossMat := make([][]int64, pCount)
	for i := range grossMat {
		grossMat[i] = make([]int64, pCount)
	}
	for _, ob := range obligations {
		u := pIdx[strings.TrimSpace(ob.From)]
		v := pIdx[strings.TrimSpace(ob.To)]
		grossMat[u][v] += ob.AmountMinor
	}
	extCycles := extractExtinguishedCyclesDeterministic(participants, grossMat)

	// Pure minimum-cost circulation formulation on P participant nodes + 1 Central RTGS Clearing Hub (node P):
	//   1. Mandatory reverse obligation arcs: To -> From with Lower = AmountMinor, Upper = AmountMinor, Cost = 0.
	//      At every participant node u, circulation conservation enforces:
	//        SettlementOutflow(u) - SettlementInflow(u) == GrossPayable(u) - GrossReceivable(u).
	//   2. Bilateral CreditLineCorridor arcs: From -> To with [0, CapacityMinor] and Cost = FundingCostBps.
	//   3. Central RTGS Nostro pay-in arcs: u -> Hub with [0, GrossObligationMinor] and Cost = nostroFundingCostBps,
	//      and RTGS settlement receipt arcs: Hub -> u with [0, GrossObligationMinor] and Cost = 0.
	hub := pCount
	numNodes := pCount + 1
	arcs := make([]CostScalingArc, 0, len(obligations)+len(corridors)+2*pCount)

	for _, ob := range obligations {
		u := pIdx[strings.TrimSpace(ob.From)]
		v := pIdx[strings.TrimSpace(ob.To)]
		arcs = append(arcs, CostScalingArc{
			From:  v,
			To:    u,
			Lower: ob.AmountMinor,
			Upper: ob.AmountMinor,
			Cost:  0,
		})
	}

	corridorArcStart := len(arcs)
	for _, c := range corridors {
		u := pIdx[strings.TrimSpace(c.From)]
		v := pIdx[strings.TrimSpace(c.To)]
		arcs = append(arcs, CostScalingArc{
			From:  u,
			To:    v,
			Lower: 0,
			Upper: c.CapacityMinor,
			Cost:  c.FundingCostBps,
		})
	}

	nostroPayInStart := len(arcs)
	for u := 0; u < pCount; u++ {
		arcs = append(arcs, CostScalingArc{
			From:  u,
			To:    hub,
			Lower: 0,
			Upper: grossMinor,
			Cost:  nostroFundingCostBps,
		})
	}
	nostroPayOutStart := len(arcs)
	for u := 0; u < pCount; u++ {
		arcs = append(arcs, CostScalingArc{
			From:  hub,
			To:    u,
			Lower: 0,
			Upper: grossMinor,
			Cost:  0,
		})
	}

	rep, err := SolveCostScalingCirculation(CostScalingConfig{
		NumNodes: numNodes,
		Arcs:     arcs,
		Alpha:    2,
	})
	if err != nil {
		return MultilateralNettingPlan{}, err
	}

	var creditSettledMinor, nostroSettledMinor int64
	var transfers []NetSettlementTransfer

	for i, c := range corridors {
		f := rep.ArcFlows[corridorArcStart+i]
		if f <= 0 {
			continue
		}
		creditSettledMinor += f
		fcMinor, err := roundBpsCostMinorHalfEven(f, c.FundingCostBps)
		if err != nil {
			return MultilateralNettingPlan{}, err
		}
		transfers = append(transfers, NetSettlementTransfer{
			From:             strings.TrimSpace(c.From),
			To:               strings.TrimSpace(c.To),
			Channel:          "CREDIT_CORRIDOR",
			CorridorID:       strings.TrimSpace(c.CorridorID),
			AmountMinor:      f,
			FundingCostBps:   c.FundingCostBps,
			FundingCostMinor: fcMinor,
		})
	}

	type hubLeg struct {
		idx int
		amt int64
	}
	var payers, payees []hubLeg
	for u := 0; u < pCount; u++ {
		fIn := rep.ArcFlows[nostroPayInStart+u]
		if fIn > 0 {
			nostroSettledMinor += fIn
			payers = append(payers, hubLeg{idx: u, amt: fIn})
		}
		fOut := rep.ArcFlows[nostroPayOutStart+u]
		if fOut > 0 {
			payees = append(payees, hubLeg{idx: u, amt: fOut})
		}
	}

	pi, pj := 0, 0
	for pi < len(payers) && pj < len(payees) {
		take := payers[pi].amt
		if payees[pj].amt < take {
			take = payees[pj].amt
		}
		fcMinor, err := roundBpsCostMinorHalfEven(take, nostroFundingCostBps)
		if err != nil {
			return MultilateralNettingPlan{}, err
		}
		transfers = append(transfers, NetSettlementTransfer{
			From:             participants[payers[pi].idx],
			To:               participants[payees[pj].idx],
			Channel:          "RTGS_NOSTRO",
			AmountMinor:      take,
			FundingCostBps:   nostroFundingCostBps,
			FundingCostMinor: fcMinor,
		})
		payers[pi].amt -= take
		payees[pj].amt -= take
		if payers[pi].amt == 0 {
			pi++
		}
		if payees[pj].amt == 0 {
			pj++
		}
	}

	survivingMinor := creditSettledMinor + nostroSettledMinor
	extinguishedMinor := grossMinor - survivingMinor
	if extinguishedMinor < 0 {
		extinguishedMinor = 0
	}

	compNum := new(big.Int).Mul(big.NewInt(extinguishedMinor), big.NewInt(10_000))
	compDen := big.NewInt(grossMinor)
	compQuo, compRem := new(big.Int).QuoRem(compNum, compDen, new(big.Int))
	twoCompRem := new(big.Int).Lsh(compRem, 1)
	if twoCompRem.Cmp(compDen) > 0 || (twoCompRem.Cmp(compDen) == 0 && compQuo.Bit(0) == 1) {
		compQuo.Add(compQuo, big.NewInt(1))
	}
	compressionBps := compQuo.Int64()

	grossCostMinor, err := roundBpsCostMinorHalfEven(grossMinor, nostroFundingCostBps)
	if err != nil {
		return MultilateralNettingPlan{}, err
	}
	optCostMinor, err := roundBigDiv10000HalfEven(big.NewInt(rep.MinTotalCost))
	if err != nil {
		return MultilateralNettingPlan{}, err
	}
	savedMinor := grossCostMinor - optCostMinor

	return MultilateralNettingPlan{
		Participants:              participants,
		GrossObligationMinor:      grossMinor,
		ExtinguishedMinor:         extinguishedMinor,
		SurvivingSettlementMinor:  survivingMinor,
		CreditLineSettledMinor:    creditSettledMinor,
		NostroRTGSSettledMinor:    nostroSettledMinor,
		CompressionBps:            compressionBps,
		NostroFundingCostBps:      nostroFundingCostBps,
		GrossFundingCostMinor:     grossCostMinor,
		OptimizedFundingCostMinor: optCostMinor,
		FundingCostSavedMinor:     savedMinor,
		ExtinguishedCycles:        extCycles,
		SurvivingTransfers:        transfers,
		CirculationReport:         rep,
	}, nil
}
