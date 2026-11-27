// Package kosarajuscc implements the Kosaraju-Sharir two-pass transpose-DFS
// algorithm for Strongly Connected Components (SCC) extraction, circular-wait
// deadlock detection, and topological condensation DAG certification across
// supervised bare-metal service dependency digraphs.
package kosarajuscc

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
)

// KosarajuDependencyArc represents a directed precedence/dependency arc U -> V.
type KosarajuDependencyArc struct {
	ArcLabel string `json:"arc_label"`
	FromUnit string `json:"from_unit"`
	ToUnit   string `json:"to_unit"`
}

// KosarajuSCCSpec defines a directed host supervision dependency graph.
type KosarajuSCCSpec struct {
	GraphName         string                  `json:"graph_name"`
	Preset            string                  `json:"preset,omitempty"`
	Units             []string                `json:"units"`
	Arcs              []KosarajuDependencyArc `json:"arcs"`
	MaxAllowedSCCSize int                     `json:"max_allowed_scc_size"`
	MaxDepthCap       int                     `json:"max_depth_cap"`
}

// KosarajuUnitItem captures one unit's finish order, transpose-pass SCC ID, and condensation stage.
type KosarajuUnitItem struct {
	UnitName            string `json:"unit_name"`
	Pass1FinishOrder    int    `json:"pass1_finish_order"`
	SCCIndex            int    `json:"scc_index"`
	SCCSize             int    `json:"scc_size"`
	CondensationStage   int    `json:"condensation_stage"`
	ScheduleRole        string `json:"schedule_role"`
	ClampedStageProgPct int    `json:"clamped_stage_prog_pct"`
}

// KosarajuSCCReport contains the machine-checkable Kosaraju-Sharir SCC & condensation DAG certificate.
type KosarajuSCCReport struct {
	ProofID                     string             `json:"proof_id"`
	GraphName                   string             `json:"graph_name"`
	Preset                      string             `json:"preset"`
	UnitsCount                  int                `json:"units_count"`
	ArcsCount                   int                `json:"arcs_count"`
	SCCsCount                   int                `json:"sccs_count"`
	MaxSCCSize                  int                `json:"max_scc_size"`
	MaxAllowedSCCSize           int                `json:"max_allowed_scc_size"`
	NonTrivialSCCsCount         int                `json:"non_trivial_sccs_count"`
	CondensationEdgesCount      int                `json:"condensation_edges_count"`
	CondensationCriticalDepth   int                `json:"condensation_critical_depth"`
	MaxDepthCap                 int                `json:"max_depth_cap"`
	DeadlockWitnessUnits        []string           `json:"deadlock_witness_units"`
	DepthUtilizationPct         float64            `json:"depth_utilization_pct"`
	ClampedDepthRingPct         int                `json:"clamped_depth_ring_pct"`
	TransposeTopologicalOK      bool               `json:"transpose_topological_ok"`
	MutualReachabilityVerified  bool               `json:"mutual_reachability_verified"`
	DeadlockFreeVerified        bool               `json:"deadlock_free_verified"`
	AssuranceScorePct           int                `json:"assurance_score_pct"`
	Diagnostic                  string             `json:"diagnostic"`
	UnitItems                   []KosarajuUnitItem `json:"unit_items"`
	Verdict                     string             `json:"verdict"`
	GateKosarajuSafe            bool               `json:"gate_kosaraju_safe"`
	ProofDigestSHA256           string             `json:"proof_digest_sha256"`
}

// PresetKosarajuSCCSpec returns deterministic 8-unit host boot/supervision dependency digraphs.
func PresetKosarajuSCCSpec(preset, graphName string) KosarajuSCCSpec {
	name := graphName
	if name == "" {
		name = "kosaraju-boot-dag-v52"
	}
	units := []string{
		"netns_init_0",
		"vault_unseal_1",
		"tls_certd_2",
		"sqlite_wal_3",
		"raft_quorum_4",
		"rpc_agent_5",
		"edge_proxy_6",
		"health_gate_7",
	}

	switch preset {
	case "coupled_twin_scc_deep_chain_warn":
		// 7-stage condensation chain (7/8 = 87.5% >= 85% depth warn) with one benign 2-unit co-reload SCC {tls_certd_2 <-> rpc_agent_5}.
		return KosarajuSCCSpec{
			GraphName:         name,
			Preset:            preset,
			Units:             units,
			MaxAllowedSCCSize: 2,
			MaxDepthCap:       8,
			Arcs: []KosarajuDependencyArc{
				{ArcLabel: "boot_01", FromUnit: "netns_init_0", ToUnit: "vault_unseal_1"},
				{ArcLabel: "boot_12", FromUnit: "vault_unseal_1", ToUnit: "tls_certd_2"},
				{ArcLabel: "twin_25", FromUnit: "tls_certd_2", ToUnit: "rpc_agent_5"},
				{ArcLabel: "twin_52", FromUnit: "rpc_agent_5", ToUnit: "tls_certd_2"},
				{ArcLabel: "boot_53", FromUnit: "rpc_agent_5", ToUnit: "sqlite_wal_3"},
				{ArcLabel: "boot_34", FromUnit: "sqlite_wal_3", ToUnit: "raft_quorum_4"},
				{ArcLabel: "boot_46", FromUnit: "raft_quorum_4", ToUnit: "edge_proxy_6"},
				{ArcLabel: "boot_67", FromUnit: "edge_proxy_6", ToUnit: "health_gate_7"},
			},
		}
	case "deadlock_multi_service_cycle_breach":
		// 4-unit circular-wait deadlock cycle: vault_unseal_1 -> tls_certd_2 -> rpc_agent_5 -> edge_proxy_6 -> vault_unseal_1 (size 4 > max_allowed 1).
		return KosarajuSCCSpec{
			GraphName:         name,
			Preset:            preset,
			Units:             units,
			MaxAllowedSCCSize: 1,
			MaxDepthCap:       6,
			Arcs: []KosarajuDependencyArc{
				{ArcLabel: "init_01", FromUnit: "netns_init_0", ToUnit: "vault_unseal_1"},
				{ArcLabel: "cyc_12", FromUnit: "vault_unseal_1", ToUnit: "tls_certd_2"},
				{ArcLabel: "cyc_25", FromUnit: "tls_certd_2", ToUnit: "rpc_agent_5"},
				{ArcLabel: "cyc_56", FromUnit: "rpc_agent_5", ToUnit: "edge_proxy_6"},
				{ArcLabel: "cyc_61", FromUnit: "edge_proxy_6", ToUnit: "vault_unseal_1"},
				{ArcLabel: "db_34", FromUnit: "sqlite_wal_3", ToUnit: "raft_quorum_4"},
				{ArcLabel: "gate_67", FromUnit: "edge_proxy_6", ToUnit: "health_gate_7"},
			},
		}
	default:
		if preset == "" {
			preset = "certified_kosaraju_acyclic_boot_dag"
		}
		// Pure 5-stage stratified DAG: 8 singleton SCCs, critical depth = 5 <= 7 (71.4%).
		return KosarajuSCCSpec{
			GraphName:         name,
			Preset:            preset,
			Units:             units,
			MaxAllowedSCCSize: 1,
			MaxDepthCap:       7,
			Arcs: []KosarajuDependencyArc{
				{ArcLabel: "s1_01", FromUnit: "netns_init_0", ToUnit: "vault_unseal_1"},
				{ArcLabel: "s1_03", FromUnit: "netns_init_0", ToUnit: "sqlite_wal_3"},
				{ArcLabel: "s2_12", FromUnit: "vault_unseal_1", ToUnit: "tls_certd_2"},
				{ArcLabel: "s2_34", FromUnit: "sqlite_wal_3", ToUnit: "raft_quorum_4"},
				{ArcLabel: "s3_25", FromUnit: "tls_certd_2", ToUnit: "rpc_agent_5"},
				{ArcLabel: "s3_45", FromUnit: "raft_quorum_4", ToUnit: "rpc_agent_5"},
				{ArcLabel: "s3_26", FromUnit: "tls_certd_2", ToUnit: "edge_proxy_6"},
				{ArcLabel: "s4_57", FromUnit: "rpc_agent_5", ToUnit: "health_gate_7"},
				{ArcLabel: "s4_67", FromUnit: "edge_proxy_6", ToUnit: "health_gate_7"},
			},
		}
	}
}

func bfsReachMatrix(n int, adj [][]int) [][]bool {
	reach := make([][]bool, n)
	q := make([]int, 0, n)
	for s := 0; s < n; s++ {
		reach[s] = make([]bool, n)
		reach[s][s] = true
		q = append(q[:0], s)
		for len(q) > 0 {
			u := q[0]
			q = q[1:]
			for _, v := range adj[u] {
				if !reach[s][v] {
					reach[s][v] = true
					q = append(q, v)
				}
			}
		}
	}
	return reach
}

// CertifyKosarajuSCC executes two-pass Kosaraju-Sharir transpose-DFS SCC extraction
// and certifies mutual reachability and condensation DAG topological ordering.
func CertifyKosarajuSCC(spec KosarajuSCCSpec) (*KosarajuSCCReport, error) {
	n := len(spec.Units)
	if n == 0 {
		return nil, errors.New("kosarajuscc: units must be non-empty")
	}
	maxAllowed := spec.MaxAllowedSCCSize
	if maxAllowed <= 0 {
		maxAllowed = 1
	}
	depthCap := spec.MaxDepthCap
	if depthCap <= 0 {
		depthCap = max(4, n)
	}

	idxOf := make(map[string]int, n)
	for i, u := range spec.Units {
		if u == "" {
			return nil, errors.New("kosarajuscc: empty unit name")
		}
		if _, dup := idxOf[u]; dup {
			return nil, fmt.Errorf("kosarajuscc: duplicate unit %q", u)
		}
		idxOf[u] = i
	}

	adj := make([][]int, n)
	revAdj := make([][]int, n)
	for _, a := range spec.Arcs {
		u, okU := idxOf[a.FromUnit]
		v, okV := idxOf[a.ToUnit]
		if !okU || !okV {
			return nil, fmt.Errorf("kosarajuscc: unknown endpoint on arc %q", a.ArcLabel)
		}
		adj[u] = append(adj[u], v)
		revAdj[v] = append(revAdj[v], u)
	}

	// Pass 1: Forward DFS post-order finish stack on G
	vis1 := make([]bool, n)
	finishStack := make([]int, 0, n)
	finishOrder := make([]int, n)
	var dfs1 func(int)
	dfs1 = func(u int) {
		vis1[u] = true
		for _, v := range adj[u] {
			if !vis1[v] {
				dfs1(v)
			}
		}
		finishStack = append(finishStack, u)
		finishOrder[u] = len(finishStack)
	}
	for i := 0; i < n; i++ {
		if !vis1[i] {
			dfs1(i)
		}
	}

	// Pass 2: Transpose DFS on G^T in decreasing finish-time order
	sccOf := make([]int, n)
	for i := range sccOf {
		sccOf[i] = -1
	}
	var components [][]int
	var dfs2 func(int, int)
	dfs2 = func(u, cid int) {
		sccOf[u] = cid
		components[cid] = append(components[cid], u)
		for _, prev := range revAdj[u] {
			if sccOf[prev] == -1 {
				dfs2(prev, cid)
			}
		}
	}
	for idx := len(finishStack) - 1; idx >= 0; idx-- {
		u := finishStack[idx]
		if sccOf[u] == -1 {
			cid := len(components)
			components = append(components, nil)
			dfs2(u, cid)
		}
	}

	numSCC := len(components)
	maxSCC := 0
	nonTrivial := 0
	var largestDeadlock []string
	for _, comp := range components {
		if len(comp) > maxSCC {
			maxSCC = len(comp)
		}
		if len(comp) > 1 {
			nonTrivial++
		}
		if len(comp) > maxAllowed && len(comp) > len(largestDeadlock) {
			largestDeadlock = make([]string, len(comp))
			for i, u := range comp {
				largestDeadlock[i] = spec.Units[u]
			}
		}
	}

	// Verify condensation DAG topological ordering (sccOf[u] < sccOf[v] for all cross-SCC arcs)
	topoOK := true
	condEdgeSeen := make(map[[2]int]bool)
	condAdj := make([][]int, numSCC)
	for u := 0; u < n; u++ {
		cu := sccOf[u]
		for _, v := range adj[u] {
			cv := sccOf[v]
			if cu == cv {
				continue
			}
			if cu > cv {
				topoOK = false
			}
			key := [2]int{cu, cv}
			if !condEdgeSeen[key] {
				condEdgeSeen[key] = true
				condAdj[cu] = append(condAdj[cu], cv)
			}
		}
	}

	// Longest critical boot chain on condensation DAG (1-based stage count)
	stageDP := make([]int, numSCC)
	for c := 0; c < numSCC; c++ {
		if stageDP[c] == 0 {
			stageDP[c] = 1
		}
		for _, nxt := range condAdj[c] {
			if nxt > c && stageDP[c]+1 > stageDP[nxt] {
				stageDP[nxt] = stageDP[c] + 1
			}
		}
	}
	critDepth := 1
	for _, d := range stageDP {
		if d > critDepth {
			critDepth = d
		}
	}

	// Independent all-pairs BFS mutual-reachability cross-check
	reach := bfsReachMatrix(n, adj)
	mutualOK := true
	for i := 0; i < n && mutualOK; i++ {
		for j := i + 1; j < n; j++ {
			both := reach[i][j] && reach[j][i]
			if both != (sccOf[i] == sccOf[j]) {
				mutualOK = false
				break
			}
		}
	}

	items := make([]KosarajuUnitItem, n)
	for i := 0; i < n; i++ {
		cid := sccOf[i]
		sz := len(components[cid])
		st := stageDP[cid]
		role := "DAG_SINGLETON_STAGE"
		if sz > maxAllowed {
			role = "DEADLOCK_CYCLE_UNIT"
		} else if sz > 1 {
			role = "COUPLED_TWIN_SCC"
		}
		pct := max(8, min(100, int(math.Round((float64(st)/float64(max(1, critDepth)))*100.0))))
		if sz > maxAllowed {
			pct = 100
		}
		items[i] = KosarajuUnitItem{
			UnitName:            spec.Units[i],
			Pass1FinishOrder:    finishOrder[i],
			SCCIndex:            cid,
			SCCSize:             sz,
			CondensationStage:   st,
			ScheduleRole:        role,
			ClampedStageProgPct: pct,
		}
	}

	deadlockFree := maxSCC <= maxAllowed
	depthUtilPct := (float64(critDepth) / float64(depthCap)) * 100.0
	ringPct := max(0, min(100, int(math.Round(depthUtilPct))))

	verdict := "CERTIFIED_KOSARAJU_ACYCLIC_CONDENSATION_DAG"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf("Kosaraju-Sharir two-pass SCC certified: %d/%d singleton SCCs, critical_depth=%d/%d (%.1f%%), transpose_topo=%v, mutual_reach=%v.",
		numSCC, n, critDepth, depthCap, depthUtilPct, topoOK, mutualOK)

	if !topoOK || !mutualOK || !deadlockFree || critDepth > depthCap {
		verdict = "VIOLATED_DEADLOCK_SCC_CYCLE_BREACH"
		gateSafe = false
		score = 20
		ringPct = 100
		diag = fmt.Sprintf("Kosaraju deadlock/depth breach: max_scc_size=%d > allowed=%d (witness=%v), critical_depth=%d/%d.",
			maxSCC, maxAllowed, largestDeadlock, critDepth, depthCap)
	} else if nonTrivial > 0 || depthUtilPct >= 85.0 {
		verdict = "WARN_COUPLED_SCC_OR_DEEP_BOOT_CHAIN"
		gateSafe = true
		score = 84
		diag = fmt.Sprintf("Kosaraju condensation valid with coupled SCC / deep boot chain warning: sccs=%d, non_trivial=%d, critical_depth=%d/%d (%.1f%%).",
			numSCC, nonTrivial, critDepth, depthCap, depthUtilPct)
	}

	name := spec.GraphName
	if name == "" {
		name = "kosaraju-boot-dag"
	}
	preset := spec.Preset
	if preset == "" {
		preset = "custom"
	}

	canon := fmt.Sprintf("kosarajuscc|%s|%s|%d|%d|%d|%d|%d|%.2f|%s",
		name, preset, n, len(spec.Arcs), numSCC, maxSCC, critDepth, depthUtilPct, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &KosarajuSCCReport{
		ProofID:                    "ksj_" + digest[:12],
		GraphName:                  name,
		Preset:                     preset,
		UnitsCount:                 n,
		ArcsCount:                  len(spec.Arcs),
		SCCsCount:                  numSCC,
		MaxSCCSize:                 maxSCC,
		MaxAllowedSCCSize:          maxAllowed,
		NonTrivialSCCsCount:        nonTrivial,
		CondensationEdgesCount:     len(condEdgeSeen),
		CondensationCriticalDepth:  critDepth,
		MaxDepthCap:                depthCap,
		DeadlockWitnessUnits:       largestDeadlock,
		DepthUtilizationPct:        depthUtilPct,
		ClampedDepthRingPct:        ringPct,
		TransposeTopologicalOK:     topoOK,
		MutualReachabilityVerified: mutualOK,
		DeadlockFreeVerified:       deadlockFree,
		AssuranceScorePct:          score,
		Diagnostic:                 diag,
		UnitItems:                  items,
		Verdict:                    verdict,
		GateKosarajuSafe:           gateSafe,
		ProofDigestSHA256:          digest,
	}, nil
}
