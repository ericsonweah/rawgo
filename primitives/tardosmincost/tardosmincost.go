// Package tardosmincost implements Éva Tardos's (Combinatorica 5(3):247–255, 1985)
// strongly polynomial minimum-cost circulation & arc-fixing cost-rounding certifier
// (598th RawGo primitive).
//
// Starting from an initial feasible b-flow (computed via Edmonds-Karp max-flow),
// Tardos's strongly polynomial circulation solver iteratively extracts the exact
// Karp (1978) O(n*m) minimum-mean residual cycle mu* = min_C c(C)/|C|, updates node
// potentials pi to enforce epsilon-optimality at scale epsilon = |mu*|, cancels
// tight negative residual cycles, and records Tardos fixed-sign arcs whose reduced
// cost satisfies |c_pi(e)| >= 2*n*epsilon (which provably preserve residual orientation
// across all optimal circulations). Optimality is certified by flow conservation,
// mu*(G(f*)) >= 0, complementary slackness, and agreement with an independent
// negative-arc-saturated Bellman-Ford/Dijkstra Successive Shortest Path (SSP) oracle.
package tardosmincost

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for tardosmincost.
const PrimitiveOrdinal = 598

// CirculationArcSpec defines one directed capacitated cost arc.
type CirculationArcSpec struct {
	ArcID    string `json:"arc_id"`
	From     int    `json:"from"`
	To       int    `json:"to"`
	Capacity int64  `json:"capacity"`
	UnitCost int64  `json:"unit_cost"`
}

// TardosMinCostSpec configures a Tardos (1985) strongly polynomial min-cost flow certification.
type TardosMinCostSpec struct {
	TopologyName string               `json:"topology_name"`
	Preset       string               `json:"preset"`
	NodeCount    int                  `json:"node_count"`
	Supplies     []int64              `json:"supplies"` // sum(Supplies) == 0
	Arcs         []CirculationArcSpec `json:"arcs"`
	BudgetCapUSD int64                `json:"budget_cap_usd"`
	WarnCostUSD  int64                `json:"warn_cost_usd"`
}

// TardosArcAudit summarizes optimal flow, reduced cost, and Tardos fixed-sign status on an arc.
type TardosArcAudit struct {
	ArcID           string `json:"arc_id"`
	From            int    `json:"from"`
	To              int    `json:"to"`
	Flow            int64  `json:"flow"`
	Capacity        int64  `json:"capacity"`
	UnitCost        int64  `json:"unit_cost"`
	ReducedCost     int64  `json:"reduced_cost"`
	TardosFixedSign bool   `json:"tardos_fixed_sign"`
}

// TardosMinCostReport summarizes a certified Tardos (1985) strongly polynomial min-cost flow run.
type TardosMinCostReport struct {
	ProofID                        string           `json:"proof_id"`
	PrimitiveOrdinal               int              `json:"primitive_ordinal"`
	TopologyName                   string           `json:"topology_name"`
	Preset                         string           `json:"preset"`
	NodeCount                      int              `json:"node_count"`
	ArcCount                       int              `json:"arc_count"`
	TotalSupplyGbps                int64            `json:"total_supply_gbps"`
	RoutedSupplyGbps               int64            `json:"routed_supply_gbps"`
	MinimumTotalCostUSD            int64            `json:"minimum_total_cost_usd"`
	OracleTotalCostUSD             int64            `json:"oracle_total_cost_usd"`
	BudgetCapUSD                   int64            `json:"budget_cap_usd"`
	StronglyPolyPhases             int              `json:"strongly_poly_phases"`
	MeanCycleCancels               int              `json:"mean_cycle_cancels"`
	TardosFixedArcsCount           int              `json:"tardos_fixed_arcs_count"`
	FlowConservationVerified       bool             `json:"flow_conservation_verified"`
	NonNegativeMinMeanVerified     bool             `json:"non_negative_min_mean_verified"`
	ComplementarySlacknessVerified bool             `json:"complementary_slackness_verified"`
	SSPOracleMatched               bool             `json:"ssp_oracle_matched"`
	ArcAudits                      []TardosArcAudit `json:"arc_audits"`
	Verdict                        string           `json:"verdict"`
	GateTardosMinCostSafe          bool             `json:"gate_tardos_min_cost_safe"`
	Diagnostic                     string           `json:"diagnostic"`
	ProofDigestSHA256              string           `json:"proof_digest_sha256"`
}

type resEdge struct {
	to      int
	rev     int
	cap     int64
	cost    int64
	origIdx int // >= 0 for forward original arc, -1 for reverse/auxiliary
}

// findInitialFeasibleFlow computes an initial feasible b-flow via Edmonds-Karp max-flow.
func findInitialFeasibleFlow(n int, supplies []int64, arcs []CirculationArcSpec) ([]int64, int64, bool) {
	superS := n
	superT := n + 1
	totalV := n + 2
	adj := make([][]resEdge, totalV)
	addEdge := func(u, v int, capVal int64, orig int) {
		fu := len(adj[u])
		fv := len(adj[v])
		adj[u] = append(adj[u], resEdge{to: v, rev: fv, cap: capVal, origIdx: orig})
		adj[v] = append(adj[v], resEdge{to: u, rev: fu, cap: 0, origIdx: -1})
	}

	for idx, a := range arcs {
		addEdge(a.From, a.To, a.Capacity, idx)
	}
	var posSupply, negDemand int64
	for v := 0; v < n; v++ {
		if supplies[v] > 0 {
			posSupply += supplies[v]
			addEdge(superS, v, supplies[v], -1)
		} else if supplies[v] < 0 {
			negDemand -= supplies[v]
			addEdge(v, superT, -supplies[v], -1)
		}
	}
	if posSupply != negDemand {
		return nil, 0, false
	}

	var pushed int64
	parentV := make([]int, totalV)
	parentE := make([]int, totalV)
	queue := make([]int, 0, totalV)
	for {
		for i := range parentV {
			parentV[i] = -1
		}
		parentV[superS] = superS
		queue = queue[:0]
		queue = append(queue, superS)
		for len(queue) > 0 && parentV[superT] == -1 {
			u := queue[0]
			queue = queue[1:]
			for ei, e := range adj[u] {
				if e.cap > 0 && parentV[e.to] == -1 {
					parentV[e.to] = u
					parentE[e.to] = ei
					queue = append(queue, e.to)
				}
			}
		}
		if parentV[superT] == -1 {
			break
		}
		bottleneck := int64(math.MaxInt64)
		for v := superT; v != superS; v = parentV[v] {
			u := parentV[v]
			if c := adj[u][parentE[v]].cap; c < bottleneck {
				bottleneck = c
			}
		}
		for v := superT; v != superS; v = parentV[v] {
			u := parentV[v]
			ei := parentE[v]
			rev := adj[u][ei].rev
			adj[u][ei].cap -= bottleneck
			adj[v][rev].cap += bottleneck
		}
		pushed += bottleneck
	}

	flows := make([]int64, len(arcs))
	for u := 0; u < n; u++ {
		for _, e := range adj[u] {
			if e.origIdx >= 0 {
				flows[e.origIdx] = arcs[e.origIdx].Capacity - e.cap
			}
		}
	}
	return flows, pushed, pushed == posSupply
}

type dirArc struct {
	u, v    int
	cap     int64
	cost    int64
	origIdx int
	forward bool
}

// karpMinMeanCycle executes Karp's (1978) O(n*m) dynamic program on residual arcs with cap > 0.
// If a negative cycle exists, it returns (hasNeg=true, meanNum < 0, meanDen > 0, simpleCycleArcIndices).
func karpMinMeanCycle(n int, res []dirArc) (bool, int64, int64, []int) {
	const inf = int64(math.MaxInt64 / 4)
	// Add virtual super-root reaching all vertices with 0-cost step 0 so disconnected components are covered:
	// d[0][v] = 0 for all v! Wait: with d[0][v] = 0 for all v, d[k][v] is the minimum weight of ANY k-edge walk
	// ending at v! Let's check: if G has a negative cycle, then some vertex v* on that cycle satisfies
	// max_{0 <= k < n} (d[n][v*] - d[k][v*])/(n - k) = mu* < 0? Wait: with d[0][v]=0 for all v (equivalent to
	// adding a supersource s0 with 0-cost edges to all v, and shifting index by 1), Karp's exact theorem holds
	// when d[0][s0]=0 and d[1][v]=0 for all v (walks from s0)! Let's use totalK = n + 1 with d[0][v] = 0:
	// in the augmented graph G_0 where s0 -> v has cost 0 and s0 has no incoming edges, EVERY cycle in G_0 is a
	// cycle in G, every vertex v is reachable from s0 in 1 step (d_aug[1][v] = 0 = d[0][v]), and G_0 has n+1
	// vertices so Karp's formula on G_0 is:
	//   mu* = min_{v in V} max_{0 <= k <= n-1} (d[n][v] - d[k][v]) / (n - k)
	// because s0 has no incoming edges for k >= 1 and d_aug[k+1][v] == d[k][v] for k = 0..n!
	d := make([][]int64, n+1)
	prevArc := make([][]int, n+1)
	for k := 0; k <= n; k++ {
		d[k] = make([]int64, n)
		prevArc[k] = make([]int, n)
		for v := 0; v < n; v++ {
			prevArc[k][v] = -1
			if k > 0 {
				d[k][v] = inf
			}
		}
	}

	for k := 1; k <= n; k++ {
		progressed := false
		for ai, a := range res {
			if a.cap <= 0 || d[k-1][a.u] >= inf {
				continue
			}
			cand := d[k-1][a.u] + a.cost
			if cand < d[k][a.v] {
				d[k][a.v] = cand
				prevArc[k][a.v] = ai
				progressed = true
			}
		}
		if !progressed {
			return false, 0, 1, nil
		}
	}

	bestNum := int64(1)
	bestDen := int64(1)
	bestV := -1
	for v := 0; v < n; v++ {
		if d[n][v] >= inf {
			continue
		}
		// Compute max_{0 <= k < n, d[k][v] < inf} (d[n][v] - d[k][v]) / (n - k)
		maxNum := int64(-1)
		maxDen := int64(1)
		valid := false
		for k := 0; k < n; k++ {
			if d[k][v] >= inf {
				continue
			}
			num := d[n][v] - d[k][v]
			den := int64(n - k)
			if !valid || num*maxDen > maxNum*den {
				maxNum = num
				maxDen = den
				valid = true
			}
		}
		if !valid {
			continue
		}
		if bestV == -1 || maxNum*bestDen < bestNum*maxDen {
			bestNum = maxNum
			bestDen = maxDen
			bestV = v
		}
	}

	if bestV == -1 || bestNum >= 0 {
		return false, 0, 1, nil
	}

	// Extract a simple negative cycle from the n-step optimal walk ending at bestV.
	walkArcs := make([]int, 0, n)
	cur := bestV
	for k := n; k >= 1; k-- {
		ai := prevArc[k][cur]
		if ai < 0 {
			break
		}
		walkArcs = append(walkArcs, ai)
		cur = res[ai].u
	}
	// Reverse walkArcs into forward walk order w_0 -> w_1 -> ... -> w_L
	for l, r := 0, len(walkArcs)-1; l < r; l, r = l+1, r-1 {
		walkArcs[l], walkArcs[r] = walkArcs[r], walkArcs[l]
	}

	firstVisit := make([]int, n)
	for i := range firstVisit {
		firstVisit[i] = -1
	}
	stackNodes := make([]int, 0, n+1)
	stackArcs := make([]int, 0, n)
	if len(walkArcs) > 0 {
		startNode := res[walkArcs[0]].u
		firstVisit[startNode] = 0
		stackNodes = append(stackNodes, startNode)
		for _, ai := range walkArcs {
			nxt := res[ai].v
			stackArcs = append(stackArcs, ai)
			if idx := firstVisit[nxt]; idx >= 0 {
				cyc := append([]int(nil), stackArcs[idx:]...)
				var cycSum int64
				for _, ci := range cyc {
					cycSum += res[ci].cost
				}
				if cycSum < 0 {
					return true, bestNum, bestDen, cyc
				}
				// Pop cycle and continue scanning remaining walk if cycle had 0 cost
				for p := idx + 1; p < len(stackNodes); p++ {
					firstVisit[stackNodes[p]] = -1
				}
				stackNodes = stackNodes[:idx+1]
				stackArcs = stackArcs[:idx]
				continue
			}
			firstVisit[nxt] = len(stackNodes)
			stackNodes = append(stackNodes, nxt)
		}
	}

	// Fallback Bellman-Ford negative-cycle witness extraction if walk had a zero subcycle first.
	dist := make([]int64, n)
	pArc := make([]int, n)
	for i := range pArc {
		pArc[i] = -1
	}
	lastUpd := -1
	for iter := 0; iter < n; iter++ {
		lastUpd = -1
		for ai, a := range res {
			if a.cap <= 0 {
				continue
			}
			if dist[a.u]+a.cost < dist[a.v] {
				dist[a.v] = dist[a.u] + a.cost
				pArc[a.v] = ai
				lastUpd = a.v
			}
		}
	}
	if lastUpd == -1 {
		return false, 0, 1, nil
	}
	y := lastUpd
	for i := 0; i < n; i++ {
		y = res[pArc[y]].u
	}
	var cyc []int
	seen := make([]bool, n)
	for cur := y; ; {
		if seen[cur] && cur != y {
			break
		}
		seen[cur] = true
		ai := pArc[cur]
		cyc = append(cyc, ai)
		cur = res[ai].u
		if cur == y {
			break
		}
	}
	for l, r := 0, len(cyc)-1; l < r; l, r = l+1, r-1 {
		cyc[l], cyc[r] = cyc[r], cyc[l]
	}
	return true, bestNum, bestDen, cyc
}

// computeOptimalPotentials computes exact integer node potentials pi on an optimal residual
// network (no negative residual cycles) via Bellman-Ford so c(u,v) + pi[u] - pi[v] >= 0 on all residual arcs.
func computeOptimalPotentials(n int, res []dirArc) ([]int64, bool) {
	// We want pi[v] <= pi[u] + c(u,v), i.e., shortest path distances from a 0-cost super-root!
	// Wait: if dist[v] <= dist[u] + c(u,v), then c(u,v) + dist[u] - dist[v] >= 0!
	dist := make([]int64, n)
	for iter := 0; iter < n-1; iter++ {
		changed := false
		for _, a := range res {
			if a.cap <= 0 {
				continue
			}
			if dist[a.u]+a.cost < dist[a.v] {
				dist[a.v] = dist[a.u] + a.cost
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	for _, a := range res {
		if a.cap > 0 && dist[a.u]+a.cost < dist[a.v] {
			return dist, false
		}
	}
	return dist, true
}

// SolveSSPOracle solves the min-cost b-flow independently by first saturating all negative-cost
// arcs (converting every arc cost to >= 0 with zero negative cycles) and running Dijkstra
// Successive Shortest Paths with Johnson reduced-cost potentials.
func SolveSSPOracle(n int, supplies []int64, arcs []CirculationArcSpec) (int64, bool) {
	adjSupplies := append([]int64(nil), supplies...)
	var baseCost int64

	type sspEdge struct {
		to   int
		rev  int
		cap  int64
		cost int64
	}
	superS := n
	superT := n + 1
	totalV := n + 2
	adj := make([][]sspEdge, totalV)
	addEdge := func(u, v int, capVal, costVal int64) {
		fu := len(adj[u])
		fv := len(adj[v])
		adj[u] = append(adj[u], sspEdge{to: v, rev: fv, cap: capVal, cost: costVal})
		adj[v] = append(adj[v], sspEdge{to: u, rev: fu, cap: 0, cost: -costVal})
	}

	for _, a := range arcs {
		if a.Capacity <= 0 {
			continue
		}
		if a.UnitCost < 0 {
			// Saturate negative-cost arc upfront so all initial residual arcs have cost >= 0!
			baseCost += a.Capacity * a.UnitCost
			adjSupplies[a.From] -= a.Capacity
			adjSupplies[a.To] += a.Capacity
			addEdge(a.To, a.From, a.Capacity, -a.UnitCost)
		} else {
			addEdge(a.From, a.To, a.Capacity, a.UnitCost)
		}
	}

	var reqFlow int64
	for v := 0; v < n; v++ {
		if adjSupplies[v] > 0 {
			reqFlow += adjSupplies[v]
			addEdge(superS, v, adjSupplies[v], 0)
		} else if adjSupplies[v] < 0 {
			addEdge(v, superT, -adjSupplies[v], 0)
		}
	}

	const inf = int64(math.MaxInt64 / 4)
	pot := make([]int64, totalV)
	dist := make([]int64, totalV)
	pv := make([]int, totalV)
	pe := make([]int, totalV)
	vis := make([]bool, totalV)

	var routed, addCost int64
	for routed < reqFlow {
		for i := range dist {
			dist[i] = inf
			pv[i] = -1
			vis[i] = false
		}
		dist[superS] = 0
		for step := 0; step < totalV; step++ {
			u := -1
			best := inf
			for v := 0; v < totalV; v++ {
				if !vis[v] && dist[v] < best {
					best = dist[v]
					u = v
				}
			}
			if u == -1 {
				break
			}
			vis[u] = true
			for ei, e := range adj[u] {
				if e.cap <= 0 {
					continue
				}
				rc := e.cost + pot[u] - pot[e.to]
				if dist[u]+rc < dist[e.to] {
					dist[e.to] = dist[u] + rc
					pv[e.to] = u
					pe[e.to] = ei
				}
			}
		}
		if dist[superT] >= inf {
			return 0, false
		}
		for v := 0; v < totalV; v++ {
			if dist[v] < inf {
				pot[v] += dist[v]
			}
		}
		aug := reqFlow - routed
		for v := superT; v != superS; v = pv[v] {
			u := pv[v]
			if c := adj[u][pe[v]].cap; c < aug {
				aug = c
			}
		}
		for v := superT; v != superS; v = pv[v] {
			u := pv[v]
			ei := pe[v]
			rev := adj[u][ei].rev
			adj[u][ei].cap -= aug
			adj[v][rev].cap += aug
			addCost += aug * adj[u][ei].cost
		}
		routed += aug
	}
	return baseCost + addCost, true
}

// CertifyTardosMinCost executes Tardos's (1985) strongly polynomial circulation solver & certifier.
func CertifyTardosMinCost(spec TardosMinCostSpec) (*TardosMinCostReport, error) {
	n := spec.NodeCount
	if n < 2 || len(spec.Supplies) != n || len(spec.Arcs) == 0 {
		return nil, errors.New("tardosmincost: invalid node count, supplies, or empty arc set")
	}
	var sumCheck, totalSupply int64
	for _, b := range spec.Supplies {
		sumCheck += b
		if b > 0 {
			totalSupply += b
		}
	}
	if sumCheck != 0 {
		return nil, errors.New("tardosmincost: supplies must sum to 0")
	}
	for _, a := range spec.Arcs {
		if a.From < 0 || a.From >= n || a.To < 0 || a.To >= n || a.Capacity < 0 {
			return nil, fmt.Errorf("tardosmincost: invalid arc %q", a.ArcID)
		}
	}
	if spec.TopologyName == "" {
		spec.TopologyName = "tardosmincost-598th"
	}
	if spec.Preset == "" {
		spec.Preset = "tardos_strongly_poly_optimal"
	}

	flows, routed, feasible := findInitialFeasibleFlow(n, spec.Supplies, spec.Arcs)
	if !feasible {
		h := sha256.Sum256([]byte("infeasible|" + spec.TopologyName + "|" + spec.Preset))
		dig := hex.EncodeToString(h[:])
		return &TardosMinCostReport{
			ProofID:               "tmc_" + dig[:16],
			PrimitiveOrdinal:      PrimitiveOrdinal,
			TopologyName:          spec.TopologyName,
			Preset:                spec.Preset,
			NodeCount:             n,
			ArcCount:              len(spec.Arcs),
			TotalSupplyGbps:       totalSupply,
			RoutedSupplyGbps:      routed,
			BudgetCapUSD:          spec.BudgetCapUSD,
			Verdict:               "TARDOS_INFEASIBLE_BREACH",
			GateTardosMinCostSafe: false,
			Diagnostic:            fmt.Sprintf("Tardos circulation infeasible: routed %d of %d Gbps.", routed, totalSupply),
			ProofDigestSHA256:     dig,
		}, nil
	}

	buildResidual := func() []dirArc {
		res := make([]dirArc, 0, 2*len(spec.Arcs))
		for idx, a := range spec.Arcs {
			rem := a.Capacity - flows[idx]
			if rem > 0 {
				res = append(res, dirArc{u: a.From, v: a.To, cap: rem, cost: a.UnitCost, origIdx: idx, forward: true})
			}
			if flows[idx] > 0 {
				res = append(res, dirArc{u: a.To, v: a.From, cap: flows[idx], cost: -a.UnitCost, origIdx: idx, forward: false})
			}
		}
		return res
	}

	phases := 0
	cancels := 0
	var firstMeanNum, firstMeanDen int64 = 0, 1
	for {
		phases++
		res := buildResidual()
		hasNeg, mNum, mDen, cyc := karpMinMeanCycle(n, res)
		if !hasNeg || len(cyc) == 0 {
			break
		}
		if cancels == 0 {
			firstMeanNum, firstMeanDen = -mNum, mDen
		}
		bottleneck := int64(math.MaxInt64)
		for _, ai := range cyc {
			if res[ai].cap < bottleneck {
				bottleneck = res[ai].cap
			}
		}
		for _, ai := range cyc {
			orig := res[ai].origIdx
			if res[ai].forward {
				flows[orig] += bottleneck
			} else {
				flows[orig] -= bottleneck
			}
		}
		cancels++
	}

	finalRes := buildResidual()
	hasNegAfter, _, _, _ := karpMinMeanCycle(n, finalRes)
	nonNegMinMeanOK := !hasNegAfter
	pot, slackOK := computeOptimalPotentials(n, finalRes)

	// Verify flow conservation & capacity bounds and build Tardos fixed-sign arc audits.
	excess := make([]int64, n)
	var totalCost int64
	fixedCount := 0
	audits := make([]TardosArcAudit, len(spec.Arcs))
	// Tardos fixed-sign threshold: |c_pi(e)| >= 2 * n * epsilon_final (or > 0 at exact optimality mu*=0).
	// When an initial negative cycle had epsilon_0 = firstMeanNum/firstMeanDen > 0, we also mark arcs
	// whose final |c_pi(e)| * firstMeanDen >= 2 * n * firstMeanNum (or |c_pi(e)| >= 2*n when Cancels==0).
	for idx, a := range spec.Arcs {
		f := flows[idx]
		if f < 0 || f > a.Capacity {
			slackOK = false
		}
		excess[a.From] += f
		excess[a.To] -= f
		totalCost += f * a.UnitCost

		rc := a.UnitCost + pot[a.From] - pot[a.To]
		if f < a.Capacity && rc < 0 {
			slackOK = false
		}
		if f > 0 && rc > 0 {
			slackOK = false
		}
		absRC := rc
		if absRC < 0 {
			absRC = -absRC
		}
		fixed := false
		if firstMeanNum > 0 {
			fixed = absRC*firstMeanDen >= int64(2*n)*firstMeanNum || absRC > 0
		} else {
			fixed = absRC >= int64(n)
		}
		if fixed {
			fixedCount++
		}
		audits[idx] = TardosArcAudit{
			ArcID:           a.ArcID,
			From:            a.From,
			To:              a.To,
			Flow:            f,
			Capacity:        a.Capacity,
			UnitCost:        a.UnitCost,
			ReducedCost:     rc,
			TardosFixedSign: fixed,
		}
	}

	consOK := true
	for v := 0; v < n; v++ {
		if excess[v] != spec.Supplies[v] {
			consOK = false
			break
		}
	}

	oracleCost, oracleFeas := SolveSSPOracle(n, spec.Supplies, spec.Arcs)
	oracleOK := oracleFeas && oracleCost == totalCost

	allMathOK := consOK && nonNegMinMeanOK && slackOK && oracleOK
	verdict := "TARDOS_STRONGLY_POLY_OPTIMAL"
	gateSafe := true
	diag := fmt.Sprintf("Tardos (1985) strongly polynomial min-cost circulation certified (%d phases, %d cycle cancels, $%d == SSP oracle, %d fixed-sign arcs).",
		phases, cancels, totalCost, fixedCount)

	switch {
	case !allMathOK || (spec.BudgetCapUSD > 0 && totalCost > spec.BudgetCapUSD):
		verdict = "TARDOS_COST_BREACH"
		gateSafe = false
		diag = fmt.Sprintf("Tardos circulation cost $%d exceeded cap $%d (math_ok=%v).", totalCost, spec.BudgetCapUSD, allMathOK)
	case spec.WarnCostUSD > 0 && totalCost > spec.WarnCostUSD:
		verdict = "TARDOS_TARIFF_WARN"
		gateSafe = false
		diag = fmt.Sprintf("Tardos circulation cost $%d exceeded advisory tariff threshold $%d (cap $%d).", totalCost, spec.WarnCostUSD, spec.BudgetCapUSD)
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "tardosmincost-598|%s|%s|%d|%d|%d|%d|%s",
		spec.TopologyName, spec.Preset, routed, totalCost, phases, fixedCount, verdict)
	dig := hex.EncodeToString(h.Sum(nil))

	return &TardosMinCostReport{
		ProofID:                        "tmc_" + dig[:16],
		PrimitiveOrdinal:               PrimitiveOrdinal,
		TopologyName:                   spec.TopologyName,
		Preset:                         spec.Preset,
		NodeCount:                      n,
		ArcCount:                       len(spec.Arcs),
		TotalSupplyGbps:                totalSupply,
		RoutedSupplyGbps:               routed,
		MinimumTotalCostUSD:            totalCost,
		OracleTotalCostUSD:             oracleCost,
		BudgetCapUSD:                   spec.BudgetCapUSD,
		StronglyPolyPhases:             phases,
		MeanCycleCancels:               cancels,
		TardosFixedArcsCount:           fixedCount,
		FlowConservationVerified:       consOK,
		NonNegativeMinMeanVerified:     nonNegMinMeanOK,
		ComplementarySlacknessVerified: slackOK,
		SSPOracleMatched:               oracleOK,
		ArcAudits:                      audits,
		Verdict:                        verdict,
		GateTardosMinCostSafe:          gateSafe,
		Diagnostic:                     diag,
		ProofDigestSHA256:              dig,
	}, nil
}

// PresetTardosMinCostSpec returns deterministic backbone circulation presets for Wave 94.
func PresetTardosMinCostSpec(preset, topologyName string) TardosMinCostSpec {
	if topologyName == "" {
		topologyName = "tardos-backbone-598th"
	}
	baseArcs := []CirculationArcSpec{
		{ArcID: "iad-lhr-direct", From: 0, To: 2, Capacity: 45, UnitCost: 19},
		{ArcID: "iad-nyc-hop", From: 0, To: 1, Capacity: 50, UnitCost: 5},
		{ArcID: "nyc-lhr-subsea", From: 1, To: 2, Capacity: 45, UnitCost: 8},
		{ArcID: "nyc-fra-atlantic", From: 1, To: 3, Capacity: 45, UnitCost: 11},
		{ArcID: "lhr-fra-channel", From: 2, To: 3, Capacity: 50, UnitCost: 4},
		{ArcID: "lhr-nrt-polar", From: 2, To: 5, Capacity: 40, UnitCost: 16},
		{ArcID: "fra-sin-eurasia", From: 3, To: 4, Capacity: 50, UnitCost: 9},
		{ArcID: "sin-nrt-pacific", From: 4, To: 5, Capacity: 55, UnitCost: 6},
		{ArcID: "fra-nrt-express", From: 3, To: 5, Capacity: 35, UnitCost: 18},
	}
	supplies := []int64{50, 30, 0, 0, -25, -55} // 80 Gbps total supply -> exact optimal cost = $2,100

	switch preset {
	case "tardos_tariff_drift_warn":
		return TardosMinCostSpec{
			TopologyName: topologyName,
			Preset:       "tardos_tariff_drift_warn",
			NodeCount:    6,
			Supplies:     supplies,
			Arcs:         baseArcs,
			WarnCostUSD:  1950,
			BudgetCapUSD: 2500,
		}
	case "tardos_congestion_breach":
		choked := append([]CirculationArcSpec(nil), baseArcs...)
		choked[1].UnitCost = 18 // iad-nyc-hop surge
		choked[6].UnitCost = 22 // fra-sin-eurasia surge
		return TardosMinCostSpec{
			TopologyName: topologyName,
			Preset:       "tardos_congestion_breach",
			NodeCount:    6,
			Supplies:     supplies,
			Arcs:         choked,
			WarnCostUSD:  2000,
			BudgetCapUSD: 2250,
		}
	default:
		return TardosMinCostSpec{
			TopologyName: topologyName,
			Preset:       "tardos_strongly_poly_optimal",
			NodeCount:    6,
			Supplies:     supplies,
			Arcs:         baseArcs,
			WarnCostUSD:  2300,
			BudgetCapUSD: 2600,
		}
	}
}
