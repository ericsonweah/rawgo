// Package kleincyclecanceling implements Morton Klein's (Management Science 14(3):205-210,
// 1967) Primal Negative-Cycle Canceling & Dual Complementary-Slackness Minimum-Cost Flow
// Solver and Certifier.
//
// PrimitiveOrdinal = 606 (Wave 96). Zero external or sibling RawGo dependencies.
package kleincyclecanceling

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
)

const (
	PrimitiveOrdinal = 606
	AlgorithmName    = "klein-primal-negative-cycle-canceling-1967"
)

var (
	ErrInvalidNetwork     = errors.New("kleincyclecanceling: invalid network specification")
	ErrInfeasibleDemand   = errors.New("kleincyclecanceling: required flow exceeds source-sink cut capacity")
	ErrUnboundedNegCycle  = errors.New("kleincyclecanceling: cycle cancellation iteration cap exceeded")
)

// ArcSpec defines a directed capacitated arc with signed unit cost.
type ArcSpec struct {
	ID       string `json:"id"`
	From     int    `json:"from"`
	To       int    `json:"to"`
	Capacity int64  `json:"capacity"`
	Cost     int64  `json:"cost"`
}

// ArcFlowSolution records optimal primal flow and reduced cost on one arc.
type ArcFlowSolution struct {
	ID          string `json:"id"`
	From        int    `json:"from"`
	To          int    `json:"to"`
	Flow        int64  `json:"flow"`
	Capacity    int64  `json:"capacity"`
	Cost        int64  `json:"cost"`
	ReducedCost int64  `json:"reduced_cost"`
}

// KleinCycleCancelingSpec configures a minimum-cost s-t flow problem & budget gate.
type KleinCycleCancelingSpec struct {
	TopologyName string    `json:"topology_name"`
	NodeCount    int       `json:"node_count"`
	Source       int       `json:"source"`
	Sink         int       `json:"sink"`
	RequiredFlow int64     `json:"required_flow"`
	WarnCostCap  int64     `json:"warn_cost_cap"`
	HardCostCap  int64     `json:"hard_cost_cap"`
	Arcs         []ArcSpec `json:"arcs"`
}

// KleinCycleCancelingReport certifies primal feasibility, monotone cycle-canceling descent,
// and exact dual complementary slackness.
type KleinCycleCancelingReport struct {
	ProofID                         string            `json:"proof_id"`
	TopologyName                    string            `json:"topology_name"`
	PrimitiveOrdinal                int               `json:"primitive_ordinal"`
	Algorithm                       string            `json:"algorithm"`
	NodeCount                       int               `json:"node_count"`
	ArcCount                        int               `json:"arc_count"`
	RequiredFlow                    int64             `json:"required_flow"`
	DeliveredFlow                   int64             `json:"delivered_flow"`
	InitialFeasibleCost             int64             `json:"initial_feasible_cost"`
	MinimumTotalCost                int64             `json:"minimum_total_cost"`
	WarnCostCap                     int64             `json:"warn_cost_cap"`
	HardCostCap                     int64             `json:"hard_cost_cap"`
	NegativeCyclesCanceled          int               `json:"negative_cycles_canceled"`
	NegativeResidualCyclesRemaining int               `json:"negative_residual_cycles_remaining"`
	CostMonotonicityVerified        bool              `json:"cost_monotonicity_verified"`
	PrimalConservationVerified      bool              `json:"primal_conservation_verified"`
	DualComplementarySlacknessOK    bool              `json:"dual_complementary_slackness_ok"`
	NodePotentials                  []int64           `json:"node_potentials"`
	ArcFlows                        []ArcFlowSolution `json:"arc_flows"`
	GateKleinCycleSafe              bool              `json:"gate_klein_cycle_safe"`
	Verdict                         string            `json:"verdict"`
	ProofDigestSHA256               string            `json:"proof_digest_sha256"`
}

type resEdge struct {
	to      int
	rev     int
	cap     int64
	cost    int64
	origIdx int // >= 0 for forward arc, -1 for reverse residual arc
}

// PresetKleinCycleCancelingSpec returns canonical backbone transit presets for Wave 96.
func PresetKleinCycleCancelingSpec(preset, topologyName string) KleinCycleCancelingSpec {
	if topologyName == "" {
		topologyName = "spine-klein-606th"
	}
	// Notice the deliberate expensive shortest-hop arc (0->4 cost 65) vs cheaper 3-hop paths
	// so Edmonds-Karp Phase I picks the short expensive path first and Klein Phase II cancels
	// genuine negative-cost residual cycles down to the global optimum!
	arcs := []ArcSpec{
		{ID: "edge-iad-direct", From: 0, To: 4, Capacity: 20, Cost: 65},
		{ID: "edge-iad-ord", From: 0, To: 1, Capacity: 25, Cost: 12},
		{ID: "edge-iad-fra", From: 0, To: 2, Capacity: 25, Cost: 16},
		{ID: "spine-ord-fra", From: 1, To: 2, Capacity: 15, Cost: 3},
		{ID: "spine-ord-ams", From: 1, To: 3, Capacity: 20, Cost: 14},
		{ID: "spine-fra-ams", From: 2, To: 3, Capacity: 25, Cost: 10},
		{ID: "egress-ams-sink", From: 3, To: 4, Capacity: 35, Cost: 11},
		{ID: "egress-fra-sink", From: 2, To: 4, Capacity: 20, Cost: 22},
	}
	warnCap := int64(1950)
	hardCap := int64(2200)
	reqFlow := int64(40)
	switch preset {
	case "margin_klein_tariff_warn":
		warnCap = 1420
		hardCap = 2200
	case "choke_klein_cost_breach":
		warnCap = 1200
		hardCap = 1400
	}
	return KleinCycleCancelingSpec{
		TopologyName: topologyName,
		NodeCount:    5,
		Source:       0,
		Sink:         4,
		RequiredFlow: reqFlow,
		WarnCostCap:  warnCap,
		HardCostCap:  hardCap,
		Arcs:         arcs,
	}
}

// CertifyKleinCycleCanceling solves the minimum-cost flow via Edmonds-Karp Phase I + Klein (1967)
// primal negative-cycle canceling Phase II + Bellman-Ford dual potential slackness certification.
func CertifyKleinCycleCanceling(spec KleinCycleCancelingSpec) (*KleinCycleCancelingReport, error) {
	n := spec.NodeCount
	if n < 2 || spec.Source < 0 || spec.Source >= n || spec.Sink < 0 || spec.Sink >= n || spec.Source == spec.Sink || spec.RequiredFlow < 0 || len(spec.Arcs) == 0 {
		return nil, ErrInvalidNetwork
	}
	adj := make([][]resEdge, n)
	for idx, a := range spec.Arcs {
		if a.From < 0 || a.From >= n || a.To < 0 || a.To >= n || a.Capacity < 0 {
			return nil, ErrInvalidNetwork
		}
		fwdIdx := len(adj[a.From])
		revIdx := len(adj[a.To])
		if a.From == a.To {
			revIdx++
		}
		adj[a.From] = append(adj[a.From], resEdge{to: a.To, rev: revIdx, cap: a.Capacity, cost: a.Cost, origIdx: idx})
		adj[a.To] = append(adj[a.To], resEdge{to: a.From, rev: fwdIdx, cap: 0, cost: -a.Cost, origIdx: -1})
	}

	// Phase I: Edmonds-Karp BFS shortest-hop augmenting paths to establish primal feasibility.
	var delivered int64
	parentNode := make([]int, n)
	parentEdge := make([]int, n)
	queue := make([]int, 0, n)

	for delivered < spec.RequiredFlow {
		for i := range parentNode {
			parentNode[i] = -1
		}
		parentNode[spec.Source] = spec.Source
		queue = queue[:0]
		queue = append(queue, spec.Source)
		for head := 0; head < len(queue) && parentNode[spec.Sink] == -1; head++ {
			u := queue[head]
			for ei, e := range adj[u] {
				if e.cap > 0 && parentNode[e.to] == -1 {
					parentNode[e.to] = u
					parentEdge[e.to] = ei
					queue = append(queue, e.to)
				}
			}
		}
		if parentNode[spec.Sink] == -1 {
			return nil, ErrInfeasibleDemand
		}
		aug := spec.RequiredFlow - delivered
		for v := spec.Sink; v != spec.Source; v = parentNode[v] {
			u := parentNode[v]
			e := adj[u][parentEdge[v]]
			if e.cap < aug {
				aug = e.cap
			}
		}
		for v := spec.Sink; v != spec.Source; v = parentNode[v] {
			u := parentNode[v]
			ei := parentEdge[v]
			rev := adj[u][ei].rev
			adj[u][ei].cap -= aug
			adj[v][rev].cap += aug
		}
		delivered += aug
	}

	computeTotalCost := func() int64 {
		var tot int64
		for u := 0; u < n; u++ {
			for _, e := range adj[u] {
				if e.origIdx >= 0 {
					used := spec.Arcs[e.origIdx].Capacity - e.cap
					tot += used * e.cost
				}
			}
		}
		return tot
	}

	initialCost := computeTotalCost()
	curCost := initialCost
	monotoneOK := true
	cyclesCanceled := 0

	// Phase II: Klein (1967) Primal Negative-Cost Residual Cycle Canceling.
	dist := make([]int64, n)
	bfParentU := make([]int, n)
	bfParentE := make([]int, n)
	visited := make([]int, n)

	const maxIter = 100000
	for iter := 0; iter < maxIter; iter++ {
		for i := 0; i < n; i++ {
			dist[i] = 0
			bfParentU[i] = -1
			bfParentE[i] = -1
		}
		lastRelaxed := -1
		for pass := 0; pass < n; pass++ {
			lastRelaxed = -1
			for u := 0; u < n; u++ {
				for ei, e := range adj[u] {
					if e.cap <= 0 {
						continue
					}
					if cand := dist[u] + e.cost; cand < dist[e.to] {
						dist[e.to] = cand
						bfParentU[e.to] = u
						bfParentE[e.to] = ei
						lastRelaxed = e.to
					}
				}
			}
			if lastRelaxed == -1 {
				break
			}
		}
		if lastRelaxed == -1 {
			break
		}
		if iter == maxIter-1 {
			return nil, ErrUnboundedNegCycle
		}

		// Step back n times to guarantee landing inside a negative residual cycle.
		enter := lastRelaxed
		for step := 0; step < n; step++ {
			enter = bfParentU[enter]
		}
		for i := range visited {
			visited[i] = 0
		}
		type cycArc struct{ u, ei int }
		var revPath []cycArc
		cur := enter
		for visited[cur] == 0 {
			visited[cur] = 1
			pu := bfParentU[cur]
			pei := bfParentE[cur]
			revPath = append(revPath, cycArc{u: pu, ei: pei})
			cur = pu
		}
		// Trim any stem before cur so cycle is simple.
		var cycle []cycArc
		for i := 0; i < len(revPath); i++ {
			cycle = append(cycle, revPath[i])
			if adj[revPath[i].u][revPath[i].ei].to == cur && i > 0 {
				// Wait: revPath walks backwards: revPath[0] ends at enter, revPath[i].u is predecessor.
			}
		}
		// Re-extract exact simple cycle ending/starting at `cur`:
		cycle = cycle[:0]
		walk := cur
		for {
			pu := bfParentU[walk]
			pei := bfParentE[walk]
			cycle = append(cycle, cycArc{u: pu, ei: pei})
			walk = pu
			if walk == cur {
				break
			}
		}

		var bottleneck int64 = math.MaxInt64
		var cycCost int64
		for _, ca := range cycle {
			e := adj[ca.u][ca.ei]
			if e.cap < bottleneck {
				bottleneck = e.cap
			}
			cycCost += e.cost
		}
		if bottleneck <= 0 || cycCost >= 0 {
			monotoneOK = false
			break
		}
		for _, ca := range cycle {
			rev := adj[ca.u][ca.ei].rev
			to := adj[ca.u][ca.ei].to
			adj[ca.u][ca.ei].cap -= bottleneck
			adj[to][rev].cap += bottleneck
		}
		nextCost := computeTotalCost()
		if nextCost >= curCost {
			monotoneOK = false
		}
		curCost = nextCost
		cyclesCanceled++
	}

	// Phase III: Dual Node Potentials & Complementary Slackness Verification.
	// Final Bellman-Ford pass gave dist[v] <= dist[u] + cost(u, v) for all residual arcs r_f(u, v) > 0,
	// so setting pi[u] = dist[u] guarantees reducedCost(u, v) = cost(u, v) + pi[u] - pi[v] >= 0!
	potentials := make([]int64, n)
	copy(potentials, dist)

	dualOK := true
	negRemaining := 0
	for u := 0; u < n; u++ {
		for _, e := range adj[u] {
			if e.cap > 0 {
				rc := e.cost + potentials[u] - potentials[e.to]
				if rc < 0 {
					dualOK = false
					negRemaining++
				}
			}
		}
	}

	// Verify primal flow conservation and build ArcFlows in original arc order.
	netExcess := make([]int64, n)
	solutions := make([]ArcFlowSolution, len(spec.Arcs))
	primalOK := delivered == spec.RequiredFlow
	for u := 0; u < n; u++ {
		for _, e := range adj[u] {
			if e.origIdx >= 0 {
				orig := spec.Arcs[e.origIdx]
				f := orig.Capacity - e.cap
				if f < 0 || f > orig.Capacity {
					primalOK = false
				}
				netExcess[orig.From] += f
				netExcess[orig.To] -= f
				rc := orig.Cost + potentials[orig.From] - potentials[orig.To]
				id := orig.ID
				if id == "" {
					id = fmt.Sprintf("arc-%02d", e.origIdx+1)
				}
				solutions[e.origIdx] = ArcFlowSolution{
					ID:          id,
					From:        orig.From,
					To:          orig.To,
					Flow:        f,
					Capacity:    orig.Capacity,
					Cost:        orig.Cost,
					ReducedCost: rc,
				}
			}
		}
	}
	for v := 0; v < n; v++ {
		switch v {
		case spec.Source:
			if netExcess[v] != delivered {
				primalOK = false
			}
		case spec.Sink:
			if netExcess[v] != -delivered {
				primalOK = false
			}
		default:
			if netExcess[v] != 0 {
				primalOK = false
			}
		}
	}

	topo := spec.TopologyName
	if topo == "" {
		topo = "spine-klein-606th"
	}

	verdict := "KLEIN_CYCLE_OPTIMAL"
	safe := primalOK && dualOK && monotoneOK && negRemaining == 0
	if !safe || (spec.HardCostCap > 0 && curCost > spec.HardCostCap) {
		verdict = "KLEIN_CYCLE_COST_BREACH"
		safe = false
	} else if spec.WarnCostCap > 0 && curCost > spec.WarnCostCap {
		verdict = "KLEIN_CYCLE_TARIFF_WARN"
		safe = false
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s|%d|%d|%d|%d|%d|%d|%t|%t|%t|%s",
		topo, PrimitiveOrdinal, n, len(spec.Arcs), delivered, curCost, cyclesCanceled, primalOK, dualOK, monotoneOK, verdict)
	digest := hex.EncodeToString(h.Sum(nil))

	return &KleinCycleCancelingReport{
		ProofID:                         "kcc_" + digest[:16],
		TopologyName:                    topo,
		PrimitiveOrdinal:                PrimitiveOrdinal,
		Algorithm:                       AlgorithmName,
		NodeCount:                       n,
		ArcCount:                        len(spec.Arcs),
		RequiredFlow:                    spec.RequiredFlow,
		DeliveredFlow:                   delivered,
		InitialFeasibleCost:             initialCost,
		MinimumTotalCost:                curCost,
		WarnCostCap:                     spec.WarnCostCap,
		HardCostCap:                     spec.HardCostCap,
		NegativeCyclesCanceled:          cyclesCanceled,
		NegativeResidualCyclesRemaining: negRemaining,
		CostMonotonicityVerified:        monotoneOK,
		PrimalConservationVerified:      primalOK,
		DualComplementarySlacknessOK:    dualOK,
		NodePotentials:                  potentials,
		ArcFlows:                        solutions,
		GateKleinCycleSafe:              safe,
		Verdict:                         verdict,
		ProofDigestSHA256:               digest,
	}, nil
}
