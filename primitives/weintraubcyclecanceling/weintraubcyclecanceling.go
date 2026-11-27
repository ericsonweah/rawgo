// Package weintraubcyclecanceling implements Andres Weintraub's
// (Management Science 21(1):87-97, 1974) Assignment-Packed Most-Negative
// Disjoint Residual Cycle-Canceling Minimum-Cost Flow Certifier
// (614th standalone RawGo primitive, zero external or sibling dependencies).
package weintraubcyclecanceling

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

const (
	// PrimitiveOrdinal is the ecosystem-wide standalone primitive ordinal (614th).
	PrimitiveOrdinal = 614

	VerdictWeintraubOptimal    = "WEINTRAUB_1974_OPTIMAL"
	VerdictWeintraubTariffWarn = "WEINTRAUB_1974_TARIFF_WARN"
	VerdictWeintraubCostBreach = "WEINTRAUB_1974_COST_BREACH"

	infCost int64 = math.MaxInt64 / 8
)

var (
	ErrInvalidTopology  = errors.New("weintraubcyclecanceling: invalid node count, endpoints, or negative arc capacity")
	ErrInfeasibleDemand = errors.New("weintraubcyclecanceling: network capacity cannot satisfy required_flow")
)

// ArcSpec defines a directed capacitated arc with signed unit cost.
type ArcSpec struct {
	From     int    `json:"from"`
	To       int    `json:"to"`
	Capacity int64  `json:"capacity"`
	UnitCost int64  `json:"unit_cost"`
	Label    string `json:"label,omitempty"`
}

// WeintraubCycleSpec configures a Weintraub (1974) assignment-packed cycle-canceling run.
type WeintraubCycleSpec struct {
	TopologyName   string    `json:"topology_name"`
	Preset         string    `json:"preset"`
	NodeCount      int       `json:"node_count"`
	Source         int       `json:"source"`
	Sink           int       `json:"sink"`
	RequiredFlow   int64     `json:"required_flow"`
	WarnCostCapUSD int64     `json:"warn_cost_cap_usd"`
	HardCostCapUSD int64     `json:"hard_cost_cap_usd"`
	Arcs           []ArcSpec `json:"arcs"`
}

// WeintraubCycleReport summarizes primal feasibility, Hungarian disjoint cycle packings, and dual optimality.
type WeintraubCycleReport struct {
	ProofID                      string  `json:"proof_id"`
	PrimitiveOrdinal             int     `json:"primitive_ordinal"`
	TopologyName                 string  `json:"topology_name"`
	Preset                       string  `json:"preset"`
	NodeCount                    int     `json:"node_count"`
	ArcCount                     int     `json:"arc_count"`
	RequiredFlow                 int64   `json:"required_flow"`
	DeliveredFlow                int64   `json:"delivered_flow"`
	InitialFeasibleCostUSD       int64   `json:"initial_feasible_cost_usd"`
	MinimumTotalCostUSD          int64   `json:"minimum_total_cost_usd"`
	WarnCostCapUSD               int64   `json:"warn_cost_cap_usd"`
	HardCostCapUSD               int64   `json:"hard_cost_cap_usd"`
	ScalingPhasesRun             int     `json:"scaling_phases_run"`
	AssignmentSolvesExecuted     int     `json:"assignment_solves_executed"`
	NegativeCyclesCanceled       int     `json:"negative_cycles_canceled"`
	CostMonotonicityVerified     bool    `json:"cost_monotonicity_verified"`
	PrimalConservationVerified   bool    `json:"primal_conservation_verified"`
	DualComplementarySlacknessOK bool    `json:"dual_complementary_slackness_ok"`
	NodePotentials               []int64 `json:"node_potentials,omitempty"`
	Verdict                      string  `json:"verdict"`
	GateWeintraubSafe            bool    `json:"gate_weintraub_safe"`
	Diagnostic                   string  `json:"diagnostic"`
	ProofDigestSHA256            string  `json:"proof_digest_sha256"`
}

type resEdge struct {
	to   int
	rev  int
	cap  int64
	cost int64
	orig bool
}

func hungarianMinAssignment(cost [][]int64) (int64, []int) {
	n := len(cost)
	u := make([]int64, n+1)
	v := make([]int64, n+1)
	p := make([]int, n+1)
	way := make([]int, n+1)

	for i := 1; i <= n; i++ {
		p[0] = i
		j0 := 0
		minv := make([]int64, n+1)
		used := make([]bool, n+1)
		for j := 0; j <= n; j++ {
			minv[j] = infCost * 2
		}
		for {
			used[j0] = true
			i0 := p[j0]
			delta := infCost * 2
			j1 := 0
			for j := 1; j <= n; j++ {
				if used[j] {
					continue
				}
				cur := cost[i0-1][j-1] - u[i0] - v[j]
				if cur < minv[j] {
					minv[j] = cur
					way[j] = j0
				}
				if minv[j] < delta {
					delta = minv[j]
					j1 = j
				}
			}
			for j := 0; j <= n; j++ {
				if used[j] {
					u[p[j]] += delta
					v[j] -= delta
				} else {
					minv[j] -= delta
				}
			}
			j0 = j1
			if p[j0] == 0 {
				break
			}
		}
		for {
			j1 := way[j0]
			p[j0] = p[j1]
			j0 = j1
			if j0 == 0 {
				break
			}
		}
	}

	rowMatch := make([]int, n)
	var total int64
	for j := 1; j <= n; j++ {
		if p[j] > 0 {
			r := p[j] - 1
			c := j - 1
			rowMatch[r] = c
			total += cost[r][c]
		}
	}
	return total, rowMatch
}

// PresetWeintraubCycleSpec returns deterministic optimal, warn, and breach presets for Wave 98 (614th).
func PresetWeintraubCycleSpec(preset, topologyName string) WeintraubCycleSpec {
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "spine-weintraub-614th"
	}
	p := strings.ToLower(strings.TrimSpace(preset))
	if p == "" {
		p = "clean_weintraub_assignment_optimal"
	}

	arcs := []ArcSpec{
		{From: 0, To: 1, Capacity: 8, UnitCost: 22, Label: "s->a_expensive"},
		{From: 0, To: 2, Capacity: 8, UnitCost: 4, Label: "s->b_econ"},
		{From: 2, To: 1, Capacity: 8, UnitCost: 3, Label: "b->a_detour"},
		{From: 1, To: 3, Capacity: 8, UnitCost: 20, Label: "a->c_expensive"},
		{From: 1, To: 4, Capacity: 8, UnitCost: 5, Label: "a->d_econ"},
		{From: 4, To: 3, Capacity: 8, UnitCost: 2, Label: "d->c_detour"},
		{From: 3, To: 5, Capacity: 10, UnitCost: 11, Label: "c->t_egress"},
		{From: 2, To: 4, Capacity: 6, UnitCost: 6, Label: "b->d_cross"},
		{From: 4, To: 5, Capacity: 6, UnitCost: 9, Label: "d->t_direct"},
	}

	warnCap := int64(200)
	hardCap := int64(260)
	switch p {
	case "margin_weintraub_tariff_warn":
		warnCap = 150
		hardCap = 200
	case "choke_weintraub_cost_breach":
		warnCap = 120
		hardCap = 150
	default:
		p = "clean_weintraub_assignment_optimal"
	}

	return WeintraubCycleSpec{
		TopologyName:   name,
		Preset:         p,
		NodeCount:      6,
		Source:         0,
		Sink:           5,
		RequiredFlow:   8,
		WarnCostCapUSD: warnCap,
		HardCostCapUSD: hardCap,
		Arcs:           arcs,
	}
}

// CertifyWeintraubCycle solves the minimum-cost s-t flow problem via Weintraub's (1974)
// bipartite assignment negative-cycle packing and certifies Bellman-Ford dual complementary slackness.
func CertifyWeintraubCycle(spec WeintraubCycleSpec) (*WeintraubCycleReport, error) {
	n := spec.NodeCount
	if n < 2 || spec.Source < 0 || spec.Source >= n || spec.Sink < 0 || spec.Sink >= n || spec.Source == spec.Sink || spec.RequiredFlow < 0 {
		return nil, ErrInvalidTopology
	}
	name := strings.TrimSpace(spec.TopologyName)
	if name == "" {
		name = "spine-weintraub-614th"
	}

	g := make([][]resEdge, n)
	var maxCap int64 = 1
	for _, a := range spec.Arcs {
		if a.From < 0 || a.From >= n || a.To < 0 || a.To >= n || a.Capacity < 0 {
			return nil, ErrInvalidTopology
		}
		if a.Capacity > maxCap {
			maxCap = a.Capacity
		}
		fwdIdx := len(g[a.From])
		revIdx := len(g[a.To])
		g[a.From] = append(g[a.From], resEdge{to: a.To, rev: revIdx, cap: a.Capacity, cost: a.UnitCost, orig: true})
		g[a.To] = append(g[a.To], resEdge{to: a.From, rev: fwdIdx, cap: 0, cost: -a.UnitCost, orig: false})
	}

	var delivered int64
	for delivered < spec.RequiredFlow {
		parentU := make([]int, n)
		parentE := make([]int, n)
		for i := range parentU {
			parentU[i] = -1
		}
		parentU[spec.Source] = spec.Source
		q := []int{spec.Source}
		for len(q) > 0 && parentU[spec.Sink] == -1 {
			u := q[0]
			q = q[1:]
			for ei, e := range g[u] {
				if e.cap > 0 && parentU[e.to] == -1 {
					parentU[e.to] = u
					parentE[e.to] = ei
					q = append(q, e.to)
				}
			}
		}
		if parentU[spec.Sink] == -1 {
			return nil, ErrInfeasibleDemand
		}
		push := spec.RequiredFlow - delivered
		for v := spec.Sink; v != spec.Source; v = parentU[v] {
			u := parentU[v]
			e := g[u][parentE[v]]
			if e.cap < push {
				push = e.cap
			}
		}
		for v := spec.Sink; v != spec.Source; v = parentU[v] {
			u := parentU[v]
			ei := parentE[v]
			rev := g[u][ei].rev
			g[u][ei].cap -= push
			g[v][rev].cap += push
		}
		delivered += push
	}

	computeCost := func() int64 {
		var tot int64
		for u := 0; u < n; u++ {
			for _, e := range g[u] {
				if e.orig {
					flow := g[e.to][e.rev].cap
					tot += flow * e.cost
				}
			}
		}
		return tot
	}

	initCost := computeCost()
	curCost := initCost
	monotoneOK := true

	var delta int64 = 1
	for delta*2 <= maxCap {
		delta *= 2
	}

	phasesRun := 0
	assignSolves := 0
	cyclesCanceled := 0

	mat := make([][]int64, n)
	bestEI := make([][]int, n)
	for i := 0; i < n; i++ {
		mat[i] = make([]int64, n)
		bestEI[i] = make([]int, n)
	}

	for ; delta >= 1; delta /= 2 {
		phasesRun++
		for {
			for u := 0; u < n; u++ {
				for v := 0; v < n; v++ {
					if u == v {
						mat[u][v] = 0
						bestEI[u][v] = -1
					} else {
						mat[u][v] = infCost
						bestEI[u][v] = -1
					}
				}
				for ei, e := range g[u] {
					if e.cap >= delta && e.to != u && e.cost < mat[u][e.to] {
						mat[u][e.to] = e.cost
						bestEI[u][e.to] = ei
					}
				}
			}

			minVal, match := hungarianMinAssignment(mat)
			assignSolves++
			if minVal >= 0 {
				break
			}

			visited := make([]bool, n)
			canceledInRound := 0
			for start := 0; start < n; start++ {
				if visited[start] || match[start] == start {
					visited[start] = true
					continue
				}
				var cycNodes []int
				cur := start
				for !visited[cur] {
					visited[cur] = true
					cycNodes = append(cycNodes, cur)
					cur = match[cur]
				}
				if cur != start || len(cycNodes) < 2 {
					continue
				}
				var cycCost int64
				bottleneck := int64(math.MaxInt64)
				valid := true
				for _, u := range cycNodes {
					v := match[u]
					ei := bestEI[u][v]
					if ei < 0 || g[u][ei].cap < delta {
						valid = false
						break
					}
					cycCost += g[u][ei].cost
					if g[u][ei].cap < bottleneck {
						bottleneck = g[u][ei].cap
					}
				}
				if valid && cycCost < 0 && bottleneck >= delta {
					for _, u := range cycNodes {
						v := match[u]
						ei := bestEI[u][v]
						rev := g[u][ei].rev
						g[u][ei].cap -= bottleneck
						g[v][rev].cap += bottleneck
					}
					canceledInRound++
					cyclesCanceled++
				}
			}
			nextCost := computeCost()
			if nextCost > curCost {
				monotoneOK = false
			}
			curCost = nextCost
			if canceledInRound == 0 {
				break
			}
		}
	}

	netOut := make([]int64, n)
	for u := 0; u < n; u++ {
		for _, e := range g[u] {
			if e.orig {
				f := g[e.to][e.rev].cap
				netOut[u] += f
				netOut[e.to] -= f
			}
		}
	}
	primalOK := netOut[spec.Source] == delivered && netOut[spec.Sink] == -delivered
	for u := 0; u < n; u++ {
		if u != spec.Source && u != spec.Sink && netOut[u] != 0 {
			primalOK = false
		}
	}

	pi := make([]int64, n)
	for iter := 0; iter < n; iter++ {
		updated := false
		for u := 0; u < n; u++ {
			for _, e := range g[u] {
				if e.cap > 0 && pi[u]+e.cost < pi[e.to] {
					pi[e.to] = pi[u] + e.cost
					updated = true
				}
			}
		}
		if !updated {
			break
		}
	}
	dualOK := true
	for u := 0; u < n; u++ {
		for _, e := range g[u] {
			if e.cap > 0 && e.cost+pi[u]-pi[e.to] < 0 {
				dualOK = false
			}
		}
	}

	verdict := VerdictWeintraubOptimal
	gateSafe := primalOK && dualOK && monotoneOK
	switch {
	case !gateSafe || (spec.HardCostCapUSD > 0 && curCost > spec.HardCostCapUSD):
		verdict = VerdictWeintraubCostBreach
		gateSafe = false
	case spec.WarnCostCapUSD > 0 && curCost > spec.WarnCostCapUSD:
		verdict = VerdictWeintraubTariffWarn
		gateSafe = false
	}

	diag := fmt.Sprintf("Weintraub (1974) assignment cycle-canceling on %s: $%d -> $%d across %d scaling phases (%d Hungarian solves, %d disjoint negative cycles), primal=%v, dual=%v -> %s",
		name, initCost, curCost, phasesRun, assignSolves, cyclesCanceled, primalOK, dualOK, verdict)

	sum := sha256.Sum256([]byte(fmt.Sprintf("weintraub:614:%s:%s:%d:%d:%d:%d:%d:%d:%v:%v:%s",
		name, spec.Preset, n, len(spec.Arcs), delivered, initCost, curCost, cyclesCanceled, primalOK, dualOK, verdict)))
	digest := hex.EncodeToString(sum[:])

	return &WeintraubCycleReport{
		ProofID:                      "wcc_" + digest[:16],
		PrimitiveOrdinal:             PrimitiveOrdinal,
		TopologyName:                 name,
		Preset:                       spec.Preset,
		NodeCount:                    n,
		ArcCount:                     len(spec.Arcs),
		RequiredFlow:                 spec.RequiredFlow,
		DeliveredFlow:                delivered,
		InitialFeasibleCostUSD:       initCost,
		MinimumTotalCostUSD:          curCost,
		WarnCostCapUSD:               spec.WarnCostCapUSD,
		HardCostCapUSD:               spec.HardCostCapUSD,
		ScalingPhasesRun:             phasesRun,
		AssignmentSolvesExecuted:     assignSolves,
		NegativeCyclesCanceled:       cyclesCanceled,
		CostMonotonicityVerified:     monotoneOK,
		PrimalConservationVerified:   primalOK,
		DualComplementarySlacknessOK: dualOK,
		NodePotentials:               pi,
		Verdict:                      verdict,
		GateWeintraubSafe:            gateSafe,
		Diagnostic:                   diag,
		ProofDigestSHA256:            digest,
	}, nil
}
