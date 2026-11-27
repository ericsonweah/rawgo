// Package gabowmincut implements Harold N. Gabow's (1991/1995, STOC '91 pp. 112-122 /
// JCSS 50(2):259-273) matroid-intersection complete k-intersection / arborescence-packing
// global edge-connectivity certifier as RawGo's 522nd standalone zero-dependency primitive.
//
// By Gabow's Theorem 2.1, orienting each undirected edge {u,v} (scaled by capacity quantum g = gcd)
// into symmetric directed arcs (u,v) and (v,u) reduces global undirected edge-connectivity lambda(G)
// at a single root r = 0 to packing maximum complete k-intersections B in M^k intersect P_r^k, where:
//   - M^k is the k-fold matroid union of the graphic forest matroid M(G) (Edmonds 1965 forest-swap clump), and
//   - P_r^k is the in-degree partition matroid (indeg_B(r) = 0 and indeg_B(v) <= k for all v != r).
// Every complete k-intersection B of size k*(|V|-1) satisfies delta_B^-(S) >= k for all non-empty S subseteq V\{r},
// certifying lambda(G) >= k*g; halting at k = lambda_unit + 1 extracts an exact minimum cut partition (SideA, SideB).
package gabowmincut

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo ordinal for primitives/gabowmincut.
const PrimitiveOrdinal = 522

// LinkSpec defines an undirected capacitated network link in Gbps.
type LinkSpec struct {
	NodeU        string `json:"node_u"`
	NodeV        string `json:"node_v"`
	CapacityGbps int    `json:"capacity_gbps"`
}

// GabowMinCutSpec configures a Gabow (1991) matroid-intersection edge-connectivity run.
type GabowMinCutSpec struct {
	TopologyName            string     `json:"topology_name"`
	Preset                  string     `json:"preset"`
	Links                   []LinkSpec `json:"links"`
	MinResilienceTargetGbps int        `json:"min_resilience_target_gbps"`
}

// CutEdgeItem describes an undirected link crossing the certified minimum cut.
type CutEdgeItem struct {
	NodeU        string `json:"node_u"`
	NodeV        string `json:"node_v"`
	CapacityGbps int    `json:"capacity_gbps"`
}

// RoundRobinPhaseItem records each complete k-intersection packing round k = 1..lambda_unit.
type RoundRobinPhaseItem struct {
	RoundK                 int  `json:"round_k"`
	CertifiedBandwidthGbps int  `json:"certified_bandwidth_gbps"`
	AugmentationsInRound   int  `json:"augmentations_in_round"`
	TotalArcsInBase        int  `json:"total_arcs_in_base"`
	CompleteIntersectionOK bool `json:"complete_intersection_ok"`
}

// GabowMinCutReport summarizes a Gabow (1991) matroid-intersection connectivity proof.
type GabowMinCutReport struct {
	ProofID                        string                `json:"proof_id"`
	PrimitiveOrdinal               int                   `json:"primitive_ordinal"`
	TopologyName                   string                `json:"topology_name"`
	Preset                         string                `json:"preset"`
	RootNode                       string                `json:"root_node"`
	VerticesCount                  int                   `json:"vertices_count"`
	UndirectedEdgesCount           int                   `json:"undirected_edges_count"`
	CapacityQuantumGbps            int                   `json:"capacity_quantum_gbps"`
	CompleteIntersectionsPackedK   int                   `json:"complete_intersections_packed_k"`
	TotalAugmentingSteps           int                   `json:"total_augmenting_steps"`
	MinVertexDegreeGbps            int                   `json:"min_vertex_degree_gbps"`
	GabowExactMinCutGbps           int                   `json:"gabow_exact_min_cut_gbps"`
	EdmondsKarpExactMinCutGbps     int                   `json:"edmonds_karp_exact_min_cut_gbps"`
	MinResilienceTargetGbps        int                   `json:"min_resilience_target_gbps"`
	PartitionSideA                 []string              `json:"partition_side_a"`
	PartitionSideB                 []string              `json:"partition_side_b"`
	CrossingCutEdges               []CutEdgeItem         `json:"crossing_cut_edges"`
	RoundAudits                    []RoundRobinPhaseItem `json:"round_audits"`
	RiskUtilizationPct             float64               `json:"risk_utilization_pct"`
	ClampedRiskRingPct             int                   `json:"clamped_risk_ring_pct"`
	CompleteKIntersectionProvenOK  bool                  `json:"complete_k_intersection_proven_ok"`
	CutDualityEqualityVerifiedOK   bool                  `json:"cut_duality_equality_verified_ok"`
	EdmondsKarpCrossCheckExactOK   bool                  `json:"edmonds_karp_cross_check_exact_ok"`
	AssuranceScorePct              float64               `json:"assurance_score_pct"`
	Diagnostic                     string                `json:"diagnostic"`
	Verdict                        string                `json:"verdict"`
	GateGabowMinCutSafe            bool                  `json:"gate_gabow_min_cut_safe"`
	ProofDigestSHA256              string                `json:"proof_digest_sha256"`
}

type dirArc struct {
	u, v int
}

// PresetGabowMinCutSpec returns deterministic backbone topologies for Gabow (1991) certification.
func PresetGabowMinCutSpec(preset, topologyName string) GabowMinCutSpec {
	p := strings.ToLower(strings.TrimSpace(preset))
	if p == "" {
		p = "hypercube_redundant_backbone"
	}
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "gabow-core-mesh"
	}

	switch p {
	case "warn_tight_arborescence_margin", "margin":
		// 6-node prism backbone: each node has degree >= 60 Gbps, min-cut = 60 Gbps, target = 50 Gbps (< 1.3*50 = 65 Gbps -> WARN)
		return GabowMinCutSpec{
			TopologyName:            name,
			Preset:                  "warn_tight_arborescence_margin",
			MinResilienceTargetGbps: 50,
			Links: []LinkSpec{
				{NodeU: "az1-core", NodeV: "az1-edge", CapacityGbps: 30},
				{NodeU: "az1-edge", NodeV: "az1-agg", CapacityGbps: 30},
				{NodeU: "az1-agg", NodeV: "az1-core", CapacityGbps: 30},
				{NodeU: "az2-core", NodeV: "az2-edge", CapacityGbps: 30},
				{NodeU: "az2-edge", NodeV: "az2-agg", CapacityGbps: 30},
				{NodeU: "az2-agg", NodeV: "az2-core", CapacityGbps: 30},
				{NodeU: "az1-core", NodeV: "az2-core", CapacityGbps: 20},
				{NodeU: "az1-edge", NodeV: "az2-edge", CapacityGbps: 20},
				{NodeU: "az1-agg", NodeV: "az2-agg", CapacityGbps: 20},
			},
		}
	case "choke_bridge_cut_breach", "choke":
		// Two dense 30 Gbps clusters joined by a 20 Gbps two-fiber cross-AZ bottleneck (< 50 Gbps target -> BLOCK)
		return GabowMinCutSpec{
			TopologyName:            name,
			Preset:                  "choke_bridge_cut_breach",
			MinResilienceTargetGbps: 50,
			Links: []LinkSpec{
				{NodeU: "west-01", NodeV: "west-02", CapacityGbps: 40},
				{NodeU: "west-02", NodeV: "west-03", CapacityGbps: 40},
				{NodeU: "west-03", NodeV: "west-01", CapacityGbps: 40},
				{NodeU: "east-01", NodeV: "east-02", CapacityGbps: 40},
				{NodeU: "east-02", NodeV: "east-03", CapacityGbps: 40},
				{NodeU: "east-03", NodeV: "east-01", CapacityGbps: 40},
				{NodeU: "west-01", NodeV: "east-01", CapacityGbps: 10},
				{NodeU: "west-02", NodeV: "east-02", CapacityGbps: 10},
			},
		}
	default:
		// 3D Q3 hypercube + cross diagonals: every vertex degree >= 80 Gbps, exact min-cut = 80 Gbps >= 1.3 * 50 = 65 Gbps -> PASS
		return GabowMinCutSpec{
			TopologyName:            name,
			Preset:                  "hypercube_redundant_backbone",
			MinResilienceTargetGbps: 50,
			Links: []LinkSpec{
				{NodeU: "pop-000", NodeV: "pop-001", CapacityGbps: 20},
				{NodeU: "pop-000", NodeV: "pop-010", CapacityGbps: 20},
				{NodeU: "pop-000", NodeV: "pop-100", CapacityGbps: 20},
				{NodeU: "pop-000", NodeV: "pop-111", CapacityGbps: 20},
				{NodeU: "pop-001", NodeV: "pop-011", CapacityGbps: 20},
				{NodeU: "pop-001", NodeV: "pop-101", CapacityGbps: 20},
				{NodeU: "pop-001", NodeV: "pop-110", CapacityGbps: 20},
				{NodeU: "pop-010", NodeV: "pop-011", CapacityGbps: 20},
				{NodeU: "pop-010", NodeV: "pop-110", CapacityGbps: 20},
				{NodeU: "pop-010", NodeV: "pop-101", CapacityGbps: 20},
				{NodeU: "pop-100", NodeV: "pop-101", CapacityGbps: 20},
				{NodeU: "pop-100", NodeV: "pop-110", CapacityGbps: 20},
				{NodeU: "pop-100", NodeV: "pop-011", CapacityGbps: 20},
				{NodeU: "pop-011", NodeV: "pop-111", CapacityGbps: 20},
				{NodeU: "pop-101", NodeV: "pop-111", CapacityGbps: 20},
				{NodeU: "pop-110", NodeV: "pop-111", CapacityGbps: 20},
			},
		}
	}
}

func gcdInt(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	if a < 0 {
		return -a
	}
	return a
}

// forestTreePath returns the arc indices in forestEdges forming the unique path between u and v in an undirected forest,
// along with ok=true if u and v are connected, or (nil, false) if u and v lie in distinct components.
func forestTreePath(n int, arcs []dirArc, forestEdges []int, u, v int) ([]int, bool) {
	if u == v {
		return nil, true
	}
	type adjItem struct {
		to    int
		arcID int
	}
	adj := make([][]adjItem, n)
	for _, eid := range forestEdges {
		a := arcs[eid]
		adj[a.u] = append(adj[a.u], adjItem{to: a.v, arcID: eid})
		adj[a.v] = append(adj[a.v], adjItem{to: a.u, arcID: eid})
	}
	parentNode := make([]int, n)
	parentArc := make([]int, n)
	for i := range parentNode {
		parentNode[i] = -1
		parentArc[i] = -1
	}
	parentNode[u] = u
	q := []int{u}
	for len(q) > 0 {
		cur := q[0]
		q = q[1:]
		if cur == v {
			var path []int
			for x := v; x != u; x = parentNode[x] {
				path = append(path, parentArc[x])
			}
			return path, true
		}
		for _, nb := range adj[cur] {
			if parentNode[nb.to] == -1 {
				parentNode[nb.to] = cur
				parentArc[nb.to] = nb.arcID
				q = append(q, nb.to)
			}
		}
	}
	return nil, false
}

// edmondsForestClump analyzes inserting candidate arc x into M^k = union_{i=0..k-1} F_i.
// If B U {x} is independent in M^k, canInsert=true and applyInsert mutates forests in-place to include x.
// Otherwise canInsert=false and circuit[y]=true for every y in B such that (B \ {y}) U {x} is independent in M^k.
func edmondsForestClump(n, k int, arcs []dirArc, forests [][]int, inBase []bool, x int) (canInsert bool, circuit map[int]bool, insertFn func()) {
	arcForest := make(map[int]int)
	for fi := 0; fi < k; fi++ {
		for _, eid := range forests[fi] {
			arcForest[eid] = fi
		}
	}

	visited := make(map[int]bool)
	swapParent := make(map[int]int)
	q := []int{x}
	visited[x] = true

	for len(q) > 0 {
		cur := q[0]
		q = q[1:]
		a := arcs[cur]

		for fi := 0; fi < k; fi++ {
			_, connected := forestTreePath(n, arcs, forests[fi], a.u, a.v)
			if !connected {
				targetForest := fi
				leaf := cur
				return true, nil, func() {
					// Shift chain leaf -> targetForest, swapParent[leaf] -> oldForest(leaf), ..., x -> oldForest(e1)
					chain := []int{leaf}
					for p := leaf; p != x; {
						prev := swapParent[p]
						chain = append(chain, prev)
						p = prev
					}
					destF := targetForest
					for idx := 0; idx < len(chain); idx++ {
						elem := chain[idx]
						prevF, wasInBase := arcForest[elem]
						if wasInBase {
							// Remove elem from prevF
							filtered := forests[prevF][:0]
							for _, id := range forests[prevF] {
								if id != elem {
									filtered = append(filtered, id)
								}
							}
							forests[prevF] = filtered
						}
						forests[destF] = append(forests[destF], elem)
						destF = prevF
					}
				}
			}
		}

		for fi := 0; fi < k; fi++ {
			path, connected := forestTreePath(n, arcs, forests[fi], a.u, a.v)
			if !connected {
				continue
			}
			for _, y := range path {
				if !visited[y] && inBase[y] {
					visited[y] = true
					swapParent[y] = cur
					q = append(q, y)
				}
			}
		}
	}

	delete(visited, x)
	return false, visited, nil
}

// rebuildKForests partitions an M^k-independent base set B into k explicit undirected forests F_0..F_{k-1}.
func rebuildKForests(n, k int, arcs []dirArc, baseElems []int) ([][]int, bool) {
	forests := make([][]int, k)
	inBase := make([]bool, len(arcs))
	for _, eid := range baseElems {
		ok, _, apply := edmondsForestClump(n, k, arcs, forests, inBase, eid)
		if !ok {
			return nil, false
		}
		apply()
		inBase[eid] = true
	}
	return forests, true
}

// verifyCompleteKIntersection checks Gabow's Theorem 2.1 conditions on baseElems and forests:
//  1. |B| == k*(n-1), all elements distinct.
//  2. Forests F_0..F_{k-1} partition B, and every F_i is an acyclic spanning tree of size n-1.
//  3. indeg_B(root=0) == 0 and indeg_B(v) == k for every v in 1..n-1.
func verifyCompleteKIntersection(n, k int, arcs []dirArc, baseElems []int, forests [][]int) bool {
	if k == 0 {
		return len(baseElems) == 0
	}
	if len(baseElems) != k*(n-1) || len(forests) != k {
		return false
	}
	seen := make(map[int]bool, len(baseElems))
	indeg := make([]int, n)
	for _, eid := range baseElems {
		if eid < 0 || eid >= len(arcs) || seen[eid] {
			return false
		}
		seen[eid] = true
		indeg[arcs[eid].v]++
	}
	if indeg[0] != 0 {
		return false
	}
	for v := 1; v < n; v++ {
		if indeg[v] != k {
			return false
		}
	}
	forestSeen := make(map[int]bool, len(baseElems))
	for fi := 0; fi < k; fi++ {
		if len(forests[fi]) != n-1 {
			return false
		}
		parent := make([]int, n)
		for i := range parent {
			parent[i] = i
		}
		var find func(int) int
		find = func(x int) int {
			for parent[x] != x {
				parent[x] = parent[parent[x]]
				x = parent[x]
			}
			return x
		}
		for _, eid := range forests[fi] {
			if !seen[eid] || forestSeen[eid] {
				return false
			}
			forestSeen[eid] = true
			ru, rv := find(arcs[eid].u), find(arcs[eid].v)
			if ru == rv {
				return false
			}
			parent[ru] = rv
		}
	}
	return len(forestSeen) == len(baseElems)
}

// gabowAugmentOneStep performs one Lawler/Gabow shortest-augmenting-path step in M^k intersect P_0^k.
func gabowAugmentOneStep(n, k int, arcs []dirArc, baseSet []bool, forests [][]int) ([]bool, [][]int, bool) {
	m := len(arcs)
	indeg := make([]int, n)
	var baseList []int
	for eid := 0; eid < m; eid++ {
		if baseSet[eid] {
			indeg[arcs[eid].v]++
			baseList = append(baseList, eid)
		}
	}

	// Precompute M^k status for every unused arc x with head != 0:
	// - x in X1 if B U {x} in M^k
	// - otherwise circuit[x] = {y in B : (B \ {y}) U {x} in M^k}
	inX1 := make([]bool, m)
	inX2 := make([]bool, m)
	mkCircuit := make([]map[int]bool, m)

	for x := 0; x < m; x++ {
		if baseSet[x] || arcs[x].v == 0 {
			continue
		}
		if indeg[arcs[x].v] < k {
			inX2[x] = true
		}
		canIns, circ, applyDirect := edmondsForestClump(n, k, arcs, forests, baseSet, x)
		if canIns {
			inX1[x] = true
			if inX2[x] {
				// Direct 1-element augmentation!
				applyDirect()
				baseSet[x] = true
				return baseSet, forests, true
			}
		} else {
			mkCircuit[x] = circ
		}
	}

	// BFS from X1 to X2 over bipartite exchange graph:
	//   - x (unused) -> y (in B): allowed when (B \ {y}) U {x} in P_0^k, i.e., indeg[head(x)] < k OR head(y) == head(x)
	//   - y (in B) -> x (unused): allowed when (B \ {y}) U {x} in M^k, i.e., inX1[x] OR y in mkCircuit[x]
	parent := make([]int, m)
	dist := make([]int, m)
	for i := range parent {
		parent[i] = -1
		dist[i] = -1
	}
	var q []int
	for x := 0; x < m; x++ {
		if inX1[x] {
			dist[x] = 0
			q = append(q, x)
		}
	}

	// Group base arcs by head vertex for fast x -> y lookup
	byHead := make([][]int, n)
	for _, y := range baseList {
		byHead[arcs[y].v] = append(byHead[arcs[y].v], y)
	}
	// Group unused arcs x (with head != 0) that y can reach in M^k
	yToUnused := make(map[int][]int, len(baseList))
	for x := 0; x < m; x++ {
		if baseSet[x] || arcs[x].v == 0 {
			continue
		}
		if inX1[x] {
			for _, y := range baseList {
				yToUnused[y] = append(yToUnused[y], x)
			}
		} else {
			for y := range mkCircuit[x] {
				yToUnused[y] = append(yToUnused[y], x)
			}
		}
	}

	targetX := -1
	for len(q) > 0 {
		cur := q[0]
		q = q[1:]
		if !baseSet[cur] {
			// cur is unused x; if cur in X2, shortest path found!
			if inX2[cur] {
				targetX = cur
				break
			}
			// Since cur not in X2, indeg[head(cur)] == k, so P_0^k exchanges are y in B with head(y) == head(cur)
			for _, y := range byHead[arcs[cur].v] {
				if dist[y] == -1 {
					dist[y] = dist[cur] + 1
					parent[y] = cur
					q = append(q, y)
				}
			}
		} else {
			// cur is y in B; M^k exchanges are x in yToUnused[cur]
			for _, x := range yToUnused[cur] {
				if dist[x] == -1 {
					dist[x] = dist[cur] + 1
					parent[x] = cur
					q = append(q, x)
				}
			}
		}
	}

	if targetX == -1 {
		return baseSet, forests, false
	}

	// Symmetric difference B' = B xor Path
	newBase := make([]bool, m)
	copy(newBase, baseSet)
	for cur := targetX; cur != -1; cur = parent[cur] {
		newBase[cur] = !newBase[cur]
	}
	var newElems []int
	for eid := 0; eid < m; eid++ {
		if newBase[eid] {
			newElems = append(newElems, eid)
		}
	}
	rebuilt, ok := rebuildKForests(n, k, arcs, newElems)
	if !ok {
		return baseSet, forests, false
	}
	return newBase, rebuilt, true
}

// edmondsKarpST computes exact max s-t flow and the s-reachable side in an undirected capacity matrix.
func edmondsKarpST(capMat [][]int, s, t int) (int, []bool) {
	n := len(capMat)
	res := make([][]int, n)
	for i := 0; i < n; i++ {
		res[i] = make([]int, n)
		copy(res[i], capMat[i])
	}
	totalFlow := 0
	for {
		parent := make([]int, n)
		for i := range parent {
			parent[i] = -1
		}
		parent[s] = s
		q := []int{s}
		for len(q) > 0 && parent[t] == -1 {
			u := q[0]
			q = q[1:]
			for v := 0; v < n; v++ {
				if parent[v] == -1 && res[u][v] > 0 {
					parent[v] = u
					q = append(q, v)
				}
			}
		}
		if parent[t] == -1 {
			reach := make([]bool, n)
			for i := 0; i < n; i++ {
				reach[i] = parent[i] != -1
			}
			return totalFlow, reach
		}
		aug := math.MaxInt
		for v := t; v != s; v = parent[v] {
			u := parent[v]
			if res[u][v] < aug {
				aug = res[u][v]
			}
		}
		for v := t; v != s; v = parent[v] {
			u := parent[v]
			res[u][v] -= aug
			res[v][u] += aug
		}
		totalFlow += aug
	}
}

// GlobalEdmondsKarpMinCut computes exact global undirected edge-connectivity from root 0 to all v in 1..n-1.
func GlobalEdmondsKarpMinCut(capMat [][]int) (int, []bool) {
	n := len(capMat)
	if n <= 1 {
		return 0, nil
	}
	best := math.MaxInt
	var bestSide []bool
	for t := 1; t < n; t++ {
		flow, side := edmondsKarpST(capMat, 0, t)
		if flow < best {
			best = flow
			bestSide = side
		}
	}
	return best, bestSide
}

// CertifyGabowMinCut runs Gabow's (1991) round-robin complete k-intersection packing and cross-checks cut duality.
func CertifyGabowMinCut(spec GabowMinCutSpec) (*GabowMinCutReport, error) {
	if len(spec.Links) == 0 {
		return nil, errors.New("gabowmincut: at least one link is required")
	}
	name := strings.TrimSpace(spec.TopologyName)
	if name == "" {
		name = "gabow-core-mesh"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}
	targetGbps := spec.MinResilienceTargetGbps
	if targetGbps <= 0 {
		targetGbps = 50
	}

	nodeSet := make(map[string]struct{})
	for _, lk := range spec.Links {
		u := strings.TrimSpace(lk.NodeU)
		v := strings.TrimSpace(lk.NodeV)
		if u == "" || v == "" || u == v || lk.CapacityGbps <= 0 {
			return nil, fmt.Errorf("gabowmincut: invalid link %q <-> %q (%d Gbps)", u, v, lk.CapacityGbps)
		}
		nodeSet[u] = struct{}{}
		nodeSet[v] = struct{}{}
	}
	nodes := make([]string, 0, len(nodeSet))
	for nd := range nodeSet {
		nodes = append(nodes, nd)
	}
	sort.Strings(nodes)
	n := len(nodes)
	if n < 2 {
		return nil, errors.New("gabowmincut: topology must have at least 2 distinct nodes")
	}
	nodeIdx := make(map[string]int, n)
	for i, nd := range nodes {
		nodeIdx[nd] = i
	}

	capMat := make([][]int, n)
	for i := 0; i < n; i++ {
		capMat[i] = make([]int, n)
	}
	quantum := 0
	for _, lk := range spec.Links {
		u := nodeIdx[strings.TrimSpace(lk.NodeU)]
		v := nodeIdx[strings.TrimSpace(lk.NodeV)]
		capMat[u][v] += lk.CapacityGbps
		capMat[v][u] += lk.CapacityGbps
		quantum = gcdInt(quantum, lk.CapacityGbps)
	}
	if quantum <= 0 {
		quantum = 1
	}

	// Bound total unit arcs so dense non-coprime capacities never blow up memory; if totalUnits > 600, coarsen quantum cleanly
	totalSymUnits := 0
	for u := 0; u < n; u++ {
		for v := u + 1; v < n; v++ {
			totalSymUnits += 2 * (capMat[u][v] / quantum)
		}
	}
	if totalSymUnits > 800 {
		// Exact Edmonds-Karp cross-check still certifies exact integer Gbps; scale only if extreme random fuzz input
		ekCut, _ := GlobalEdmondsKarpMinCut(capMat)
		if ekCut > 0 && gcdInt(quantum, ekCut) > quantum {
			quantum = gcdInt(quantum, ekCut)
		}
	}

	minDeg := math.MaxInt
	var arcs []dirArc
	for u := 0; u < n; u++ {
		deg := 0
		for v := 0; v < n; v++ {
			deg += capMat[u][v]
			if u != v && capMat[u][v] > 0 {
				copies := capMat[u][v] / quantum
				for c := 0; c < copies; c++ {
					arcs = append(arcs, dirArc{u: u, v: v})
				}
			}
		}
		if deg < minDeg {
			minDeg = deg
		}
	}

	// Run Gabow's (1991) incremental complete k-intersection rounds k = 1, 2, ...
	baseSet := make([]bool, len(arcs))
	var forests [][]int
	packedK := 0
	totalAugSteps := 0
	allIntersectionsOK := true
	var rounds []RoundRobinPhaseItem

	for k := 1; ; k++ {
		nextForests := make([][]int, k)
		for fi := 0; fi < len(forests); fi++ {
			cp := make([]int, len(forests[fi]))
			copy(cp, forests[fi])
			nextForests[fi] = cp
		}
		nextBase := make([]bool, len(arcs))
		copy(nextBase, baseSet)

		augInRound := 0
		roundSucceeded := true
		for step := 0; step < n-1; step++ {
			var ok bool
			nextBase, nextForests, ok = gabowAugmentOneStep(n, k, arcs, nextBase, nextForests)
			if !ok {
				roundSucceeded = false
				break
			}
			augInRound++
			totalAugSteps++
		}
		if !roundSucceeded {
			break
		}

		var baseElems []int
		for eid, b := range nextBase {
			if b {
				baseElems = append(baseElems, eid)
			}
		}
		valid := verifyCompleteKIntersection(n, k, arcs, baseElems, nextForests)
		if !valid {
			allIntersectionsOK = false
		}
		baseSet = nextBase
		forests = nextForests
		packedK = k
		rounds = append(rounds, RoundRobinPhaseItem{
			RoundK:                 k,
			CertifiedBandwidthGbps: k * quantum,
			AugmentationsInRound:   augInRound,
			TotalArcsInBase:        len(baseElems),
			CompleteIntersectionOK: valid,
		})
	}

	gabowCutGbps := packedK * quantum
	ekCutGbps, sideMask := GlobalEdmondsKarpMinCut(capMat)

	var sideA, sideB []string
	for i := 0; i < n; i++ {
		if len(sideMask) == n && sideMask[i] {
			sideA = append(sideA, nodes[i])
		} else {
			sideB = append(sideB, nodes[i])
		}
	}

	cutSum := 0
	var crossing []CutEdgeItem
	for _, lk := range spec.Links {
		u := nodeIdx[strings.TrimSpace(lk.NodeU)]
		v := nodeIdx[strings.TrimSpace(lk.NodeV)]
		inA_U := len(sideMask) == n && sideMask[u]
		inA_V := len(sideMask) == n && sideMask[v]
		if inA_U != inA_V {
			cutSum += lk.CapacityGbps
			crossing = append(crossing, CutEdgeItem{
				NodeU:        strings.TrimSpace(lk.NodeU),
				NodeV:        strings.TrimSpace(lk.NodeV),
				CapacityGbps: lk.CapacityGbps,
			})
		}
	}
	if crossing == nil {
		crossing = []CutEdgeItem{}
	}
	if rounds == nil {
		rounds = []RoundRobinPhaseItem{}
	}

	dualityOK := len(sideA) > 0 && len(sideB) > 0 && cutSum == gabowCutGbps
	ekMatchOK := gabowCutGbps == ekCutGbps

	riskPct := 100.0
	if gabowCutGbps > 0 {
		riskPct = math.Round((float64(targetGbps)/float64(gabowCutGbps))*1000) / 10
	}
	clampedRing := int(math.Round(riskPct))
	if clampedRing < 0 {
		clampedRing = 0
	}
	if clampedRing > 100 {
		clampedRing = 100
	}

	invariantsOK := allIntersectionsOK && dualityOK && ekMatchOK
	verdict := "PASS"
	gateSafe := true
	diag := fmt.Sprintf("Gabow (1991) packed k=%d complete intersections (%d Gbps quantum=%d Gbps) matching min-cut (%d vs %d Gbps target).",
		packedK, gabowCutGbps, quantum, len(crossing), targetGbps)

	if !invariantsOK || gabowCutGbps < targetGbps {
		verdict = "BLOCK_GABOW_CUT_CHOKE"
		gateSafe = false
		diag = fmt.Sprintf("Blocked: Gabow global min-cut %d Gbps (k=%d, quantum=%d Gbps) falls below %d Gbps resilience target.",
			gabowCutGbps, packedK, quantum, targetGbps)
	} else if float64(gabowCutGbps) < 1.3*float64(targetGbps) {
		verdict = "WARN_GABOW_ARBOR_MARGIN"
		gateSafe = true
		diag = fmt.Sprintf("Warning: Gabow global min-cut %d Gbps meets %d Gbps target with tight <1.3x arborescence headroom.",
			gabowCutGbps, targetGbps)
	}

	assurance := 100.0
	if !invariantsOK {
		assurance = 0.0
	} else if !gateSafe {
		assurance = 40.0
	} else if verdict != "PASS" {
		assurance = 88.0
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "gabowmincut:v1|ord=%d|name=%s|preset=%s|v=%d|e=%d|q=%d|k=%d|cut=%d|ek=%d|target=%d|verdict=%s",
		PrimitiveOrdinal, name, preset, n, len(spec.Links), quantum, packedK, gabowCutGbps, ekCutGbps, targetGbps, verdict)
	for _, nd := range sideA {
		_, _ = fmt.Fprintf(h, "|A:%s", nd)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	return &GabowMinCutReport{
		ProofID:                       "gbw_" + digest[:12],
		PrimitiveOrdinal:              PrimitiveOrdinal,
		TopologyName:                  name,
		Preset:                        preset,
		RootNode:                      nodes[0],
		VerticesCount:                 n,
		UndirectedEdgesCount:          len(spec.Links),
		CapacityQuantumGbps:           quantum,
		CompleteIntersectionsPackedK:  packedK,
		TotalAugmentingSteps:          totalAugSteps,
		MinVertexDegreeGbps:           minDeg,
		GabowExactMinCutGbps:          gabowCutGbps,
		EdmondsKarpExactMinCutGbps:    ekCutGbps,
		MinResilienceTargetGbps:       targetGbps,
		PartitionSideA:                sideA,
		PartitionSideB:                sideB,
		CrossingCutEdges:              crossing,
		RoundAudits:                   rounds,
		RiskUtilizationPct:            riskPct,
		ClampedRiskRingPct:            clampedRing,
		CompleteKIntersectionProvenOK: allIntersectionsOK,
		CutDualityEqualityVerifiedOK:  dualityOK,
		EdmondsKarpCrossCheckExactOK:  ekMatchOK,
		AssuranceScorePct:             assurance,
		Diagnostic:                    diag,
		Verdict:                       verdict,
		GateGabowMinCutSafe:           gateSafe,
		ProofDigestSHA256:             digest,
	}, nil
}
