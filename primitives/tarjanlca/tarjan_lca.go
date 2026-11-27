package tarjanlca

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// LCAPairQuery specifies one offline supervision fault-containment pair query (UnitU, UnitV).
type LCAPairQuery struct {
	QueryLabel string `json:"query_label"`
	UnitU      int    `json:"unit_u"`
	UnitV      int    `json:"unit_v"`
}

// TarjanLCASpec configures Tarjan's Offline Disjoint-Set Union-Find O((V + Q) alpha(V)) LCA certifier.
type TarjanLCASpec struct {
	TreeName         string         `json:"tree_name"`
	Preset           string         `json:"preset"`
	RootIndex        int            `json:"root_index"`
	UnitNames        []string       `json:"unit_names"`
	ParentIndices    []int          `json:"parent_indices"`
	PairQueries      []LCAPairQuery `json:"pair_queries"`
	MaxBlastCapNodes int            `json:"max_blast_cap_nodes"`
}

// LCAResolvedItem records one offline query resolved during post-order Union-Find traversal.
type LCAResolvedItem struct {
	QueryIndex        int    `json:"query_index"`
	QueryLabel        string `json:"query_label"`
	UnitUName         string `json:"unit_u_name"`
	UnitVName         string `json:"unit_v_name"`
	LCAIndex          int    `json:"lca_index"`
	LCAUnitName       string `json:"lca_unit_name"`
	LCADepth          int    `json:"lca_depth"`
	TreeDistanceHops  int    `json:"tree_distance_hops"`
	BlastSubtreeNodes int    `json:"blast_subtree_nodes"`
	PostOrderRank     int    `json:"post_order_rank"`
	ContainmentRole   string `json:"containment_role"`
	ClampedBlastPct   int    `json:"clamped_blast_pct"`
}

// TarjanLCAReport summarizes Tarjan's offline Union-Find LCA and blast-radius certification.
type TarjanLCAReport struct {
	ProofID                   string            `json:"proof_id"`
	TreeName                  string            `json:"tree_name"`
	Preset                    string            `json:"preset"`
	UnitsCount                int               `json:"units_count"`
	QueriesCount              int               `json:"queries_count"`
	TreeHeight                int               `json:"tree_height"`
	PostOrderVisits           int               `json:"post_order_visits"`
	UnionByRankMerges         int               `json:"union_by_rank_merges"`
	PathCompressionHops       int               `json:"path_compression_hops"`
	MaxQueriedBlastNodes      int               `json:"max_queried_blast_nodes"`
	MaxBlastCapNodes          int               `json:"max_blast_cap_nodes"`
	MinQueriedLCADepth        int               `json:"min_queried_lca_depth"`
	RootEscalationQueries     int               `json:"root_escalation_queries"`
	BlastUtilizationPct       float64           `json:"blast_utilization_pct"`
	ClampedBlastRingPct       int               `json:"clamped_blast_ring_pct"`
	AllQueriesAnsweredOK      bool              `json:"all_queries_answered_ok"`
	ParentClimbAgreementOK    bool              `json:"parent_climb_agreement_ok"`
	TreeMetricIdentityOK      bool              `json:"tree_metric_identity_ok"`
	AssuranceScorePct         int               `json:"assurance_score_pct"`
	Diagnostic                string            `json:"diagnostic"`
	ResolvedQueries           []LCAResolvedItem `json:"resolved_queries"`
	Verdict                   string            `json:"verdict"`
	GateTarjanLCASafe         bool              `json:"gate_tarjan_lca_safe"`
	ProofDigestSHA256         string            `json:"proof_digest_sha256"`
}

// PresetTarjanLCASpec returns deterministic supervision tree topologies for Tarjan offline LCA certification.
func PresetTarjanLCASpec(preset, name string) TarjanLCASpec {
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		cleanName = "tarjan-offline-lca-v55"
	}
	cleanPreset := strings.TrimSpace(preset)
	if cleanPreset == "" {
		cleanPreset = "certified_tarjan_offline_lca_blast_contained"
	}

	units := []string{
		"init_root_supervisor",
		"control_bus_hub",
		"storage_plane_hub",
		"api_ingress_leaf",
		"auth_token_leaf",
		"wal_journal_node",
		"raft_commit_leaf",
		"snap_shipper_leaf",
		"metrics_agent_leaf",
	}

	switch cleanPreset {
	case "shallow_hub_blast_near_cap_warn":
		// Storage plane hub holds 6 nodes (root -> storage_plane_hub(2) -> {3,4,5->{6,7}}, control_bus_hub(1)->{8})
		return TarjanLCASpec{
			TreeName:         cleanName,
			Preset:           cleanPreset,
			RootIndex:        0,
			UnitNames:        units,
			ParentIndices:    []int{-1, 0, 0, 2, 2, 2, 5, 5, 1},
			MaxBlastCapNodes: 7,
			PairQueries: []LCAPairQuery{
				{QueryLabel: "wal_raft_quorum_pair", UnitU: 6, UnitV: 7},
				{QueryLabel: "ingress_wal_storage_pair", UnitU: 3, UnitV: 6},
				{QueryLabel: "auth_snap_storage_pair", UnitU: 4, UnitV: 7},
				{QueryLabel: "ingress_auth_storage_pair", UnitU: 3, UnitV: 4},
				{QueryLabel: "wal_head_commit_pair", UnitU: 5, UnitV: 6},
				{QueryLabel: "control_metrics_pair", UnitU: 1, UnitV: 8},
			},
		}
	case "root_supervisor_blast_escalation_breach":
		// Cross-branch fault pair (3, 7) escalates all the way to root 0 (blast = 9 > cap 6).
		return TarjanLCASpec{
			TreeName:         cleanName,
			Preset:           cleanPreset,
			RootIndex:        0,
			UnitNames:        units,
			ParentIndices:    []int{-1, 0, 0, 1, 1, 2, 5, 5, 2},
			MaxBlastCapNodes: 6,
			PairQueries: []LCAPairQuery{
				{QueryLabel: "cross_plane_ingress_snap_breach", UnitU: 3, UnitV: 7},
				{QueryLabel: "cross_plane_auth_raft_breach", UnitU: 4, UnitV: 6},
				{QueryLabel: "control_ingress_auth_pair", UnitU: 3, UnitV: 4},
				{QueryLabel: "wal_raft_snap_pair", UnitU: 6, UnitV: 7},
				{QueryLabel: "storage_wal_metrics_pair", UnitU: 6, UnitV: 8},
				{QueryLabel: "root_escalation_probe_pair", UnitU: 1, UnitV: 8},
			},
		}
	default:
		// Balanced supervision tree:
		// 0 -> {1, 2}
		// 1 -> {3, 4} (subtree size = 3)
		// 2 -> {5, 8}, 5 -> {6, 7} (subtree size of 5 = 3, subtree size of 2 = 5)
		// Max queried blast = 5 / 7 = 71.4%, min LCA depth >= 1 (0 root escalations).
		return TarjanLCASpec{
			TreeName:         cleanName,
			Preset:           "certified_tarjan_offline_lca_blast_contained",
			RootIndex:        0,
			UnitNames:        units,
			ParentIndices:    []int{-1, 0, 0, 1, 1, 2, 5, 5, 2},
			MaxBlastCapNodes: 7,
			PairQueries: []LCAPairQuery{
				{QueryLabel: "ingress_auth_bus_pair", UnitU: 3, UnitV: 4},
				{QueryLabel: "raft_snap_wal_pair", UnitU: 6, UnitV: 7},
				{QueryLabel: "raft_metrics_storage_pair", UnitU: 6, UnitV: 8},
				{QueryLabel: "wal_snap_journal_pair", UnitU: 5, UnitV: 7},
				{QueryLabel: "bus_ingress_local_pair", UnitU: 1, UnitV: 3},
				{QueryLabel: "storage_metrics_local_pair", UnitU: 2, UnitV: 8},
			},
		}
	}
}

type incidentQuery struct {
	qIdx  int
	other int
}

// CertifyTarjanLCA executes Tarjan's offline Disjoint-Set Union-Find O((V + Q) alpha(V)) LCA certification.
func CertifyTarjanLCA(spec TarjanLCASpec) (*TarjanLCAReport, error) {
	vCount := len(spec.UnitNames)
	if vCount < 2 {
		return nil, errors.New("tarjanlca: at least 2 supervision tree units required")
	}
	if len(spec.ParentIndices) != vCount {
		return nil, errors.New("tarjanlca: parent_indices length must equal unit_names length")
	}
	if spec.RootIndex < 0 || spec.RootIndex >= vCount {
		return nil, errors.New("tarjanlca: root_index out of range")
	}
	if spec.ParentIndices[spec.RootIndex] != -1 {
		return nil, errors.New("tarjanlca: parent_indices[root_index] must be -1")
	}
	if len(spec.PairQueries) == 0 {
		return nil, errors.New("tarjanlca: at least 1 offline LCA pair query required")
	}
	capNodes := spec.MaxBlastCapNodes
	if capNodes <= 0 {
		capNodes = vCount
	}

	children := make([][]int, vCount)
	for u := 0; u < vCount; u++ {
		if strings.TrimSpace(spec.UnitNames[u]) == "" {
			return nil, fmt.Errorf("tarjanlca: empty unit name at index %d", u)
		}
		p := spec.ParentIndices[u]
		if u == spec.RootIndex {
			continue
		}
		if p < 0 || p >= vCount || p == u {
			return nil, fmt.Errorf("tarjanlca: invalid parent %d for unit %d", p, u)
		}
		children[p] = append(children[p], u)
	}

	// Verify rooted spanning tree connectivity and compute exact depth + subtree sizes.
	depth := make([]int, vCount)
	for i := range depth {
		depth[i] = -1
	}
	subtreeSize := make([]int, vCount)
	treeHeight := 0
	seenCount := 0
	var measureTree func(u, d int) error
	measureTree = func(u, d int) error {
		if depth[u] != -1 {
			return fmt.Errorf("tarjanlca: cycle detected at unit %d", u)
		}
		depth[u] = d
		if d > treeHeight {
			treeHeight = d
		}
		seenCount++
		sz := 1
		for _, w := range children[u] {
			if err := measureTree(w, d+1); err != nil {
				return err
			}
			sz += subtreeSize[w]
		}
		subtreeSize[u] = sz
		return nil
	}
	if err := measureTree(spec.RootIndex, 0); err != nil {
		return nil, err
	}
	if seenCount != vCount {
		return nil, fmt.Errorf("tarjanlca: disconnected supervision forest (%d/%d reachable from root)", seenCount, vCount)
	}

	qCount := len(spec.PairQueries)
	qAdj := make([][]incidentQuery, vCount)
	for qi, q := range spec.PairQueries {
		if q.UnitU < 0 || q.UnitU >= vCount || q.UnitV < 0 || q.UnitV >= vCount {
			return nil, fmt.Errorf("tarjanlca: query %d endpoint out of range", qi)
		}
		qAdj[q.UnitU] = append(qAdj[q.UnitU], incidentQuery{qIdx: qi, other: q.UnitV})
		if q.UnitV != q.UnitU {
			qAdj[q.UnitV] = append(qAdj[q.UnitV], incidentQuery{qIdx: qi, other: q.UnitU})
		}
	}

	// Disjoint-Set Union-Find with path compression, union by rank, and Tarjan ancestor[] table.
	ufParent := make([]int, vCount)
	ufRank := make([]int, vCount)
	ancestor := make([]int, vCount)
	black := make([]bool, vCount)

	pathCompressHops := 0
	unionMerges := 0
	postOrderVisits := 0

	var findSet func(x int) int
	findSet = func(x int) int {
		if ufParent[x] != x {
			pathCompressHops++
			ufParent[x] = findSet(ufParent[x])
		}
		return ufParent[x]
	}

	unionSets := func(x, y int) {
		rx := findSet(x)
		ry := findSet(y)
		if rx == ry {
			return
		}
		unionMerges++
		if ufRank[rx] < ufRank[ry] {
			ufParent[rx] = ry
		} else if ufRank[rx] > ufRank[ry] {
			ufParent[ry] = rx
		} else {
			ufParent[ry] = rx
			ufRank[rx]++
		}
	}

	answered := make([]bool, qCount)
	lcaAns := make([]int, qCount)
	ansRank := make([]int, qCount)
	answerSeq := 0

	var tarjanDFS func(u int)
	tarjanDFS = func(u int) {
		ufParent[u] = u
		ufRank[u] = 0
		ancestor[u] = u

		for _, w := range children[u] {
			tarjanDFS(w)
			unionSets(u, w)
			ancestor[findSet(u)] = u
		}

		black[u] = true
		postOrderVisits++

		for _, inc := range qAdj[u] {
			if !answered[inc.qIdx] && black[inc.other] {
				answered[inc.qIdx] = true
				answerSeq++
				lcaAns[inc.qIdx] = ancestor[findSet(inc.other)]
				ansRank[inc.qIdx] = answerSeq
			}
		}
	}

	tarjanDFS(spec.RootIndex)

	// Independent exact parent-climb verifier + metric check.
	exactClimbLCA := func(u, v int) int {
		for depth[u] > depth[v] {
			u = spec.ParentIndices[u]
		}
		for depth[v] > depth[u] {
			v = spec.ParentIndices[v]
		}
		for u != v {
			u = spec.ParentIndices[u]
			v = spec.ParentIndices[v]
		}
		return u
	}

	allAnswered := postOrderVisits == vCount
	climbAgree := true
	metricOK := true
	maxBlast := 0
	minLCADepth := treeHeight
	rootEscalations := 0

	resolved := make([]LCAResolvedItem, qCount)
	for qi, q := range spec.PairQueries {
		if !answered[qi] {
			allAnswered = false
			continue
		}
		lca := lcaAns[qi]
		refLCA := exactClimbLCA(q.UnitU, q.UnitV)
		if lca != refLCA {
			climbAgree = false
		}
		du := depth[q.UnitU] - depth[lca]
		dv := depth[q.UnitV] - depth[lca]
		dist := depth[q.UnitU] + depth[q.UnitV] - 2*depth[lca]
		if du < 0 || dv < 0 || du+dv != dist {
			metricOK = false
		}
		blast := subtreeSize[lca]
		if blast > maxBlast {
			maxBlast = blast
		}
		if depth[lca] < minLCADepth {
			minLCADepth = depth[lca]
		}
		role := "SUBTREE_ISOLATED_HUB"
		if lca == spec.RootIndex {
			rootEscalations++
			role = "ROOT_ESCALATION_BREACH"
		} else if float64(blast)/float64(capNodes) >= 0.85 {
			role = "SHALLOW_HUB_NEAR_CAP"
		}

		lbl := strings.TrimSpace(q.QueryLabel)
		if lbl == "" {
			lbl = fmt.Sprintf("pair_%d_%d", q.UnitU, q.UnitV)
		}
		barPct := clampInt(int(math.Round(100.0*float64(blast)/float64(capNodes))), 6, 100)
		resolved[qi] = LCAResolvedItem{
			QueryIndex:        qi,
			QueryLabel:        lbl,
			UnitUName:         spec.UnitNames[q.UnitU],
			UnitVName:         spec.UnitNames[q.UnitV],
			LCAIndex:          lca,
			LCAUnitName:       spec.UnitNames[lca],
			LCADepth:          depth[lca],
			TreeDistanceHops:  dist,
			BlastSubtreeNodes: blast,
			PostOrderRank:     ansRank[qi],
			ContainmentRole:   role,
			ClampedBlastPct:   barPct,
		}
	}

	blastUtilPct := 100.0 * float64(maxBlast) / float64(capNodes)
	ringPct := clampInt(int(math.Round(blastUtilPct)), 0, 100)

	verdict := "CERTIFIED_TARJAN_OFFLINE_LCA_BLAST_CONTAINED"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf(
		"Tarjan offline Union-Find LCA certified %d/%d queries in 1 post-order DFS pass (%d unions, %d path-compress hops, max blast=%d/%d=%.1f%%, min LCA depth=%d).",
		qCount, qCount, unionMerges, pathCompressHops, maxBlast, capNodes, blastUtilPct, minLCADepth,
	)

	if !allAnswered || !climbAgree || !metricOK || maxBlast > capNodes || rootEscalations > 0 {
		verdict = "VIOLATED_TARJAN_ROOT_LCA_BLAST_BREACH"
		gateSafe = false
		score = 34
		diag = fmt.Sprintf(
			"Tarjan offline LCA breach: %d query pair(s) escalated to root %s (max blast=%d > cap %d, util=%.1f%%).",
			rootEscalations, spec.UnitNames[spec.RootIndex], maxBlast, capNodes, blastUtilPct,
		)
	} else if blastUtilPct >= 85.0 {
		verdict = "WARN_SHALLOW_LCA_NEAR_ROOT_BLAST_CAP"
		gateSafe = true
		score = 83
		diag = fmt.Sprintf(
			"Tarjan offline LCA near blast cap: shallow hub blast %d/%d (%.1f%% >= 85%% warn threshold), 0 root escalations.",
			maxBlast, capNodes, blastUtilPct,
		)
	}

	cleanTreeName := strings.TrimSpace(spec.TreeName)
	if cleanTreeName == "" {
		cleanTreeName = "tarjan-offline-lca-v55"
	}
	cleanPreset := strings.TrimSpace(spec.Preset)
	if cleanPreset == "" {
		cleanPreset = "custom"
	}

	var digestBuilder strings.Builder
	fmt.Fprintf(&digestBuilder, "tree=%s|preset=%s|v=%d|q=%d|unions=%d|hops=%d|blast=%d/%d|verdict=%s",
		cleanTreeName, cleanPreset, vCount, qCount, unionMerges, pathCompressHops, maxBlast, capNodes, verdict)
	for _, r := range resolved {
		fmt.Fprintf(&digestBuilder, "|%s:%s-%s->%s(d=%d,b=%d)", r.QueryLabel, r.UnitUName, r.UnitVName, r.LCAUnitName, r.TreeDistanceHops, r.BlastSubtreeNodes)
	}
	sum := sha256.Sum256([]byte(digestBuilder.String()))
	digestHex := hex.EncodeToString(sum[:])

	return &TarjanLCAReport{
		ProofID:                "tlca_" + digestHex[:12],
		TreeName:               cleanTreeName,
		Preset:                 cleanPreset,
		UnitsCount:             vCount,
		QueriesCount:           qCount,
		TreeHeight:             treeHeight,
		PostOrderVisits:        postOrderVisits,
		UnionByRankMerges:      unionMerges,
		PathCompressionHops:    pathCompressHops,
		MaxQueriedBlastNodes:   maxBlast,
		MaxBlastCapNodes:       capNodes,
		MinQueriedLCADepth:     minLCADepth,
		RootEscalationQueries:  rootEscalations,
		BlastUtilizationPct:    blastUtilPct,
		ClampedBlastRingPct:    ringPct,
		AllQueriesAnsweredOK:   allAnswered,
		ParentClimbAgreementOK: climbAgree,
		TreeMetricIdentityOK:   metricOK,
		AssuranceScorePct:      score,
		Diagnostic:             diag,
		ResolvedQueries:        resolved,
		Verdict:                verdict,
		GateTarjanLCASafe:      gateSafe,
		ProofDigestSHA256:      digestHex,
	}, nil
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
