package biconnected

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// MeshEdge represents an undirected supervision link {U, V}.
type MeshEdge struct {
	EdgeLabel string `json:"edge_label"`
	U         int    `json:"u"`
	V         int    `json:"v"`
}

// BiconnectedSpec configures the Hopcroft-Tarjan O(V + E) edge-stack biconnected components certifier.
type BiconnectedSpec struct {
	MeshName                string     `json:"mesh_name"`
	Preset                  string     `json:"preset"`
	NodeNames               []string   `json:"node_names"`
	Edges                   []MeshEdge `json:"edges"`
	MaxAllowedCutVertices   int        `json:"max_allowed_cut_vertices"`
	MaxCutDisconnectedNodes int        `json:"max_cut_disconnected_nodes"`
}

// BiconnectedBlockItem records one maximal 2-vertex-connected block extracted from the Hopcroft-Tarjan edge stack.
type BiconnectedBlockItem struct {
	BlockID           int      `json:"block_id"`
	VerticesCount     int      `json:"vertices_count"`
	EdgesCount        int      `json:"edges_count"`
	MemberNodes       []string `json:"member_nodes"`
	BoundaryCutCount  int      `json:"boundary_cut_count"`
	BlockRole         string   `json:"block_role"`
	ClampedDensityPct int      `json:"clamped_density_pct"`
}

// BiconnectedReport summarizes Hopcroft-Tarjan O(V + E) biconnected block and articulation cut-vertex certification.
type BiconnectedReport struct {
	ProofID                     string                 `json:"proof_id"`
	MeshName                    string                 `json:"mesh_name"`
	Preset                      string                 `json:"preset"`
	VerticesCount               int                    `json:"vertices_count"`
	EdgesCount                  int                    `json:"edges_count"`
	BlocksCount                 int                    `json:"blocks_count"`
	ArticulationCutCount        int                    `json:"articulation_cut_count"`
	MaxAllowedCutVertices       int                    `json:"max_allowed_cut_vertices"`
	ArticulationCutVertices     []string               `json:"articulation_cut_vertices"`
	WorstCutDisconnectedNodes   int                    `json:"worst_cut_disconnected_nodes"`
	MaxCutDisconnectedCap       int                    `json:"max_cut_disconnected_cap"`
	EdgeStackPushes             int                    `json:"edge_stack_pushes"`
	EdgeStackBlockPops          int                    `json:"edge_stack_block_pops"`
	BlockCutTreeNodes           int                    `json:"block_cut_tree_nodes"`
	BlockCutTreeEdges           int                    `json:"block_cut_tree_edges"`
	ExposureUtilizationPct      float64                `json:"exposure_utilization_pct"`
	ClampedExposureRingPct      int                    `json:"clamped_exposure_ring_pct"`
	EdgePartitionExactVerified  bool                   `json:"edge_partition_exact_verified"`
	BlockCutTreeAcyclicVerified bool                   `json:"block_cut_tree_acyclic_verified"`
	VertexRemovalAgreementOK    bool                   `json:"vertex_removal_agreement_ok"`
	AssuranceScorePct           int                    `json:"assurance_score_pct"`
	Diagnostic                  string                 `json:"diagnostic"`
	Blocks                      []BiconnectedBlockItem `json:"blocks"`
	Verdict                     string                 `json:"verdict"`
	GateBiconnectedSafe         bool                   `json:"gate_biconnected_safe"`
	ProofDigestSHA256           string                 `json:"proof_digest_sha256"`
}

// PresetBiconnectedSpec returns deterministic supervision meshes for Hopcroft-Tarjan biconnected certification.
func PresetBiconnectedSpec(preset, name string) BiconnectedSpec {
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		cleanName = "hopcroft-tarjan-bcc-v56"
	}
	cleanPreset := strings.TrimSpace(preset)
	if cleanPreset == "" {
		cleanPreset = "certified_hopcroft_tarjan_2vertex_mesh"
	}

	nodes := []string{
		"ctrl_ring_0",
		"ctrl_ring_1",
		"ctrl_ring_2",
		"ctrl_ring_3",
		"mesh_chord_4",
		"mesh_chord_5",
		"quorum_hub_6",
		"quorum_hub_7",
	}

	switch cleanPreset {
	case "peripheral_leaf_cut_vertex_near_cap_warn":
		// Core 7-node biconnected mesh (0..6) plus 1 peripheral leaf node 7 attached via cut-vertex 6:
		// 1 articulation vertex (cap = 1), removing node 6 isolates 1 leaf node vs cap = 1 -> 88% exposure warn.
		return BiconnectedSpec{
			MeshName:                cleanName,
			Preset:                  cleanPreset,
			NodeNames:               nodes,
			MaxAllowedCutVertices:   1,
			MaxCutDisconnectedNodes: 2,
			Edges: []MeshEdge{
				{EdgeLabel: "ring_0_1", U: 0, V: 1},
				{EdgeLabel: "ring_1_2", U: 1, V: 2},
				{EdgeLabel: "ring_2_3", U: 2, V: 3},
				{EdgeLabel: "ring_3_4", U: 3, V: 4},
				{EdgeLabel: "ring_4_5", U: 4, V: 5},
				{EdgeLabel: "ring_5_6", U: 5, V: 6},
				{EdgeLabel: "ring_6_0", U: 6, V: 0},
				{EdgeLabel: "chord_0_3", U: 0, V: 3},
				{EdgeLabel: "chord_2_5", U: 2, V: 5},
				{EdgeLabel: "leaf_bridge_6_7", U: 6, V: 7},
			},
		}
	case "central_articulation_spof_split_breach":
		// Hourglass topology joined solely at central SPOF node 3:
		// Left cycle (0-1-2-3-0) and right cycle (3-4-5-6-7-3) split into 4 isolated nodes upon removing node 3!
		return BiconnectedSpec{
			MeshName:                cleanName,
			Preset:                  cleanPreset,
			NodeNames:               nodes,
			MaxAllowedCutVertices:   0,
			MaxCutDisconnectedNodes: 1,
			Edges: []MeshEdge{
				{EdgeLabel: "left_0_1", U: 0, V: 1},
				{EdgeLabel: "left_1_2", U: 1, V: 2},
				{EdgeLabel: "left_2_3", U: 2, V: 3},
				{EdgeLabel: "left_3_0", U: 3, V: 0},
				{EdgeLabel: "right_3_4", U: 3, V: 4},
				{EdgeLabel: "right_4_5", U: 4, V: 5},
				{EdgeLabel: "right_5_6", U: 5, V: 6},
				{EdgeLabel: "right_6_7", U: 6, V: 7},
				{EdgeLabel: "right_7_3", U: 7, V: 3},
			},
		}
	default:
		// Globally 2-vertex-connected chorded prism mesh: 1 single biconnected block, 0 articulation cut-vertices!
		return BiconnectedSpec{
			MeshName:                cleanName,
			Preset:                  "certified_hopcroft_tarjan_2vertex_mesh",
			NodeNames:               nodes,
			MaxAllowedCutVertices:   1,
			MaxCutDisconnectedNodes: 2,
			Edges: []MeshEdge{
				{EdgeLabel: "prism_0_1", U: 0, V: 1},
				{EdgeLabel: "prism_1_2", U: 1, V: 2},
				{EdgeLabel: "prism_2_3", U: 2, V: 3},
				{EdgeLabel: "prism_3_0", U: 3, V: 0},
				{EdgeLabel: "prism_4_5", U: 4, V: 5},
				{EdgeLabel: "prism_5_6", U: 5, V: 6},
				{EdgeLabel: "prism_6_7", U: 6, V: 7},
				{EdgeLabel: "prism_7_4", U: 7, V: 4},
				{EdgeLabel: "rung_0_4", U: 0, V: 4},
				{EdgeLabel: "rung_1_5", U: 1, V: 5},
				{EdgeLabel: "rung_2_6", U: 2, V: 6},
				{EdgeLabel: "rung_3_7", U: 3, V: 7},
			},
		}
	}
}

type adjEdge struct {
	to     int
	edgeID int
}

// CertifyBiconnected executes Hopcroft & Tarjan's O(V + E) edge-stack biconnected components & cut-vertex certifier.
func CertifyBiconnected(spec BiconnectedSpec) (*BiconnectedReport, error) {
	vCount := len(spec.NodeNames)
	if vCount < 3 {
		return nil, errors.New("biconnected: at least 3 supervision mesh nodes required")
	}
	if len(spec.Edges) < 2 {
		return nil, errors.New("biconnected: at least 2 undirected mesh edges required")
	}
	for i, nm := range spec.NodeNames {
		if strings.TrimSpace(nm) == "" {
			return nil, fmt.Errorf("biconnected: empty node name at index %d", i)
		}
	}

	// Deduplicate undirected simple edges.
	type pairKey struct{ a, b int }
	seenEdge := make(map[pairKey]bool)
	var cleanEdges []MeshEdge
	for idx, e := range spec.Edges {
		if e.U < 0 || e.U >= vCount || e.V < 0 || e.V >= vCount || e.U == e.V {
			return nil, fmt.Errorf("biconnected: invalid edge endpoints (%d, %d) at index %d", e.U, e.V, idx)
		}
		a, b := e.U, e.V
		if a > b {
			a, b = b, a
		}
		pk := pairKey{a: a, b: b}
		if seenEdge[pk] {
			continue
		}
		seenEdge[pk] = true
		cleanEdges = append(cleanEdges, e)
	}
	eCount := len(cleanEdges)

	adj := make([][]adjEdge, vCount)
	for eid, e := range cleanEdges {
		adj[e.U] = append(adj[e.U], adjEdge{to: e.V, edgeID: eid})
		adj[e.V] = append(adj[e.V], adjEdge{to: e.U, edgeID: eid})
	}

	// Check whole-mesh connectivity first.
	connVis := make([]bool, vCount)
	q := []int{0}
	connVis[0] = true
	for len(q) > 0 {
		cur := q[0]
		q = q[1:]
		for _, nb := range adj[cur] {
			if !connVis[nb.to] {
				connVis[nb.to] = true
				q = append(q, nb.to)
			}
		}
	}
	for u := 0; u < vCount; u++ {
		if !connVis[u] {
			return nil, fmt.Errorf("biconnected: supervision mesh is disconnected at node %s", spec.NodeNames[u])
		}
	}

	disc := make([]int, vCount)
	low := make([]int, vCount)
	parent := make([]int, vCount)
	for i := range parent {
		parent[i] = -1
	}
	isCut := make([]bool, vCount)
	edgeOnStack := make([]bool, eCount)
	var edgeStack []int
	edgePushes := 0
	edgePops := 0
	timer := 0

	var rawBlocks [][]int // each block is a slice of edge IDs

	popBlockUntil := func(stopEdgeID int) {
		var blk []int
		for len(edgeStack) > 0 {
			top := edgeStack[len(edgeStack)-1]
			edgeStack = edgeStack[:len(edgeStack)-1]
			edgePops++
			blk = append(blk, top)
			if top == stopEdgeID {
				break
			}
		}
		if len(blk) > 0 {
			rawBlocks = append(rawBlocks, blk)
		}
	}

	var dfs func(u int)
	dfs = func(u int) {
		timer++
		disc[u] = timer
		low[u] = timer
		children := 0

		for _, nb := range adj[u] {
			v := nb.to
			eid := nb.edgeID
			if disc[v] == 0 {
				children++
				parent[v] = u
				edgeOnStack[eid] = true
				edgeStack = append(edgeStack, eid)
				edgePushes++

				dfs(v)
				if low[v] < low[u] {
					low[u] = low[v]
				}
				if (parent[u] == -1 && children > 1) || (parent[u] != -1 && low[v] >= disc[u]) {
					isCut[u] = true
				}
				if low[v] >= disc[u] {
					popBlockUntil(eid)
				}
			} else if v != parent[u] && disc[v] < disc[u] {
				if !edgeOnStack[eid] {
					edgeOnStack[eid] = true
					edgeStack = append(edgeStack, eid)
					edgePushes++
				}
				if disc[v] < low[u] {
					low[u] = disc[v]
				}
			}
		}
	}

	dfs(0)
	if len(edgeStack) > 0 {
		popBlockUntil(edgeStack[0])
	}

	// Verify exact edge partition across blocks.
	seenPopped := make([]int, eCount)
	for _, blk := range rawBlocks {
		for _, eid := range blk {
			seenPopped[eid]++
		}
	}
	edgePartitionExact := edgePushes == eCount && edgePops == eCount
	for _, c := range seenPopped {
		if c != 1 {
			edgePartitionExact = false
		}
	}

	// Independent brute-force single-vertex removal BFS check & worst-case disconnected node count.
	refCut := make([]bool, vCount)
	worstDisconnected := 0
	for rem := 0; rem < vCount; rem++ {
		start := 0
		if rem == 0 {
			start = 1
		}
		vis := make([]bool, vCount)
		vis[rem] = true
		vis[start] = true
		bfsQ := []int{start}
		reached := 1
		for len(bfsQ) > 0 {
			cur := bfsQ[0]
			bfsQ = bfsQ[1:]
			for _, nb := range adj[cur] {
				if !vis[nb.to] {
					vis[nb.to] = true
					reached++
					bfsQ = append(bfsQ, nb.to)
				}
			}
		}
		remainingTotal := vCount - 1
		if reached < remainingTotal {
			refCut[rem] = true
			// Find largest connected component after removing rem; smaller components are disconnected from majority!
			visAll := make([]bool, vCount)
			visAll[rem] = true
			largestComp := 0
			for s := 0; s < vCount; s++ {
				if visAll[s] {
					continue
				}
				visAll[s] = true
				cq := []int{s}
				csz := 1
				for len(cq) > 0 {
					c := cq[0]
					cq = cq[1:]
					for _, nb := range adj[c] {
						if !visAll[nb.to] {
							visAll[nb.to] = true
							csz++
							cq = append(cq, nb.to)
						}
					}
				}
				if csz > largestComp {
					largestComp = csz
				}
			}
			isolated := remainingTotal - largestComp
			if isolated > worstDisconnected {
				worstDisconnected = isolated
			}
		}
	}

	removalAgree := true
	var cutNames []string
	for u := 0; u < vCount; u++ {
		if isCut[u] != refCut[u] {
			removalAgree = false
		}
		if isCut[u] {
			cutNames = append(cutNames, spec.NodeNames[u])
		}
	}

	// Build Block-Cut Tree & verify tree acyclicity (BlockCutTreeEdges == BlockCutTreeNodes - 1 when BlocksCount + CutCount >= 1).
	blocks := make([]BiconnectedBlockItem, len(rawBlocks))
	blockCutEdges := 0
	for bi, blkEdges := range rawBlocks {
		vSet := make(map[int]bool)
		for _, eid := range blkEdges {
			vSet[cleanEdges[eid].U] = true
			vSet[cleanEdges[eid].V] = true
		}
		var vIdx []int
		cutBoundary := 0
		for v := range vSet {
			vIdx = append(vIdx, v)
			if isCut[v] {
				cutBoundary++
				blockCutEdges++
			}
		}
		sort.Ints(vIdx)
		mNames := make([]string, len(vIdx))
		for i, v := range vIdx {
			mNames[i] = spec.NodeNames[v]
		}
		role := "2VERTEX_CORE_BLOCK"
		if len(blkEdges) == 1 && cutBoundary >= 1 {
			role = "BRIDGE_LEAF_BLOCK"
		} else if cutBoundary >= 1 {
			role = "CUT_COUPLED_BLOCK"
		}
		maxPossibleEdges := len(vIdx) * (len(vIdx) - 1) / 2
		if maxPossibleEdges < 1 {
			maxPossibleEdges = 1
		}
		densPct := bccClampInt(int(math.Round(100.0*float64(len(blkEdges))/float64(maxPossibleEdges))), 12, 100)
		blocks[bi] = BiconnectedBlockItem{
			BlockID:           bi,
			VerticesCount:     len(vIdx),
			EdgesCount:        len(blkEdges),
			MemberNodes:       mNames,
			BoundaryCutCount:  cutBoundary,
			BlockRole:         role,
			ClampedDensityPct: densPct,
		}
	}

	sort.Slice(blocks, func(i, j int) bool {
		if blocks[i].VerticesCount != blocks[j].VerticesCount {
			return blocks[i].VerticesCount > blocks[j].VerticesCount
		}
		return blocks[i].BlockID < blocks[j].BlockID
	})
	for i := range blocks {
		blocks[i].BlockID = i
	}

	bctNodes := len(blocks) + len(cutNames)
	// For a connected graph: if len(cutNames) == 0, len(blocks) == 1 -> bctNodes=1, bctEdges=0 (1-0=1!).
	// In general, every block-cut tree of a connected graph is a tree with bctNodes - 1 edges!
	bctAcyclic := bctNodes >= 1 && blockCutEdges == bctNodes-1

	maxDiscCap := spec.MaxCutDisconnectedNodes
	if maxDiscCap <= 0 {
		maxDiscCap = 1
	}
	cutCap := spec.MaxAllowedCutVertices
	if cutCap < 0 {
		cutCap = 0
	}

	// Exposure metric: 32% baseline when 0 cut vertices (healthy redundant margin), scaling up with cut-vertices & isolated nodes.
	exposurePct := 32.0
	if len(cutNames) > 0 {
		discRatio := 100.0 * float64(worstDisconnected) / float64(maxDiscCap)
		cutRatio := 88.0
		if cutCap > 0 {
			cutRatio = 88.0 * float64(len(cutNames)) / float64(cutCap)
		} else {
			cutRatio = 100.0 * float64(len(cutNames)+1)
		}
		exposurePct = math.Max(discRatio, cutRatio)
	}
	ringPct := bccClampInt(int(math.Round(exposurePct)), 0, 100)

	verdict := "CERTIFIED_HOPCROFT_TARJAN_2VERTEX_BICONNECTED"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf(
		"Hopcroft-Tarjan edge-stack DFS certified %d-node, %d-edge mesh as 2-vertex-biconnected (%d block, 0 cut-vertices, BCT %d/%d acyclic).",
		vCount, eCount, len(blocks), bctNodes, blockCutEdges,
	)

	if !edgePartitionExact || !bctAcyclic || !removalAgree || len(cutNames) > cutCap || worstDisconnected > maxDiscCap {
		verdict = "VIOLATED_CRITICAL_ARTICULATION_SPOF_BREACH"
		gateSafe = false
		score = 31
		diag = fmt.Sprintf(
			"Hopcroft-Tarjan SPOF breach: %d articulation cut-vertex(es) %v (allowed=%d), worst single-node failure isolates %d nodes (cap=%d).",
			len(cutNames), cutNames, cutCap, worstDisconnected, maxDiscCap,
		)
	} else if len(cutNames) > 0 || exposurePct >= 85.0 {
		verdict = "WARN_PERIPHERAL_CUT_VERTEX_LEAF_BLOCK"
		gateSafe = true
		score = 84
		diag = fmt.Sprintf(
			"Hopcroft-Tarjan peripheral cut-vertex warning: %d cut-vertex %v splits %d blocks (worst leaf isolation=%d <= cap %d).",
			len(cutNames), cutNames, len(blocks), worstDisconnected, maxDiscCap,
		)
	}

	cleanMesh := strings.TrimSpace(spec.MeshName)
	if cleanMesh == "" {
		cleanMesh = "hopcroft-tarjan-bcc-v56"
	}
	cleanPreset := strings.TrimSpace(spec.Preset)
	if cleanPreset == "" {
		cleanPreset = "custom"
	}

	var db strings.Builder
	fmt.Fprintf(&db, "mesh=%s|preset=%s|v=%d|e=%d|blocks=%d|cuts=%d|worst=%d|verdict=%s",
		cleanMesh, cleanPreset, vCount, eCount, len(blocks), len(cutNames), worstDisconnected, verdict)
	for _, b := range blocks {
		fmt.Fprintf(&db, "|B%d:%d:%d:%v", b.BlockID, b.VerticesCount, b.EdgesCount, b.MemberNodes)
	}
	sum := sha256.Sum256([]byte(db.String()))
	digestHex := hex.EncodeToString(sum[:])

	return &BiconnectedReport{
		ProofID:                     "bccp_" + digestHex[:12],
		MeshName:                    cleanMesh,
		Preset:                      cleanPreset,
		VerticesCount:               vCount,
		EdgesCount:                  eCount,
		BlocksCount:                 len(blocks),
		ArticulationCutCount:        len(cutNames),
		MaxAllowedCutVertices:       cutCap,
		ArticulationCutVertices:     cutNames,
		WorstCutDisconnectedNodes:   worstDisconnected,
		MaxCutDisconnectedCap:       maxDiscCap,
		EdgeStackPushes:             edgePushes,
		EdgeStackBlockPops:          edgePops,
		BlockCutTreeNodes:           bctNodes,
		BlockCutTreeEdges:           blockCutEdges,
		ExposureUtilizationPct:      exposurePct,
		ClampedExposureRingPct:      ringPct,
		EdgePartitionExactVerified:  edgePartitionExact,
		BlockCutTreeAcyclicVerified: bctAcyclic,
		VertexRemovalAgreementOK:    removalAgree,
		AssuranceScorePct:           score,
		Diagnostic:                  diag,
		Blocks:                      blocks,
		Verdict:                     verdict,
		GateBiconnectedSafe:         gateSafe,
		ProofDigestSHA256:           digestHex,
	}, nil
}

func bccClampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
