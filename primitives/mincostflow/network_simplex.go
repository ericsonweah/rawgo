package mincostflow

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/networksimplex
// (Cunningham Strongly-Feasible Spanning-Tree Network Simplex minimum-cost circulation solver).

import "fmt"

// CirculationArc specifies a directed arc u -> v with lower/upper capacity bounds and signed cost.
type CirculationArc struct {
	From  int   `json:"from"`
	To    int   `json:"to"`
	Lower int64 `json:"lower"`
	Upper int64 `json:"upper"`
	Cost  int64 `json:"cost"`
}

// NetworkSimplexReport summarizes a Strongly-Feasible Spanning-Tree Network Simplex solve in primitives/mincostflow.
type NetworkSimplexReport struct {
	NumNodes                       int     `json:"num_nodes"`
	Pivots                         int     `json:"pivots"`
	PrimalMinCost                  int64   `json:"primal_min_cost"`
	DualMaxObjective               int64   `json:"dual_max_objective"`
	Potentials                     []int64 `json:"potentials"`
	ArcFlows                       []int64 `json:"arc_flows"`
	FlowConservationVerified       bool    `json:"flow_conservation_verified"`
	ComplementarySlacknessVerified bool    `json:"complementary_slackness_verified"`
	StrongDualityZeroGapVerified   bool    `json:"strong_duality_zero_gap_verified"`
}

// SolveNetworkSimplexCirculation solves general minimum-cost flow/circulation with lower bounds,
// multi-source/sink supplies, and signed (possibly negative) arc costs via Cunningham's Network Simplex.
func SolveNetworkSimplexCirculation(numNodes int, supplies []int64, arcs []CirculationArc) (NetworkSimplexReport, error) {
	if numNodes < 1 || len(supplies) != numNodes {
		return NetworkSimplexReport{}, fmt.Errorf("mincostflow: invalid numNodes=%d or supplies len=%d", numNodes, len(supplies))
	}
	var sumB int64
	for _, b := range supplies {
		sumB += b
	}
	if sumB != 0 {
		return NetworkSimplexReport{}, fmt.Errorf("mincostflow: unbalanced supplies sum=%d", sumB)
	}

	const (
		nsLower = 0
		nsUpper = 1
		nsBasic = 2
	)
	type nsArc struct {
		from, to int
		cap      int64
		flow     int64
		cost     int64
		state    int
	}

	m := len(arcs)
	sb := make([]int64, numNodes+1)
	copy(sb, supplies)
	sArcs := make([]nsArc, m+numNodes)
	var maxCost, sumCap int64
	abs64 := func(x int64) int64 {
		if x < 0 {
			return -x
		}
		return x
	}
	for i, a := range arcs {
		if a.From < 0 || a.From >= numNodes || a.To < 0 || a.To >= numNodes || a.Lower > a.Upper {
			return NetworkSimplexReport{}, fmt.Errorf("mincostflow: invalid arc %d", i)
		}
		cs := a.Upper - a.Lower
		sArcs[i] = nsArc{from: a.From, to: a.To, cap: cs, cost: a.Cost, state: nsLower}
		sb[a.From] -= a.Lower
		sb[a.To] += a.Lower
		if abs64(a.Cost) > maxCost {
			maxCost = abs64(a.Cost)
		}
		sumCap += cs
	}
	var totB int64
	for v := 0; v < numNodes; v++ {
		totB += abs64(sb[v])
	}
	infCap := sumCap + totB + 1
	bigM := int64(numNodes+1)*maxCost + 1
	root := numNodes
	for v := 0; v < numNodes; v++ {
		if sb[v] >= 0 {
			sArcs[m+v] = nsArc{from: v, to: root, cap: infCap, flow: sb[v], cost: bigM, state: nsBasic}
		} else {
			sArcs[m+v] = nsArc{from: root, to: v, cap: infCap, flow: -sb[v], cost: bigM, state: nsBasic}
		}
	}

	totN := numNodes + 1
	tAdj := make([][]int, totN)
	par := make([]int, totN)
	parArc := make([]int, totN)
	dep := make([]int, totN)
	pi := make([]int64, totN)

	rebuild := func() {
		for i := range tAdj {
			tAdj[i] = tAdj[i][:0]
		}
		for eid, e := range sArcs {
			if e.state == nsBasic {
				tAdj[e.from] = append(tAdj[e.from], eid)
				if e.from != e.to {
					tAdj[e.to] = append(tAdj[e.to], eid)
				}
			}
		}
		for i := 0; i < totN; i++ {
			par[i], parArc[i], dep[i], pi[i] = -1, -1, 0, 0
		}
		vis := make([]bool, totN)
		q := []int{root}
		vis[root] = true
		for h := 0; h < len(q); h++ {
			u := q[h]
			for _, eid := range tAdj[u] {
				e := sArcs[eid]
				nb := e.to
				if nb == u {
					nb = e.from
				}
				if vis[nb] {
					continue
				}
				vis[nb] = true
				par[nb] = u
				parArc[nb] = eid
				dep[nb] = dep[u] + 1
				if e.from == u {
					pi[nb] = pi[u] + e.cost
				} else {
					pi[nb] = pi[u] - e.cost
				}
				q = append(q, nb)
			}
		}
	}
	rebuild()

	pivots := 0
	for {
		inEid := -1
		var bestViol int64
		for eid, e := range sArcs {
			if e.state == nsBasic || e.cap == 0 || e.from == e.to {
				continue
			}
			rc := e.cost + pi[e.from] - pi[e.to]
			var v int64
			if e.state == nsLower && rc < 0 {
				v = -rc
			} else if e.state == nsUpper && rc > 0 {
				v = rc
			}
			if v > bestViol {
				bestViol = v
				inEid = eid
			}
		}
		if inEid < 0 {
			break
		}
		eIn := sArcs[inEid]
		p, q := eIn.from, eIn.to
		if eIn.state == nsUpper {
			p, q = eIn.to, eIn.from
		}
		var pathP, pathQ []int
		u, v := p, q
		for dep[u] > dep[v] {
			pathP = append(pathP, parArc[u])
			u = par[u]
		}
		for dep[v] > dep[u] {
			pathQ = append(pathQ, parArc[v])
			v = par[v]
		}
		for u != v {
			pathP = append(pathP, parArc[u])
			pathQ = append(pathQ, parArc[v])
			u = par[u]
			v = par[v]
		}
		type step struct {
			eid int
			fwd bool
		}
		var cyc []step
		cur := u
		for i := len(pathP) - 1; i >= 0; i-- {
			aid := pathP[i]
			fwd := sArcs[aid].from == cur
			if fwd {
				cur = sArcs[aid].to
			} else {
				cur = sArcs[aid].from
			}
			cyc = append(cyc, step{aid, fwd})
		}
		cyc = append(cyc, step{inEid, eIn.from == p})
		cur = q
		for _, aid := range pathQ {
			fwd := sArcs[aid].from == cur
			if fwd {
				cur = sArcs[aid].to
			} else {
				cur = sArcs[aid].from
			}
			cyc = append(cyc, step{aid, fwd})
		}
		var delta int64 = -1
		lPos := -1
		for idx, st := range cyc {
			a := sArcs[st.eid]
			rem := a.flow
			if st.fwd {
				rem = a.cap - a.flow
			}
			if delta < 0 || rem <= delta {
				delta = rem
				lPos = idx
			}
		}
		if delta > 0 {
			for _, st := range cyc {
				if st.fwd {
					sArcs[st.eid].flow += delta
				} else {
					sArcs[st.eid].flow -= delta
				}
			}
		}
		pivots++
		lst := cyc[lPos]
		if lst.eid == inEid {
			if sArcs[inEid].state == nsLower {
				sArcs[inEid].state = nsUpper
			} else {
				sArcs[inEid].state = nsLower
			}
		} else {
			sArcs[inEid].state = nsBasic
			if lst.fwd {
				sArcs[lst.eid].state = nsUpper
			} else {
				sArcs[lst.eid].state = nsLower
			}
			rebuild()
		}
	}

	for v := 0; v < numNodes; v++ {
		if sArcs[m+v].flow != 0 {
			return NetworkSimplexReport{}, fmt.Errorf("mincostflow: infeasible circulation")
		}
	}

	flows := make([]int64, m)
	bal := make([]int64, numNodes)
	var primal, dualB int64
	csOK := true
	for i, a := range arcs {
		f := sArcs[i].flow + a.Lower
		flows[i] = f
		primal += a.Cost * f
		bal[a.From] += f
		bal[a.To] -= f
		rc := a.Cost + pi[a.From] - pi[a.To]
		if (f > a.Lower && rc > 0) || (f < a.Upper && rc < 0) {
			csOK = false
		}
		if rc > 0 {
			dualB += a.Lower * rc
		} else if rc < 0 {
			dualB += a.Upper * rc
		}
	}
	fcOK := true
	var dualS int64
	for v := 0; v < numNodes; v++ {
		if bal[v] != supplies[v] {
			fcOK = false
		}
		dualS -= supplies[v] * pi[v]
	}
	dual := dualS + dualB
	return NetworkSimplexReport{
		NumNodes:                       numNodes,
		Pivots:                         pivots,
		PrimalMinCost:                  primal,
		DualMaxObjective:               dual,
		Potentials:                     append([]int64(nil), pi[:numNodes]...),
		ArcFlows:                       flows,
		FlowConservationVerified:       fcOK,
		ComplementarySlacknessVerified: csOK,
		StrongDualityZeroGapVerified:   primal == dual,
	}, nil
}
