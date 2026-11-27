// Package goldbergblocking implements A. V. Goldberg & S. Rao's
// (J. ACM 45(5):783-797, 1998, "Beyond the Flow Decomposition Barrier")
// Binary-Length (l(e) in {0, 1} vs Delta Threshold, Contracted 0-Length SCC DAG
// Blocking-Flow & Minimum-Cut Certifier) (574th standalone RawGo primitive).
//
// Zero external or sibling RawGo dependencies.
package goldbergblocking

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// PrimitiveOrdinal marks goldbergblocking as the 574th standalone RawGo primitive.
const PrimitiveOrdinal = 574

const infCap int64 = math.MaxInt64 / 4

// ErrInvalidTopology indicates a malformed capacitated flow network specification.
var ErrInvalidTopology = errors.New("goldbergblocking: invalid flow topology")

// DirectedArc specifies a directed capacitated link in Gbps.
type DirectedArc struct {
	FromNode     string `json:"from_node"`
	ToNode       string `json:"to_node"`
	CapacityGbps int64  `json:"capacity_gbps"`
}

// GoldbergBlockingSpec configures a Goldberg-Rao (574th) binary-length blocking-flow certification.
type GoldbergBlockingSpec struct {
	TopologyName    string        `json:"topology_name"`
	Preset          string        `json:"preset"`
	SourceNode      string        `json:"source_node"`
	SinkNode        string        `json:"sink_node"`
	DemandFloorGbps int64         `json:"demand_floor_gbps"`
	DirectedArcs    []DirectedArc `json:"directed_arcs"`
}

// CrossingCutArc describes a saturated forward arc crossing the certified minimum (S, T) cut.
type CrossingCutArc struct {
	FromNode     string `json:"from_node"`
	ToNode       string `json:"to_node"`
	CapacityGbps int64  `json:"capacity_gbps"`
}

// GoldbergBlockingReport summarizes a Goldberg-Rao (574th) binary-length blocking-flow & min-cut proof.
type GoldbergBlockingReport struct {
	ProofID                     string           `json:"proof_id"`
	PrimitiveOrdinal            int              `json:"primitive_ordinal"`
	TopologyName                string           `json:"topology_name"`
	Preset                      string           `json:"preset"`
	SourceNode                  string           `json:"source_node"`
	SinkNode                    string           `json:"sink_node"`
	VerticesCount               int              `json:"vertices_count"`
	DirectedEdgesCount          int              `json:"directed_edges_count"`
	LambdaDistanceBound         int              `json:"lambda_distance_bound"`
	DeltaScalingEpochs          int              `json:"delta_scaling_epochs"`
	BinaryLengthPhases          int              `json:"binary_length_phases"`
	ZeroLengthEdgesAssigned     int              `json:"zero_length_edges_assigned"`
	ContractedZeroLengthSCCs    int              `json:"contracted_zero_length_sccs"`
	BlockingAugmentations       int              `json:"blocking_augmentations"`
	CertifiedMaxFlowGbps        int64            `json:"certified_max_flow_gbps"`
	CertifiedMinCutGbps         int64            `json:"certified_min_cut_gbps"`
	EdmondsKarpOracleFlowGbps   int64            `json:"edmonds_karp_oracle_flow_gbps"`
	DemandFloorGbps             int64            `json:"demand_floor_gbps"`
	PartitionSourceSideS        []string         `json:"partition_source_side_s"`
	PartitionSinkSideT          []string         `json:"partition_sink_side_t"`
	SaturatedCrossingArcs       []CrossingCutArc `json:"saturated_crossing_arcs"`
	RiskUtilizationPct          float64          `json:"risk_utilization_pct"`
	ClampedRiskRingPct          int              `json:"clamped_risk_ring_pct"`
	AssuranceScorePct           int              `json:"assurance_score_pct"`
	MaxFlowEqualsMinCutOK       bool             `json:"max_flow_equals_min_cut_ok"`
	FlowConservationValidOK     bool             `json:"flow_conservation_valid_ok"`
	BinaryLengthInvariantsAllOK bool             `json:"binary_length_invariants_all_ok"`
	EdmondsKarpExactMatchOK     bool             `json:"edmonds_karp_exact_match_ok"`
	Diagnostic                  string           `json:"diagnostic"`
	Verdict                     string           `json:"verdict"`
	GateGoldbergBlockingSafe    bool             `json:"gate_goldberg_blocking_safe"`
	ProofDigestSHA256           string           `json:"proof_digest_sha256"`
}

type resEdge struct {
	to   int
	rev  int
	cap  int64
	orig int64
}

func addEdge(g [][]resEdge, u, v int, cap int64) {
	fwd := resEdge{to: v, rev: len(g[v]), cap: cap, orig: cap}
	bwd := resEdge{to: u, rev: len(g[u]), cap: 0, orig: 0}
	g[u] = append(g[u], fwd)
	g[v] = append(g[v], bwd)
}

func edgeBinaryLen(e resEdge, delta int64) int {
	// Goldberg & Rao (1998): heavy residual arcs r(e) >= 3*Delta receive length 0;
	// all lighter residual arcs receive length 1.
	if delta >= 1 && e.cap >= 3*delta {
		return 0
	}
	return 1
}

// zeroOneBFSToSink computes exact shortest binary-length distances dist[v] from v to sink t
// using a double-ended deque in O(|V| + |E|) time.
func zeroOneBFSToSink(g [][]resEdge, t int, delta int64) ([]int, int) {
	n := len(g)
	const infD = 1 << 29
	dist := make([]int, n)
	for i := range dist {
		dist[i] = infD
	}
	dist[t] = 0

	// Build reverse active adjacency with Goldberg-Rao binary lengths
	type revItem struct {
		from int
		w    int
	}
	revAdj := make([][]revItem, n)
	zeroCnt := 0
	for u := 0; u < n; u++ {
		for _, e := range g[u] {
			if e.cap <= 0 {
				continue
			}
			w := edgeBinaryLen(e, delta)
			if w == 0 {
				zeroCnt++
			}
			revAdj[e.to] = append(revAdj[e.to], revItem{from: u, w: w})
		}
	}

	// Two-ended ring / slice deque of capacity 2*n+4
	buf := make([]int, 4*(n+2))
	head := 2 * (n + 2)
	tail := head
	buf[tail] = t
	tail++

	for head < tail {
		v := buf[head]
		head++
		dv := dist[v]
		for _, in := range revAdj[v] {
			nd := dv + in.w
			if nd < dist[in.from] {
				dist[in.from] = nd
				if in.w == 0 {
					head--
					buf[head] = in.from
				} else {
					buf[tail] = in.from
					tail++
				}
			}
		}
	}
	return dist, zeroCnt
}

// tarjanZeroLengthSCCs contracts 0-length admissible arcs (cap >= 3*delta and dist[u] == dist[v])
// into Strongly Connected Components, returning comp[0..n-1] and non-trivial contracted SCC count.
func tarjanZeroLengthSCCs(g [][]resEdge, dist []int, delta int64) ([]int, int) {
	n := len(g)
	idx := make([]int, n)
	low := make([]int, n)
	onStack := make([]bool, n)
	comp := make([]int, n)
	for i := range idx {
		idx[i] = -1
		comp[i] = -1
	}
	var stack []int
	timer := 0
	numComp := 0
	nonTrivial := 0

	var dfs func(u int)
	dfs = func(u int) {
		idx[u] = timer
		low[u] = timer
		timer++
		stack = append(stack, u)
		onStack[u] = true

		for _, e := range g[u] {
			if e.cap <= 0 {
				continue
			}
			v := e.to
			if edgeBinaryLen(e, delta) == 0 && dist[u] == dist[v] {
				if idx[v] == -1 {
					dfs(v)
					if low[v] < low[u] {
						low[u] = low[v]
					}
				} else if onStack[v] && idx[v] < low[u] {
					low[u] = idx[v]
				}
			}
		}

		if low[u] == idx[u] {
			sz := 0
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack[w] = false
				comp[w] = numComp
				sz++
				if w == u {
					break
				}
			}
			if sz > 1 {
				nonTrivial++
			}
			numComp++
		}
	}

	for i := 0; i < n; i++ {
		if idx[i] == -1 {
			dfs(i)
		}
	}
	return comp, nonTrivial
}

// routeInsideZeroSCC finds a simple residual path from entry to exit inside a single 0-length SCC
// where all edges have positive residual capacity.
func routeInsideZeroSCC(g [][]resEdge, comp []int, cid, entry, exit int) ([]struct{ u, ei int }, int64, bool) {
	if entry == exit {
		return nil, infCap, true
	}
	n := len(g)
	prevU := make([]int, n)
	prevE := make([]int, n)
	for i := range prevU {
		prevU[i] = -1
	}
	prevU[entry] = entry
	q := []int{entry}
	for len(q) > 0 {
		u := q[0]
		q = q[1:]
		for ei, e := range g[u] {
			if e.cap <= 0 || comp[e.to] != cid || prevU[e.to] != -1 {
				continue
			}
			prevU[e.to] = u
			prevE[e.to] = ei
			if e.to == exit {
				var steps []struct{ u, ei int }
				bn := infCap
				for cur := exit; cur != entry; cur = prevU[cur] {
					pu := prevU[cur]
					pe := prevE[cur]
					if g[pu][pe].cap < bn {
						bn = g[pu][pe].cap
					}
					steps = append(steps, struct{ u, ei int }{u: pu, ei: pe})
				}
				for l, r := 0, len(steps)-1; l < r; l, r = l+1, r-1 {
					steps[l], steps[r] = steps[r], steps[l]
				}
				return steps, bn, true
			}
			q = append(q, e.to)
		}
	}
	return nil, 0, false
}

// solveGoldbergRao executes Goldberg & Rao's (1998) binary-length scaling blocking-flow algorithm
// followed by unit-length exact completion, returning residual graph and telemetry.
func solveGoldbergRao(n, s, t int, arcs []struct {
	u, v int
	cap  int64
}) ([][]resEdge, int64, int, int, int, int, int, int) {
	g := make([][]resEdge, n)
	maxCap := int64(0)
	for _, a := range arcs {
		addEdge(g, a.u, a.v, a.cap)
		if a.cap > maxCap {
			maxCap = a.cap
		}
	}
	if maxCap == 0 || s == t {
		return g, 0, 1, 0, 0, 0, 0, 0
	}

	m := max(1, len(arcs))
	lambda := int(math.Ceil(math.Min(math.Pow(float64(n), 2.0/3.0), math.Sqrt(float64(m)))))
	if lambda < 1 {
		lambda = 1
	}

	// Goldberg & Rao (1998, Section 2.1): initialize Delta = highest power of 2 <= max(1, U / max(3, Lambda))
	// so heavy residual arcs r(e) >= 3*Delta receive binary length 0 from the very first scaling epoch!
	initScale := max(int64(1), maxCap/int64(max(3, lambda)))
	delta := int64(1)
	for delta*2 <= initScale {
		delta *= 2
	}

	totalFlow := int64(0)
	scalingEpochs := 0
	binaryPhases := 0
	totalZeroEdges := 0
	totalContractedSCCs := 0
	totalAugments := 0

	const infD = 1 << 29

	// Goldberg-Rao binary-length scaling epochs for delta >= 1
	for delta >= 1 {
		scalingEpochs++
		phasesInEpoch := 0
		maxPhasesInEpoch := max(2, 2*lambda)

		for phasesInEpoch < maxPhasesInEpoch {
			dist, zeroCnt := zeroOneBFSToSink(g, t, delta)
			totalZeroEdges += zeroCnt
			if dist[s] >= infD {
				break
			}
			binaryPhases++
			phasesInEpoch++

			comp, sccCnt := tarjanZeroLengthSCCs(g, dist, delta)
			totalContractedSCCs += sccCnt

			// Build contracted supernode DAG of admissible cross-SCC arcs:
			// either (w==1 and dist[u] == dist[v]+1) or (w==0 and dist[u]==dist[v] with comp[u] != comp[v]).
			numC := 0
			for _, c := range comp {
				if c+1 > numC {
					numC = c + 1
				}
			}
			type dagEdge struct {
				origU  int
				origEI int
				origV  int
				toComp int
			}
			dag := make([][]dagEdge, numC)
			for u := 0; u < n; u++ {
				if dist[u] >= infD {
					continue
				}
				cu := comp[u]
				for ei, e := range g[u] {
					if e.cap <= 0 || dist[e.to] >= infD {
						continue
					}
					cv := comp[e.to]
					if cu == cv {
						continue
					}
					w := edgeBinaryLen(e, delta)
					if dist[u] == dist[e.to]+w {
						dag[cu] = append(dag[cu], dagEdge{
							origU:  u,
							origEI: ei,
							origV:  e.to,
							toComp: cv,
						})
					}
				}
			}

			// Cap total flow pushed in this contracted binary-length phase to delta so every
			// 0-length intra-SCC edge (initial cap >= 3*delta) retains ample residual capacity!
			phaseRemaining := delta
			ptr := make([]int, numC)
			cs := comp[s]
			ct := comp[t]

			var findSuperPath func(cu, curVertex int, limit int64) ([]struct{ u, ei int }, int64, bool)
			findSuperPath = func(cu, curVertex int, limit int64) ([]struct{ u, ei int }, int64, bool) {
				if cu == ct {
					intra, bn, ok := routeInsideZeroSCC(g, comp, ct, curVertex, t)
					if !ok {
						return nil, 0, false
					}
					if bn < limit {
						limit = bn
					}
					return intra, limit, true
				}
				for ptr[cu] < len(dag[cu]) {
					de := dag[cu][ptr[cu]]
					e := g[de.origU][de.origEI]
					if e.cap <= 0 {
						ptr[cu]++
						continue
					}
					intra, intraBN, ok := routeInsideZeroSCC(g, comp, cu, curVertex, de.origU)
					if !ok {
						ptr[cu]++
						continue
					}
					nextLim := limit
					if intraBN < nextLim {
						nextLim = intraBN
					}
					if e.cap < nextLim {
						nextLim = e.cap
					}
					subSteps, pushed, sok := findSuperPath(de.toComp, de.origV, nextLim)
					if sok && pushed > 0 {
						allSteps := make([]struct{ u, ei int }, 0, len(intra)+1+len(subSteps))
						allSteps = append(allSteps, intra...)
						allSteps = append(allSteps, struct{ u, ei int }{u: de.origU, ei: de.origEI})
						allSteps = append(allSteps, subSteps...)
						return allSteps, pushed, true
					}
					ptr[cu]++
				}
				return nil, 0, false
			}

			for phaseRemaining > 0 {
				steps, pushed, ok := findSuperPath(cs, s, phaseRemaining)
				if !ok || pushed <= 0 {
					break
				}
				for _, st := range steps {
					e := &g[st.u][st.ei]
					e.cap -= pushed
					g[e.to][e.rev].cap += pushed
				}
				totalFlow += pushed
				phaseRemaining -= pushed
				totalAugments++
				if cs == ct {
					// Direct intra-SCC path routed; refresh ptr or continue until phaseRemaining == 0
				}
			}
		}

		if delta == 1 {
			break
		}
		delta /= 2
	}

	// Final unit-length (l(e) == 1) exact blocking-flow sweep to saturate any remaining < 1-Delta paths
	for {
		dist := make([]int, n)
		for i := range dist {
			dist[i] = -1
		}
		dist[s] = 0
		q := []int{s}
		for len(q) > 0 {
			u := q[0]
			q = q[1:]
			for _, e := range g[u] {
				if e.cap > 0 && dist[e.to] == -1 {
					dist[e.to] = dist[u] + 1
					q = append(q, e.to)
				}
			}
		}
		if dist[t] == -1 {
			break
		}
		binaryPhases++
		ptr := make([]int, n)
		var dfs func(u int, pushed int64) int64
		dfs = func(u int, pushed int64) int64 {
			if pushed == 0 || u == t {
				return pushed
			}
			for ptr[u] < len(g[u]) {
				ei := ptr[u]
				e := g[u][ei]
				if e.cap > 0 && dist[e.to] == dist[u]+1 {
					tr := dfs(e.to, min(pushed, e.cap))
					if tr > 0 {
						g[u][ei].cap -= tr
						g[e.to][e.rev].cap += tr
						return tr
					}
				}
				ptr[u]++
			}
			return 0
		}
		for {
			tr := dfs(s, infCap)
			if tr == 0 {
				break
			}
			totalFlow += tr
			totalAugments++
		}
	}

	return g, totalFlow, lambda, scalingEpochs, binaryPhases, totalZeroEdges, totalContractedSCCs, totalAugments
}

func edmondsKarpOracle(n, s, t int, arcs []struct {
	u, v int
	cap  int64
}) int64 {
	g := make([][]resEdge, n)
	for _, a := range arcs {
		addEdge(g, a.u, a.v, a.cap)
	}
	var flow int64
	for {
		prevU := make([]int, n)
		prevE := make([]int, n)
		for i := range prevU {
			prevU[i] = -1
		}
		prevU[s] = s
		q := []int{s}
		for len(q) > 0 && prevU[t] == -1 {
			u := q[0]
			q = q[1:]
			for ei, e := range g[u] {
				if e.cap > 0 && prevU[e.to] == -1 {
					prevU[e.to] = u
					prevE[e.to] = ei
					q = append(q, e.to)
				}
			}
		}
		if prevU[t] == -1 {
			break
		}
		bn := infCap
		for cur := t; cur != s; cur = prevU[cur] {
			pu := prevU[cur]
			pe := prevE[cur]
			if g[pu][pe].cap < bn {
				bn = g[pu][pe].cap
			}
		}
		for cur := t; cur != s; cur = prevU[cur] {
			pu := prevU[cur]
			pe := prevE[cur]
			e := &g[pu][pe]
			e.cap -= bn
			g[e.to][e.rev].cap += bn
		}
		flow += bn
	}
	return flow
}

// PresetGoldbergBlockingSpec returns canonical deterministic topologies for Wave 88 (574th).
func PresetGoldbergBlockingSpec(preset, topologyName string) GoldbergBlockingSpec {
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "goldbergblocking-v92"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "goldberg_rao_binary_blocking_optimal"
	}

	switch p {
	case "warn_goldberg_blocking_margin":
		// Max flow = 122 Gbps vs 145 Gbps floor -> WARN
		return GoldbergBlockingSpec{
			TopologyName:    name,
			Preset:          p,
			SourceNode:      "ingress-pop-a",
			SinkNode:        "egress-core-z",
			DemandFloorGbps: 145,
			DirectedArcs: []DirectedArc{
				{FromNode: "ingress-pop-a", ToNode: "spine-b", CapacityGbps: 72},
				{FromNode: "ingress-pop-a", ToNode: "spine-c", CapacityGbps: 64},
				{FromNode: "spine-b", ToNode: "spine-c", CapacityGbps: 48},
				{FromNode: "spine-c", ToNode: "spine-b", CapacityGbps: 48},
				{FromNode: "spine-b", ToNode: "leaf-d", CapacityGbps: 62},
				{FromNode: "spine-c", ToNode: "leaf-e", CapacityGbps: 60},
				{FromNode: "leaf-d", ToNode: "egress-core-z", CapacityGbps: 62},
				{FromNode: "leaf-e", ToNode: "egress-core-z", CapacityGbps: 60},
			},
		}
	case "choke_goldberg_blocking_cut_breach":
		// Severe bottleneck cut = 44 Gbps vs 145 Gbps floor (< 50%) -> BLOCK
		return GoldbergBlockingSpec{
			TopologyName:    name,
			Preset:          p,
			SourceNode:      "ingress-pop-a",
			SinkNode:        "egress-core-z",
			DemandFloorGbps: 145,
			DirectedArcs: []DirectedArc{
				{FromNode: "ingress-pop-a", ToNode: "spine-b", CapacityGbps: 90},
				{FromNode: "ingress-pop-a", ToNode: "spine-c", CapacityGbps: 85},
				{FromNode: "spine-b", ToNode: "choke-d", CapacityGbps: 24},
				{FromNode: "spine-c", ToNode: "choke-d", CapacityGbps: 20},
				{FromNode: "choke-d", ToNode: "egress-core-z", CapacityGbps: 95},
			},
		}
	default:
		// Heavy intra-spine 0-length cycle (spine-b <-> spine-c 200 Gbps >= 3*64 at Delta=64) + 192 Gbps min-cut >= 145 Gbps -> PASS
		return GoldbergBlockingSpec{
			TopologyName:    name,
			Preset:          "goldberg_rao_binary_blocking_optimal",
			SourceNode:      "ingress-pop-a",
			SinkNode:        "egress-core-z",
			DemandFloorGbps: 145,
			DirectedArcs: []DirectedArc{
				{FromNode: "ingress-pop-a", ToNode: "spine-b", CapacityGbps: 200},
				{FromNode: "ingress-pop-a", ToNode: "spine-c", CapacityGbps: 200},
				{FromNode: "spine-b", ToNode: "spine-c", CapacityGbps: 200},
				{FromNode: "spine-c", ToNode: "spine-b", CapacityGbps: 200},
				{FromNode: "spine-b", ToNode: "leaf-d", CapacityGbps: 98},
				{FromNode: "spine-c", ToNode: "leaf-e", CapacityGbps: 94},
				{FromNode: "leaf-d", ToNode: "leaf-e", CapacityGbps: 64},
				{FromNode: "leaf-d", ToNode: "egress-core-z", CapacityGbps: 200},
				{FromNode: "leaf-e", ToNode: "egress-core-z", CapacityGbps: 200},
			},
		}
	}
}

// CertifyTopology is a convenience alias for CertifyGoldbergBlocking.
func CertifyTopology(spec GoldbergBlockingSpec) (*GoldbergBlockingReport, error) {
	return CertifyGoldbergBlocking(spec)
}

// CertifyGoldbergBlocking executes Goldberg & Rao's (574th) binary-length blocking-flow & min-cut certifier.
func CertifyGoldbergBlocking(spec GoldbergBlockingSpec) (*GoldbergBlockingReport, error) {
	if strings.TrimSpace(spec.TopologyName) == "" || strings.TrimSpace(spec.SourceNode) == "" ||
		strings.TrimSpace(spec.SinkNode) == "" || spec.SourceNode == spec.SinkNode ||
		len(spec.DirectedArcs) == 0 || spec.DemandFloorGbps <= 0 {
		return nil, ErrInvalidTopology
	}

	nodeSet := map[string]struct{}{
		spec.SourceNode: {},
		spec.SinkNode:   {},
	}
	for _, a := range spec.DirectedArcs {
		if strings.TrimSpace(a.FromNode) == "" || strings.TrimSpace(a.ToNode) == "" || a.CapacityGbps < 0 {
			return nil, ErrInvalidTopology
		}
		nodeSet[a.FromNode] = struct{}{}
		nodeSet[a.ToNode] = struct{}{}
	}
	names := make([]string, 0, len(nodeSet))
	for k := range nodeSet {
		names = append(names, k)
	}
	sort.Strings(names)
	idOf := make(map[string]int, len(names))
	for i, nm := range names {
		idOf[nm] = i
	}

	rawArcs := make([]struct {
		u, v int
		cap  int64
	}, len(spec.DirectedArcs))
	for i, a := range spec.DirectedArcs {
		rawArcs[i] = struct {
			u, v int
			cap  int64
		}{u: idOf[a.FromNode], v: idOf[a.ToNode], cap: a.CapacityGbps}
	}

	s := idOf[spec.SourceNode]
	t := idOf[spec.SinkNode]
	n := len(names)

	g, maxFlow, lambda, epochs, phases, zeroEdges, sccs, augments := solveGoldbergRao(n, s, t, rawArcs)
	ekFlow := edmondsKarpOracle(n, s, t, rawArcs)

	// Extract reachable source-side partition S in residual graph
	reach := make([]bool, n)
	reach[s] = true
	q := []int{s}
	for len(q) > 0 {
		u := q[0]
		q = q[1:]
		for _, e := range g[u] {
			if e.cap > 0 && !reach[e.to] {
				reach[e.to] = true
				q = append(q, e.to)
			}
		}
	}

	var partS, partT []string
	for i, nm := range names {
		if reach[i] {
			partS = append(partS, nm)
		} else {
			partT = append(partT, nm)
		}
	}

	// Compute certified min-cut capacity across (S, T) & check flow conservation
	minCut := int64(0)
	var crossing []CrossingCutArc
	netBalance := make([]int64, n)
	binInvOK := !reach[t]

	for u := 0; u < n; u++ {
		for _, e := range g[u] {
			if e.orig > 0 {
				sent := e.orig - e.cap
				if sent < 0 || sent > e.orig {
					binInvOK = false
				}
				netBalance[u] -= sent
				netBalance[e.to] += sent
				if reach[u] && !reach[e.to] {
					minCut += e.orig
					crossing = append(crossing, CrossingCutArc{
						FromNode:     names[u],
						ToNode:       names[e.to],
						CapacityGbps: e.orig,
					})
				}
			}
		}
	}

	consOK := netBalance[s] == -maxFlow && netBalance[t] == maxFlow
	for v := 0; v < n; v++ {
		if v != s && v != t && netBalance[v] != 0 {
			consOK = false
		}
	}
	dualityOK := maxFlow == minCut
	ekOK := maxFlow == ekFlow

	headroomRatio := float64(maxFlow) / float64(spec.DemandFloorGbps)
	riskPct := math.Round(math.Max(0, (1.5-headroomRatio)/1.5)*10000) / 100
	clampedRing := int(math.Round(math.Min(100, math.Max(8, math.Min(100, headroomRatio*100)))))

	verdict := "PASS"
	gateSafe := true
	assurance := 100
	if !dualityOK || !consOK || !binInvOK || !ekOK || maxFlow*2 < spec.DemandFloorGbps {
		verdict = "BLOCK_GOLDBERGBLOCKING_CHOKE_CUT"
		gateSafe = false
		assurance = 22
	} else if maxFlow < spec.DemandFloorGbps {
		verdict = "WARN_GOLDBERGBLOCKING_BINARY_MARGIN"
		gateSafe = false
		assurance = 68
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "goldbergblocking:574:%s:%s:%d:%d:%d:%d:%d:%s",
		spec.TopologyName, spec.Preset, n, len(spec.DirectedArcs), maxFlow, minCut, ekFlow, verdict)
	for _, c := range crossing {
		_, _ = fmt.Fprintf(h, "|%s->%s:%d", c.FromNode, c.ToNode, c.CapacityGbps)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	diag := fmt.Sprintf(
		"GoldbergBlocking(574th) |V|=%d |E|=%d lambda=%d epochs=%d phases=%d zeroSCCs=%d minCut=%d/%d Gbps (EK=%d) verdict=%s · sha256=%s…",
		n, len(spec.DirectedArcs), lambda, epochs, phases, sccs,
		minCut, spec.DemandFloorGbps, ekFlow, verdict, digest[:12],
	)

	return &GoldbergBlockingReport{
		ProofID:                     "grb_" + digest[:16],
		PrimitiveOrdinal:            PrimitiveOrdinal,
		TopologyName:                spec.TopologyName,
		Preset:                      spec.Preset,
		SourceNode:                  spec.SourceNode,
		SinkNode:                    spec.SinkNode,
		VerticesCount:               n,
		DirectedEdgesCount:          len(spec.DirectedArcs),
		LambdaDistanceBound:         lambda,
		DeltaScalingEpochs:          epochs,
		BinaryLengthPhases:          phases,
		ZeroLengthEdgesAssigned:     zeroEdges,
		ContractedZeroLengthSCCs:    sccs,
		BlockingAugmentations:       augments,
		CertifiedMaxFlowGbps:        maxFlow,
		CertifiedMinCutGbps:         minCut,
		EdmondsKarpOracleFlowGbps:   ekFlow,
		DemandFloorGbps:             spec.DemandFloorGbps,
		PartitionSourceSideS:        partS,
		PartitionSinkSideT:          partT,
		SaturatedCrossingArcs:       crossing,
		RiskUtilizationPct:          riskPct,
		ClampedRiskRingPct:          clampedRing,
		AssuranceScorePct:           assurance,
		MaxFlowEqualsMinCutOK:       dualityOK,
		FlowConservationValidOK:     consOK,
		BinaryLengthInvariantsAllOK: binInvOK,
		EdmondsKarpExactMatchOK:     ekOK,
		Diagnostic:                  diag,
		Verdict:                     verdict,
		GateGoldbergBlockingSafe:    gateSafe,
		ProofDigestSHA256:           digest,
	}, nil
}
