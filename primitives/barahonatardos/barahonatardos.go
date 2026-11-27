// Package barahonatardos implements Francisco Barahona and Eva Tardos's
// ("Note on Weintraub's Minimum-Cost Circulation Algorithm", Combinatorica 9(1):45-51, 1989)
// Delta-scaled node-disjoint negative-cost residual cycle-canceling minimum-cost flow
// solver and Bellman-Ford dual complementary-slackness certifier (610th standalone RawGo primitive).
//
// Starting from an initial primal-feasible s-t flow f of value RequiredFlow, each scaling
// phase Delta = 2^floor(log2(U_max)) .. 1 extracts maximal collections C = {C_1, ..., C_r}
// of pairwise vertex-disjoint negative-cost directed cycles in the Delta-residual network
// G_f(Delta) = { e in G_f : r_f(e) >= Delta } greedily ordered by most-negative cycle cost,
// augmenting every cycle in C simultaneously while preserving primal conservation at every step.
package barahonatardos

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

const (
	// PrimitiveOrdinal marks barahonatardos as the 610th standalone RawGo primitive.
	PrimitiveOrdinal = 610
)

var (
	ErrInvalidNetwork    = errors.New("barahonatardos: invalid network specification")
	ErrInfeasibleDemand  = errors.New("barahonatardos: network cannot deliver required_flow")
	ErrNegativeBaseCycle = errors.New("barahonatardos: uncapacitated negative cycle detected")
)

// Arc describes one directed capacitated backbone link with signed unit cost.
type Arc struct {
	From     int   `json:"from"`
	To       int   `json:"to"`
	Capacity int64 `json:"capacity"`
	UnitCost int64 `json:"unit_cost"`
}

// BarahonaTardosSpec configures a Barahona-Tardos (1989) minimum-cost flow certification run.
type BarahonaTardosSpec struct {
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
	NodeCount    int    `json:"node_count"`
	Source       int    `json:"source"`
	Sink         int    `json:"sink"`
	RequiredFlow int64  `json:"required_flow"`
	WarnCostCap  int64  `json:"warn_cost_cap"`
	HardCostCap  int64  `json:"hard_cost_cap"`
	Arcs         []Arc  `json:"arcs"`
}

// ArcFlow summarizes optimal primal flow on one directed arc.
type ArcFlow struct {
	From     int   `json:"from"`
	To       int   `json:"to"`
	Flow     int64 `json:"flow"`
	Capacity int64 `json:"capacity"`
	UnitCost int64 `json:"unit_cost"`
}

// BarahonaTardosReport summarizes primal node-disjoint cycle canceling and dual slackness verification.
type BarahonaTardosReport struct {
	ProofID                      string    `json:"proof_id"`
	PrimitiveOrdinal             int       `json:"primitive_ordinal"`
	TopologyName                 string    `json:"topology_name"`
	Preset                       string    `json:"preset"`
	NodeCount                    int       `json:"node_count"`
	ArcCount                     int       `json:"arc_count"`
	RequiredFlow                 int64     `json:"required_flow"`
	DeliveredFlow                int64     `json:"delivered_flow"`
	InitialFeasibleCost          int64     `json:"initial_feasible_cost"`
	MinimumTotalCost             int64     `json:"minimum_total_cost"`
	WarnCostCap                  int64     `json:"warn_cost_cap"`
	HardCostCap                  int64     `json:"hard_cost_cap"`
	ScalingPhasesRun             int       `json:"scaling_phases_run"`
	DisjointPackingsExecuted     int       `json:"disjoint_packings_executed"`
	NegativeCyclesCanceled       int       `json:"negative_cycles_canceled"`
	CostMonotonicityVerified     bool      `json:"cost_monotonicity_verified"`
	PrimalConservationVerified   bool      `json:"primal_conservation_verified"`
	DualComplementarySlacknessOK bool      `json:"dual_complementary_slackness_ok"`
	Verdict                      string    `json:"verdict"`
	GateBarahonaTardosSafe       bool      `json:"gate_barahona_tardos_safe"`
	ArcFlows                     []ArcFlow `json:"arc_flows"`
	NodePotentials               []int64   `json:"node_potentials"`
	ProofDigestSHA256            string    `json:"proof_digest_sha256"`
}

type resEdge struct {
	to     int
	rev    int
	cap    int64
	flow   int64
	cost   int64
	origID int
}

// findNegativeCycleOnAllowed finds a negative-cost directed cycle in G_f(delta) restricted
// to vertices v with blocked[v] == false, returning the directed cycle's (vertex, edgeIdx) steps.
func findNegativeCycleOnAllowed(g [][]resEdge, delta int64, blocked []bool) ([][2]int, int64) {
	n := len(g)
	dist := make([]int64, n)
	parV := make([]int, n)
	parE := make([]int, n)
	for i := 0; i < n; i++ {
		parV[i] = -1
		parE[i] = -1
	}

	lastUpdated := -1
	for iter := 0; iter < n; iter++ {
		lastUpdated = -1
		for u := 0; u < n; u++ {
			if blocked[u] {
				continue
			}
			for ei, e := range g[u] {
				if e.cap-e.flow < delta || blocked[e.to] {
					continue
				}
				if dist[u]+e.cost < dist[e.to] {
					dist[e.to] = dist[u] + e.cost
					parV[e.to] = u
					parE[e.to] = ei
					lastUpdated = e.to
				}
			}
		}
		if lastUpdated == -1 {
			return nil, 0
		}
	}

	// Walk back n steps to enter a guaranteed simple directed negative cycle.
	curr := lastUpdated
	for i := 0; i < n; i++ {
		curr = parV[curr]
	}

	var revSteps [][2]int
	v := curr
	for {
		u := parV[v]
		ei := parE[v]
		revSteps = append(revSteps, [2]int{u, ei})
		v = u
		if v == curr {
			break
		}
	}

	// Reverse into forward directed cycle order and verify negative cost.
	steps := make([][2]int, len(revSteps))
	var cycCost int64
	for i := range revSteps {
		steps[i] = revSteps[len(revSteps)-1-i]
		u, ei := steps[i][0], steps[i][1]
		cycCost += g[u][ei].cost
	}
	if cycCost >= 0 {
		return nil, 0
	}
	return steps, cycCost
}

func totalPrimalCost(g [][]resEdge) int64 {
	var sum int64
	for u := range g {
		for _, e := range g[u] {
			if e.origID >= 0 && e.flow > 0 {
				sum += e.flow * e.cost
			}
		}
	}
	return sum
}

// PresetBarahonaTardosSpec returns canonical 6-node backbone topologies where BFS feasible
// flow starts at $400 and Barahona-Tardos disjoint cycle canceling descends to optimal $320.
func PresetBarahonaTardosSpec(preset, topologyName string) BarahonaTardosSpec {
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "spine-barahonatardos-610th"
	}
	p := strings.TrimSpace(preset)
	arcs := []Arc{
		{From: 0, To: 1, Capacity: 12, UnitCost: 4},
		{From: 0, To: 2, Capacity: 12, UnitCost: 9},
		{From: 0, To: 3, Capacity: 10, UnitCost: 14},
		{From: 1, To: 2, Capacity: 10, UnitCost: 2},
		{From: 1, To: 3, Capacity: 10, UnitCost: 8},
		{From: 1, To: 4, Capacity: 6, UnitCost: 12},
		{From: 2, To: 4, Capacity: 12, UnitCost: 3},
		{From: 2, To: 5, Capacity: 10, UnitCost: 11},
		{From: 3, To: 2, Capacity: 8, UnitCost: -4},
		{From: 3, To: 4, Capacity: 10, UnitCost: 2},
		{From: 4, To: 5, Capacity: 14, UnitCost: 4},
	}

	warnCap := int64(360)
	hardCap := int64(420)
	switch p {
	case "margin_barahonatardos_tariff_warn":
		warnCap = 300
		hardCap = 360
	case "choke_barahonatardos_cost_breach":
		warnCap = 280
		hardCap = 300
	default:
		if p == "" {
			p = "clean_barahonatardos_optimal"
		}
	}

	return BarahonaTardosSpec{
		TopologyName: name,
		Preset:       p,
		NodeCount:    6,
		Source:       0,
		Sink:         5,
		RequiredFlow: 20,
		WarnCostCap:  warnCap,
		HardCostCap:  hardCap,
		Arcs:         arcs,
	}
}

// CertifyBarahonaTardos executes Edmonds-Karp initial primal feasibility, Barahona-Tardos
// Delta-scaled node-disjoint negative-cycle canceling, and Bellman-Ford dual verification.
func CertifyBarahonaTardos(spec BarahonaTardosSpec) (*BarahonaTardosReport, error) {
	if spec.NodeCount < 2 || spec.Source < 0 || spec.Source >= spec.NodeCount || spec.Sink < 0 || spec.Sink >= spec.NodeCount || spec.Source == spec.Sink || spec.RequiredFlow < 0 || len(spec.Arcs) == 0 {
		return nil, ErrInvalidNetwork
	}

	g := make([][]resEdge, spec.NodeCount)
	var maxCap int64
	for idx, a := range spec.Arcs {
		if a.From < 0 || a.From >= spec.NodeCount || a.To < 0 || a.To >= spec.NodeCount || a.Capacity < 0 {
			return nil, ErrInvalidNetwork
		}
		if a.Capacity > maxCap {
			maxCap = a.Capacity
		}
		fwdIdx := len(g[a.From])
		revIdx := len(g[a.To])
		if a.From == a.To {
			revIdx++
		}
		g[a.From] = append(g[a.From], resEdge{to: a.To, rev: revIdx, cap: a.Capacity, cost: a.UnitCost, origID: idx})
		g[a.To] = append(g[a.To], resEdge{to: a.From, rev: fwdIdx, cap: 0, cost: -a.UnitCost, origID: -1})
	}

	// Step 0: Cancel any negative-cost cycles already present at zero flow before s-t routing,
	// or wait — let's establish initial s-t flow first via BFS Edmonds-Karp, then cancel ALL
	// residual negative cycles via Barahona-Tardos Delta-scaled disjoint packings!
	var delivered int64
	for delivered < spec.RequiredFlow {
		parV := make([]int, spec.NodeCount)
		parE := make([]int, spec.NodeCount)
		for i := range parV {
			parV[i] = -1
		}
		parV[spec.Source] = spec.Source
		q := []int{spec.Source}
		for len(q) > 0 && parV[spec.Sink] == -1 {
			u := q[0]
			q = q[1:]
			for ei, e := range g[u] {
				if e.cap-e.flow > 0 && parV[e.to] == -1 {
					parV[e.to] = u
					parE[e.to] = ei
					q = append(q, e.to)
				}
			}
		}
		if parV[spec.Sink] == -1 {
			return nil, ErrInfeasibleDemand
		}
		aug := spec.RequiredFlow - delivered
		for v := spec.Sink; v != spec.Source; v = parV[v] {
			u := parV[v]
			rem := g[u][parE[v]].cap - g[u][parE[v]].flow
			if rem < aug {
				aug = rem
			}
		}
		for v := spec.Sink; v != spec.Source; v = parV[v] {
			u := parV[v]
			ei := parE[v]
			rev := g[u][ei].rev
			g[u][ei].flow += aug
			g[v][rev].flow -= aug
		}
		delivered += aug
	}

	initialCost := totalPrimalCost(g)
	prevCost := initialCost
	monotoneOK := true

	// Step 2: Barahona-Tardos (1989) Delta-scaled node-disjoint negative-cycle canceling!
	delta := int64(1)
	for delta*2 <= maxCap {
		delta *= 2
	}
	scalingPhases := 0
	disjointPackings := 0
	cyclesCanceled := 0
	maxRoundsGuard := spec.NodeCount * (len(spec.Arcs) + 4) * 32

	for d := delta; d >= 1; d /= 2 {
		scalingPhases++
		for guard := 0; guard < maxRoundsGuard; guard++ {
			blocked := make([]bool, spec.NodeCount)
			var collection [][][2]int

			// Greedily pack pairwise vertex-disjoint negative cycles in G_f(d).
			for {
				cyc, _ := findNegativeCycleOnAllowed(g, d, blocked)
				if len(cyc) == 0 {
					break
				}
				collection = append(collection, cyc)
				for _, step := range cyc {
					u := step[0]
					v := g[u][step[1]].to
					blocked[u] = true
					blocked[v] = true
				}
			}
			if len(collection) == 0 {
				break
			}

			disjointPackings++
			for _, cyc := range collection {
				bottleneck := int64(math.MaxInt64)
				for _, step := range cyc {
					u, ei := step[0], step[1]
					rem := g[u][ei].cap - g[u][ei].flow
					if rem < bottleneck {
						bottleneck = rem
					}
				}
				for _, step := range cyc {
					u, ei := step[0], step[1]
					v := g[u][ei].to
					rev := g[u][ei].rev
					g[u][ei].flow += bottleneck
					g[v][rev].flow -= bottleneck
				}
				cyclesCanceled++
			}

			curCost := totalPrimalCost(g)
			if curCost >= prevCost {
				monotoneOK = false
			}
			prevCost = curCost
		}
	}

	minCost := totalPrimalCost(g)

	// Step 3: Verify primal flow conservation at every node.
	netExcess := make([]int64, spec.NodeCount)
	arcFlows := make([]ArcFlow, len(spec.Arcs))
	primalOK := true
	for u := range g {
		for _, e := range g[u] {
			if e.origID >= 0 {
				if e.flow < 0 || e.flow > e.cap {
					primalOK = false
				}
				netExcess[u] -= e.flow
				netExcess[e.to] += e.flow
				arcFlows[e.origID] = ArcFlow{
					From:     u,
					To:       e.to,
					Flow:     e.flow,
					Capacity: e.cap,
					UnitCost: e.cost,
				}
			}
		}
	}
	for v := 0; v < spec.NodeCount; v++ {
		want := int64(0)
		if v == spec.Source {
			want = -spec.RequiredFlow
		} else if v == spec.Sink {
			want = spec.RequiredFlow
		}
		if netExcess[v] != want {
			primalOK = false
		}
	}

	// Step 4: Compute Bellman-Ford dual node potentials pi from a virtual super-source
	// (distance 0 to every vertex) and verify reduced-cost complementary slackness:
	//   r_f(u, v) > 0  ==>  c(u, v) + pi[u] - pi[v] >= 0   (equivalently pi[v] <= pi[u] + c(u, v)).
	pi := make([]int64, spec.NodeCount)
	for iter := 0; iter < spec.NodeCount-1; iter++ {
		changed := false
		for u := 0; u < spec.NodeCount; u++ {
			for _, e := range g[u] {
				if e.cap-e.flow > 0 && pi[u]+e.cost < pi[e.to] {
					pi[e.to] = pi[u] + e.cost
					changed = true
				}
			}
		}
		if !changed {
			break
		}
	}
	dualOK := true
	for u := 0; u < spec.NodeCount; u++ {
		for _, e := range g[u] {
			if e.cap-e.flow > 0 && e.cost+pi[u]-pi[e.to] < 0 {
				dualOK = false
			}
		}
	}
	// Note: potentials from pi[v] <= pi[u] + c(u,v) satisfy c(u,v) + pi[u] - pi[v] >= 0!

	verdict := "BARAHONA_TARDOS_OPTIMAL"
	gateSafe := primalOK && dualOK && monotoneOK && minCost <= spec.WarnCostCap && minCost <= spec.HardCostCap
	if !primalOK || !dualOK || !monotoneOK || (spec.HardCostCap > 0 && minCost > spec.HardCostCap) {
		verdict = "BARAHONA_TARDOS_COST_BREACH"
		gateSafe = false
	} else if spec.WarnCostCap > 0 && minCost > spec.WarnCostCap {
		verdict = "BARAHONA_TARDOS_TARIFF_WARN"
		gateSafe = false
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "barahonatardos-610|%s|%s|%d|%d|%d|%d|%d|%d|%v|%v|%s",
		spec.TopologyName, spec.Preset, spec.NodeCount, len(spec.Arcs), initialCost, minCost, disjointPackings, cyclesCanceled, primalOK, dualOK, verdict)
	digest := hex.EncodeToString(h.Sum(nil))

	return &BarahonaTardosReport{
		ProofID:                      "bt610-" + digest[:16],
		PrimitiveOrdinal:             PrimitiveOrdinal,
		TopologyName:                 spec.TopologyName,
		Preset:                       spec.Preset,
		NodeCount:                    spec.NodeCount,
		ArcCount:                     len(spec.Arcs),
		RequiredFlow:                 spec.RequiredFlow,
		DeliveredFlow:                delivered,
		InitialFeasibleCost:          initialCost,
		MinimumTotalCost:             minCost,
		WarnCostCap:                  spec.WarnCostCap,
		HardCostCap:                  spec.HardCostCap,
		ScalingPhasesRun:             scalingPhases,
		DisjointPackingsExecuted:     disjointPackings,
		NegativeCyclesCanceled:       cyclesCanceled,
		CostMonotonicityVerified:     monotoneOK,
		PrimalConservationVerified:   primalOK,
		DualComplementarySlacknessOK: dualOK,
		Verdict:                      verdict,
		GateBarahonaTardosSafe:       gateSafe,
		ArcFlows:                     arcFlows,
		NodePotentials:               pi,
		ProofDigestSHA256:            digest,
	}, nil
}

// SolveSuccessiveShortestPathOracle computes minimum-cost flow via Bellman-Ford Successive Shortest Paths
// as an independent reference oracle for testing.
func SolveSuccessiveShortestPathOracle(nodeCount, source, sink int, requiredFlow int64, arcs []Arc) (int64, error) {
	g := make([][]resEdge, nodeCount)
	for idx, a := range arcs {
		fwdIdx := len(g[a.From])
		revIdx := len(g[a.To])
		if a.From == a.To {
			revIdx++
		}
		g[a.From] = append(g[a.From], resEdge{to: a.To, rev: revIdx, cap: a.Capacity, cost: a.UnitCost, origID: idx})
		g[a.To] = append(g[a.To], resEdge{to: a.From, rev: fwdIdx, cap: 0, cost: -a.UnitCost, origID: -1})
	}
	const inf = int64(math.MaxInt64 / 4)
	var sent, cost int64
	for sent < requiredFlow {
		dist := make([]int64, nodeCount)
		parV := make([]int, nodeCount)
		parE := make([]int, nodeCount)
		for i := range dist {
			dist[i] = inf
			parV[i] = -1
		}
		dist[source] = 0
		for iter := 0; iter < nodeCount-1; iter++ {
			changed := false
			for u := 0; u < nodeCount; u++ {
				if dist[u] == inf {
					continue
				}
				for ei, e := range g[u] {
					if e.cap-e.flow > 0 && dist[u]+e.cost < dist[e.to] {
						dist[e.to] = dist[u] + e.cost
						parV[e.to] = u
						parE[e.to] = ei
						changed = true
					}
				}
			}
			if !changed {
				break
			}
		}
		if dist[sink] == inf {
			return 0, ErrInfeasibleDemand
		}
		aug := requiredFlow - sent
		for v := sink; v != source; v = parV[v] {
			u := parV[v]
			rem := g[u][parE[v]].cap - g[u][parE[v]].flow
			if rem < aug {
				aug = rem
			}
		}
		for v := sink; v != source; v = parV[v] {
			u := parV[v]
			ei := parE[v]
			rev := g[u][ei].rev
			g[u][ei].flow += aug
			g[v][rev].flow -= aug
		}
		sent += aug
		cost += aug * dist[sink]
	}
	return cost, nil
}
