// Package outofkilter implements G. J. Minty's (1960) and D. R. Fulkerson's (1961)
// Primal-Dual Out-of-Kilter Minimum-Cost Circulation Algorithm ("An out-of-kilter
// method for minimal-cost flow problems", J. Soc. Indust. Appl. Math. 9(1):18-27,
// 1961) as RawGo's 602nd zero-dependency standalone primitive.
//
// Given a directed network G = (V, E) with lower/upper arc bounds l(e) <= f(e) <= u(e),
// arbitrary signed integer unit costs c(e), and node supplies b(v) (with sum_v b(v) == 0),
// the solver constructs a feasible initial circulation and monotonically drives every arc's
// kilter number K(e, f, pi) to zero via primal breakthrough cycles and dual cut-slack
// potential pivots while certifying monotone non-increasing total kilter number, exact
// complementary slackness, and agreement with an independent Dijkstra SSP oracle.
package outofkilter

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
)

// PrimitiveOrdinal marks outofkilter as RawGo's 602nd standalone primitive.
const PrimitiveOrdinal = 602

// KilterArcSpec defines one directed arc with lower bound, upper bound, and signed unit cost.
type KilterArcSpec struct {
	ArcID    string `json:"arc_id"`
	From     int    `json:"from"`
	To       int    `json:"to"`
	Lower    int64  `json:"lower"`
	Upper    int64  `json:"upper"`
	UnitCost int64  `json:"unit_cost"`
}

// KilterArcAudit records the optimal flow, reduced cost, and zero-kilter state of one arc.
type KilterArcAudit struct {
	ArcID         string `json:"arc_id"`
	From          int    `json:"from"`
	To            int    `json:"to"`
	Lower         int64  `json:"lower"`
	Upper         int64  `json:"upper"`
	Flow          int64  `json:"flow"`
	UnitCost      int64  `json:"unit_cost"`
	ReducedCost   int64  `json:"reduced_cost"`
	KilterNumber  int64  `json:"kilter_number"`
	InKilterState string `json:"in_kilter_state"`
}

// OutOfKilterSpec configures a Wave 95 Out-of-Kilter (602nd) circulation certification.
type OutOfKilterSpec struct {
	TopologyName string          `json:"topology_name"`
	Preset       string          `json:"preset"`
	NodeCount    int             `json:"node_count"`
	Supplies     []int64         `json:"supplies"`
	Arcs         []KilterArcSpec `json:"arcs"`
	WarnCostUSD  int64           `json:"warn_cost_usd"`
	BudgetCapUSD int64           `json:"budget_cap_usd"`
}

// OutOfKilterReport summarizes a certified Minty-Fulkerson Out-of-Kilter solve (602nd primitive).
type OutOfKilterReport struct {
	ProofID                    string           `json:"proof_id"`
	PrimitiveOrdinal           int              `json:"primitive_ordinal"`
	TopologyName               string           `json:"topology_name"`
	Preset                     string           `json:"preset"`
	NodeCount                  int              `json:"node_count"`
	ArcCount                   int              `json:"arc_count"`
	TotalSupplyGbps            int64            `json:"total_supply_gbps"`
	InitialTotalKilter         int64            `json:"initial_total_kilter"`
	FinalTotalKilter           int64            `json:"final_total_kilter"`
	PrimalBreakthroughs        int              `json:"primal_breakthroughs"`
	DualPotentialPivots        int              `json:"dual_potential_pivots"`
	MinimumTotalCostUSD        int64            `json:"minimum_total_cost_usd"`
	OracleTotalCostUSD         int64            `json:"oracle_total_cost_usd"`
	BudgetCapUSD               int64            `json:"budget_cap_usd"`
	KilterMonotonicityVerified bool             `json:"kilter_monotonicity_verified"`
	AllArcsInKilterVerified    bool             `json:"all_arcs_in_kilter_verified"`
	FlowBoundsAndBalanceOK     bool             `json:"flow_bounds_and_balance_ok"`
	SSPOracleMatched           bool             `json:"ssp_oracle_matched"`
	NodePotentials             []int64          `json:"node_potentials"`
	ArcAudits                  []KilterArcAudit `json:"arc_audits"`
	Verdict                    string           `json:"verdict"`
	GateOutOfKilterSafe        bool             `json:"gate_out_of_kilter_safe"`
	Diagnostic                 string           `json:"diagnostic"`
	ProofDigestSHA256          string           `json:"proof_digest_sha256"`
}

// arcKilterNumber computes Fulkerson's (1961) non-negative kilter number K(e, f, pi) >= 0
// under reduced cost rc = c(u, v) + pi[u] - pi[v] for l <= u.
// An arc is in-kilter (K == 0) iff:
//   - rc > 0  and f == l
//   - rc == 0 and l <= f <= u
//   - rc < 0  and f == u
func arcKilterNumber(f, l, u, rc int64) int64 {
	switch {
	case rc > 0:
		if f >= l {
			return f - l
		}
		return l - f
	case rc < 0:
		if f <= u {
			return u - f
		}
		return f - u
	default:
		if f < l {
			return l - f
		}
		if f > u {
			return f - u
		}
		return 0
	}
}

func inKilterLabel(f, l, u, rc int64) string {
	if arcKilterNumber(f, l, u, rc) != 0 {
		return "OUT_OF_KILTER"
	}
	switch {
	case rc > 0 && f == l:
		return "LOWER_TIGHT_POS_RC"
	case rc < 0 && f == u:
		return "UPPER_TIGHT_NEG_RC"
	default:
		return "BALANCED_ZERO_RC"
	}
}

// findFeasibleBoundedFlow finds an initial flow satisfying l(e) <= f(e) <= u(e) and
// excess(v) == supplies[v] via Dinic/Edmonds-Karp on the standard lower-bound auxiliary network.
func findFeasibleBoundedFlow(n int, supplies []int64, arcs []KilterArcSpec) ([]int64, bool) {
	type mfEdge struct {
		to  int
		rev int
		cap int64
	}
	superS := n
	superT := n + 1
	totV := n + 2
	adj := make([][]mfEdge, totV)
	addEdge := func(u, v int, cap int64) (int, int) {
		fu := len(adj[u])
		fv := len(adj[v])
		adj[u] = append(adj[u], mfEdge{to: v, rev: fv, cap: cap})
		adj[v] = append(adj[v], mfEdge{to: u, rev: fu, cap: 0})
		return u, fu
	}

	netBal := make([]int64, n)
	copy(netBal, supplies)
	arcPos := make([][2]int, len(arcs))

	for i, a := range arcs {
		if a.Lower < 0 || a.Upper < a.Lower || a.From < 0 || a.From >= n || a.To < 0 || a.To >= n {
			return nil, false
		}
		// Shift f(e) = l(e) + f'(e), 0 <= f'(e) <= u(e) - l(e)
		netBal[a.From] -= a.Lower
		netBal[a.To] += a.Lower
		uIdx, eIdx := addEdge(a.From, a.To, a.Upper-a.Lower)
		arcPos[i] = [2]int{uIdx, eIdx}
	}

	var req int64
	for v := 0; v < n; v++ {
		if netBal[v] > 0 {
			req += netBal[v]
			addEdge(superS, v, netBal[v])
		} else if netBal[v] < 0 {
			addEdge(v, superT, -netBal[v])
		}
	}

	pv := make([]int, totV)
	pe := make([]int, totV)
	q := make([]int, 0, totV)
	var pushed int64

	for pushed < req {
		for i := range pv {
			pv[i] = -1
		}
		pv[superS] = superS
		q = q[:0]
		q = append(q, superS)
		for head := 0; head < len(q) && pv[superT] == -1; head++ {
			u := q[head]
			for ei, e := range adj[u] {
				if e.cap > 0 && pv[e.to] == -1 {
					pv[e.to] = u
					pe[e.to] = ei
					q = append(q, e.to)
				}
			}
		}
		if pv[superT] == -1 {
			return nil, false
		}
		aug := req - pushed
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
		}
		pushed += aug
	}

	flows := make([]int64, len(arcs))
	for i, a := range arcs {
		uIdx, eIdx := arcPos[i][0], arcPos[i][1]
		rem := adj[uIdx][eIdx].cap
		flows[i] = a.Lower + ((a.Upper - a.Lower) - rem)
	}
	return flows, true
}

// SolveBoundedSSPOracle solves the same lower/upper-bounded min-cost flow problem via
// lower-bound + negative-arc saturation followed by Dijkstra Successive Shortest Path.
func SolveBoundedSSPOracle(n int, supplies []int64, arcs []KilterArcSpec) (int64, bool) {
	type sspEdge struct {
		to   int
		rev  int
		cap  int64
		cost int64
	}
	superS := n
	superT := n + 1
	totV := n + 2
	adj := make([][]sspEdge, totV)
	addEdge := func(u, v int, cap, cost int64) {
		fu := len(adj[u])
		fv := len(adj[v])
		adj[u] = append(adj[u], sspEdge{to: v, rev: fv, cap: cap, cost: cost})
		adj[v] = append(adj[v], sspEdge{to: u, rev: fu, cap: 0, cost: -cost})
	}

	bal := make([]int64, n)
	copy(bal, supplies)
	var baseCost int64

	for _, a := range arcs {
		if a.Lower < 0 || a.Upper < a.Lower || a.From < 0 || a.From >= n || a.To < 0 || a.To >= n {
			return 0, false
		}
		baseCost += a.Lower * a.UnitCost
		bal[a.From] -= a.Lower
		bal[a.To] += a.Lower
		span := a.Upper - a.Lower
		if span == 0 {
			continue
		}
		if a.UnitCost < 0 {
			baseCost += span * a.UnitCost
			bal[a.From] -= span
			bal[a.To] += span
			addEdge(a.To, a.From, span, -a.UnitCost)
		} else {
			addEdge(a.From, a.To, span, a.UnitCost)
		}
	}

	var sumCheck, req int64
	for v := 0; v < n; v++ {
		sumCheck += bal[v]
		if bal[v] > 0 {
			req += bal[v]
			addEdge(superS, v, bal[v], 0)
		} else if bal[v] < 0 {
			addEdge(v, superT, -bal[v], 0)
		}
	}
	if sumCheck != 0 {
		return 0, false
	}

	const inf = int64(math.MaxInt64 / 4)
	pot := make([]int64, totV)
	dist := make([]int64, totV)
	pv := make([]int, totV)
	pe := make([]int, totV)
	vis := make([]bool, totV)
	var routed, addCost int64

	for routed < req {
		for i := range dist {
			dist[i] = inf
			pv[i] = -1
			vis[i] = false
		}
		dist[superS] = 0
		for step := 0; step < totV; step++ {
			u := -1
			best := inf
			for v := 0; v < totV; v++ {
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
		for v := 0; v < totV; v++ {
			if dist[v] < inf {
				pot[v] += dist[v]
			}
		}
		aug := req - routed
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

// CertifyOutOfKilter executes Minty-Fulkerson's (1960/1961) primal-dual Out-of-Kilter
// circulation algorithm, tracking strict kilter-number monotonicity at every primal
// breakthrough and dual potential pivot.
func CertifyOutOfKilter(spec OutOfKilterSpec) (*OutOfKilterReport, error) {
	n := spec.NodeCount
	if n < 2 || len(spec.Supplies) != n || len(spec.Arcs) == 0 {
		return nil, errors.New("outofkilter: invalid node count, supplies, or empty arc list")
	}
	var sumSup, totSupply int64
	for _, b := range spec.Supplies {
		sumSup += b
		if b > 0 {
			totSupply += b
		}
	}
	if sumSup != 0 {
		return nil, errors.New("outofkilter: node supplies must sum to zero")
	}

	flow, ok := findFeasibleBoundedFlow(n, spec.Supplies, spec.Arcs)
	if !ok {
		return nil, errors.New("outofkilter: no feasible circulation satisfies arc lower/upper bounds")
	}

	m := len(spec.Arcs)
	pi := make([]int64, n)

	totalKilter := func() int64 {
		var sum int64
		for i, a := range spec.Arcs {
			rc := a.UnitCost + pi[a.From] - pi[a.To]
			sum += arcKilterNumber(flow[i], a.Lower, a.Upper, rc)
		}
		return sum
	}

	initKilter := totalKilter()
	prevKilter := initKilter
	monotoneOK := true
	primalCount := 0
	dualCount := 0

	inS := make([]bool, n)
	parentV := make([]int, n)
	parentArc := make([]int, n)
	parentDir := make([]int, n) // +1 forward arc i (u->v), -1 reverse arc i (v->u)
	parentCap := make([]int64, n)
	q := make([]int, 0, n)

	const inf = int64(math.MaxInt64 / 4)
	maxOuter := (n + m) * 2048

	for iter := 0; iter < maxOuter; iter++ {
		// Pick an out-of-kilter arc e* with largest kilter number (or first out-of-kilter arc)
		targetIdx := -1
		var bestK int64
		for i, a := range spec.Arcs {
			if a.From == a.To {
				// Self-loop: settle directly in 1 step!
				if a.UnitCost < 0 && flow[i] < a.Upper {
					flow[i] = a.Upper
				} else if a.UnitCost > 0 && flow[i] > a.Lower {
					flow[i] = a.Lower
				}
				continue
			}
			rc := a.UnitCost + pi[a.From] - pi[a.To]
			kVal := arcKilterNumber(flow[i], a.Lower, a.Upper, rc)
			if kVal > bestK {
				bestK = kVal
				targetIdx = i
			}
		}
		if targetIdx == -1 {
			break
		}

		eStar := spec.Arcs[targetIdx]
		rcStar := eStar.UnitCost + pi[eStar.From] - pi[eStar.To]

		// Determine desired primal change on e*:
		// If rcStar < 0 and flow < Upper: push forward eStar.From -> eStar.To (need path t0=To ~> s0=From)
		// If rcStar > 0 and flow > Lower: push backward eStar.To -> eStar.From (need path t0=From ~> s0=To)
		var s0, t0, starDir int
		var starResidual int64
		if rcStar < 0 && flow[targetIdx] < eStar.Upper {
			s0 = eStar.From
			t0 = eStar.To
			starDir = +1
			starResidual = eStar.Upper - flow[targetIdx]
		} else {
			s0 = eStar.To
			t0 = eStar.From
			starDir = -1
			starResidual = flow[targetIdx] - eStar.Lower
		}

		// Inner primal-dual labeling loop for e* until K(e*) decreases or becomes 0!
		for sub := 0; sub <= n+2; sub++ {
			rcNow := eStar.UnitCost + pi[eStar.From] - pi[eStar.To]
			if arcKilterNumber(flow[targetIdx], eStar.Lower, eStar.Upper, rcNow) == 0 {
				break
			}

			for v := 0; v < n; v++ {
				inS[v] = false
				parentV[v] = -1
			}
			inS[t0] = true
			parentV[t0] = t0
			parentCap[t0] = starResidual
			q = q[:0]
			q = append(q, t0)

			for head := 0; head < len(q) && !inS[s0]; head++ {
				x := q[head]
				for i, a := range spec.Arcs {
					if i == targetIdx {
						continue
					}
					rc := a.UnitCost + pi[a.From] - pi[a.To]
					// Forward admissible x == a.From -> a.To:
					// Allowed when rc <= 0 and flow[i] < a.Upper (preserves or reduces kilter of arc i!)
					if a.From == x && !inS[a.To] && rc <= 0 && flow[i] < a.Upper {
						capHere := a.Upper - flow[i]
						if parentCap[x] < capHere {
							capHere = parentCap[x]
						}
						inS[a.To] = true
						parentV[a.To] = x
						parentArc[a.To] = i
						parentDir[a.To] = +1
						parentCap[a.To] = capHere
						q = append(q, a.To)
					}
					// Reverse admissible x == a.To -> a.From:
					// Allowed when rc >= 0 and flow[i] > a.Lower (preserves or reduces kilter of arc i!)
					if a.To == x && !inS[a.From] && rc >= 0 && flow[i] > a.Lower {
						capHere := flow[i] - a.Lower
						if parentCap[x] < capHere {
							capHere = parentCap[x]
						}
						inS[a.From] = true
						parentV[a.From] = x
						parentArc[a.From] = i
						parentDir[a.From] = -1
						parentCap[a.From] = capHere
						q = append(q, a.From)
					}
				}
			}

			if inS[s0] {
				// Primal Breakthrough! Augment around s0 -> t0 ~> s0!
				aug := parentCap[s0]
				if starDir == +1 {
					flow[targetIdx] += aug
				} else {
					flow[targetIdx] -= aug
				}
				for v := s0; v != t0; v = parentV[v] {
					ai := parentArc[v]
					if parentDir[v] == +1 {
						flow[ai] += aug
					} else {
						flow[ai] -= aug
					}
				}
				primalCount++
				curK := totalKilter()
				if curK > prevKilter {
					monotoneOK = false
				}
				prevKilter = curK
				break
			}

			// Dual Pivot across cut (S, V \ S):
			// Decrease pi[x] by theta for x in S (equivalently increase pi[y] by theta for y not in S).
			// For x in S, y not in S:
			//   - Forward arc (x -> y) with flow < Upper and rc > 0: new rc' = rc - theta >= 0 => theta <= rc
			//   - Reverse arc (y -> x, i.e. original arc y -> x with flow > Lower and rc < 0):
			//     rc_yx = c_yx + pi[y] - pi[x]; decreasing pi[x] by theta increases rc_yx by theta:
			//     new rc'_yx = rc_yx + theta <= 0 => theta <= -rc_yx!
			// Notice for e* itself: t0 is in S and s0 is NOT in S!
			//   - If starDir == +1 (e* = s0 -> t0, rcStar < 0, s0 not in S, t0 in S):
			//     decreasing pi[t0] by theta INCREASES rcStar by theta => cap theta <= -rcNow so e* hits 0!
			//   - If starDir == -1 (e* = t0 -> s0, rcStar > 0, t0 in S, s0 not in S):
			//     decreasing pi[t0] by theta DECREASES rcStar by theta => cap theta <= rcNow so e* hits 0!
			theta := inf
			for _, a := range spec.Arcs {
				if a.Lower >= a.Upper {
					continue
				}
				rc := a.UnitCost + pi[a.From] - pi[a.To]
				if inS[a.From] && !inS[a.To] && rc > 0 {
					if rc < theta {
						theta = rc
					}
				}
				if !inS[a.From] && inS[a.To] && rc < 0 {
					if -rc < theta {
						theta = -rc
					}
				}
			}
			if theta <= 0 || theta >= inf {
				break
			}
			for v := 0; v < n; v++ {
				if inS[v] {
					pi[v] -= theta
				}
			}
			dualCount++
			curK := totalKilter()
			if curK > prevKilter {
				monotoneOK = false
			}
			prevKilter = curK
		}
	}

	// Normalize potentials so pi[0] == 0
	basePi := pi[0]
	for v := 0; v < n; v++ {
		pi[v] -= basePi
	}

	audits := make([]KilterArcAudit, m)
	excess := make([]int64, n)
	var minCost, finalKilter int64
	boundsOK := true
	allInKilter := true

	for i, a := range spec.Arcs {
		f := flow[i]
		if f < a.Lower || f > a.Upper {
			boundsOK = false
		}
		excess[a.From] += f
		excess[a.To] -= f
		minCost += f * a.UnitCost
		rc := a.UnitCost + pi[a.From] - pi[a.To]
		kv := arcKilterNumber(f, a.Lower, a.Upper, rc)
		finalKilter += kv
		if kv != 0 {
			allInKilter = false
		}
		audits[i] = KilterArcAudit{
			ArcID:         a.ArcID,
			From:          a.From,
			To:            a.To,
			Lower:         a.Lower,
			Upper:         a.Upper,
			Flow:          f,
			UnitCost:      a.UnitCost,
			ReducedCost:   rc,
			KilterNumber:  kv,
			InKilterState: inKilterLabel(f, a.Lower, a.Upper, rc),
		}
	}
	for v := 0; v < n; v++ {
		if excess[v] != spec.Supplies[v] {
			boundsOK = false
		}
	}

	oracleCost, oracleFeas := SolveBoundedSSPOracle(n, spec.Supplies, spec.Arcs)
	oracleMatched := oracleFeas && oracleCost == minCost

	if spec.TopologyName == "" {
		spec.TopologyName = "outofkilter-602nd"
	}
	if spec.Preset == "" {
		spec.Preset = "out_of_kilter_primal_dual_optimal"
	}

	mathOK := monotoneOK && allInKilter && boundsOK && oracleMatched
	verdict := "OUT_OF_KILTER_OPTIMAL"
	gateSafe := true
	diag := fmt.Sprintf("Minty-Fulkerson (1960/1961) Out-of-Kilter certified (%d primal breakthroughs, %d dual pivots, K: %d -> 0, cost=$%d == SSP oracle).",
		primalCount, dualCount, initKilter, minCost)

	switch {
	case !mathOK || (spec.BudgetCapUSD > 0 && minCost > spec.BudgetCapUSD):
		verdict = "OUT_OF_KILTER_COST_BREACH"
		gateSafe = false
		diag = fmt.Sprintf("Out-of-Kilter minimum circulation cost $%d exceeded cap $%d (math_ok=%v).", minCost, spec.BudgetCapUSD, mathOK)
	case spec.WarnCostUSD > 0 && minCost > spec.WarnCostUSD:
		verdict = "OUT_OF_KILTER_TARIFF_WARN"
		gateSafe = false
		diag = fmt.Sprintf("Out-of-Kilter minimum circulation cost $%d exceeded advisory threshold $%d (cap $%d).", minCost, spec.WarnCostUSD, spec.BudgetCapUSD)
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "outofkilter-602|%s|%s|%d|%d|%d|%d|%d|%s",
		spec.TopologyName, spec.Preset, initKilter, finalKilter, primalCount, dualCount, minCost, verdict)
	dig := hex.EncodeToString(h.Sum(nil))

	return &OutOfKilterReport{
		ProofID:                    "ook_" + dig[:16],
		PrimitiveOrdinal:           PrimitiveOrdinal,
		TopologyName:               spec.TopologyName,
		Preset:                     spec.Preset,
		NodeCount:                  n,
		ArcCount:                   m,
		TotalSupplyGbps:            totSupply,
		InitialTotalKilter:         initKilter,
		FinalTotalKilter:           finalKilter,
		PrimalBreakthroughs:        primalCount,
		DualPotentialPivots:        dualCount,
		MinimumTotalCostUSD:        minCost,
		OracleTotalCostUSD:         oracleCost,
		BudgetCapUSD:               spec.BudgetCapUSD,
		KilterMonotonicityVerified: monotoneOK,
		AllArcsInKilterVerified:    allInKilter,
		FlowBoundsAndBalanceOK:     boundsOK,
		SSPOracleMatched:           oracleMatched,
		NodePotentials:             pi,
		ArcAudits:                  audits,
		Verdict:                    verdict,
		GateOutOfKilterSafe:        gateSafe,
		Diagnostic:                 diag,
		ProofDigestSHA256:          dig,
	}, nil
}

// PresetOutOfKilterSpec returns deterministic optimal, tariff-warn, and congestion-breach specs
// featuring nonzero committed SLA lower bounds l(e) > 0 and peering rebate negative costs.
func PresetOutOfKilterSpec(preset, topologyName string) OutOfKilterSpec {
	if topologyName == "" {
		topologyName = "outofkilter-backbone-602nd"
	}
	baseArcs := []KilterArcSpec{
		{ArcID: "iad-nyc-committed", From: 0, To: 1, Lower: 15, Upper: 55, UnitCost: 5},
		{ArcID: "iad-lhr-direct", From: 0, To: 2, Lower: 10, Upper: 45, UnitCost: 18},
		{ArcID: "nyc-lhr-atlantic", From: 1, To: 2, Lower: 10, Upper: 50, UnitCost: 7},
		{ArcID: "nyc-fra-subsea", From: 1, To: 3, Lower: 5, Upper: 45, UnitCost: 11},
		{ArcID: "lhr-fra-peering-rebate", From: 2, To: 3, Lower: 0, Upper: 40, UnitCost: -2},
		{ArcID: "lhr-nrt-polar", From: 2, To: 5, Lower: 5, Upper: 40, UnitCost: 16},
		{ArcID: "fra-sin-eurasia", From: 3, To: 4, Lower: 10, Upper: 55, UnitCost: 9},
		{ArcID: "sin-nrt-pacific", From: 4, To: 5, Lower: 5, Upper: 50, UnitCost: 6},
		{ArcID: "fra-nrt-express", From: 3, To: 5, Lower: 5, Upper: 40, UnitCost: 17},
	}
	supplies := []int64{50, 30, 0, 0, -25, -55} // 80 Gbps total supply

	switch preset {
	case "out_of_kilter_tariff_warn":
		return OutOfKilterSpec{
			TopologyName: topologyName,
			Preset:       "out_of_kilter_tariff_warn",
			NodeCount:    6,
			Supplies:     supplies,
			Arcs:         baseArcs,
			WarnCostUSD:  1650,
			BudgetCapUSD: 2450,
		}
	case "out_of_kilter_cost_breach":
		surged := append([]KilterArcSpec(nil), baseArcs...)
		surged[0].UnitCost = 19
		surged[6].UnitCost = 24
		return OutOfKilterSpec{
			TopologyName: topologyName,
			Preset:       "out_of_kilter_cost_breach",
			NodeCount:    6,
			Supplies:     supplies,
			Arcs:         surged,
			WarnCostUSD:  1900,
			BudgetCapUSD: 2200,
		}
	default:
		return OutOfKilterSpec{
			TopologyName: topologyName,
			Preset:       "out_of_kilter_primal_dual_optimal",
			NodeCount:    6,
			Supplies:     supplies,
			Arcs:         baseArcs,
			WarnCostUSD:  2150,
			BudgetCapUSD: 2500,
		}
	}
}
