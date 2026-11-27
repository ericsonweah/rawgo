// Package gabowscc implements Harold N. Gabow's (2000) path-based two-stack
// O(V + E) Strongly Connected Components (SCC) algorithm using a path stack S
// and a root-boundary stack B without numeric lowlink arrays or transpose graphs.
package gabowscc

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
)

// GabowSupervisionArc represents a directed daemon precedence/lease arc U -> V.
type GabowSupervisionArc struct {
	ArcLabel string `json:"arc_label"`
	FromUnit string `json:"from_unit"`
	ToUnit   string `json:"to_unit"`
}

// GabowSCCSpec defines a directed bare-metal daemon supervision graph.
type GabowSCCSpec struct {
	GraphName         string                `json:"graph_name"`
	Preset            string                `json:"preset,omitempty"`
	Units             []string              `json:"units"`
	Arcs              []GabowSupervisionArc `json:"arcs"`
	MaxAllowedSCCSize int                   `json:"max_allowed_scc_size"`
	MaxStageCap       int                   `json:"max_stage_cap"`
}

// GabowUnitItem captures one unit's preorder number, SCC assignment, and condensation stage.
type GabowUnitItem struct {
	UnitName          string `json:"unit_name"`
	PreorderIndex     int    `json:"preorder_index"`
	TopologicalSCCID  int    `json:"topological_scc_id"`
	SCCSize           int    `json:"scc_size"`
	CondensationStage int    `json:"condensation_stage"`
	StackRole         string `json:"stack_role"`
	ClampedStagePct   int    `json:"clamped_stage_pct"`
}

// GabowSCCReport contains the machine-checkable Gabow two-stack path-based SCC certificate.
type GabowSCCReport struct {
	ProofID                    string          `json:"proof_id"`
	GraphName                  string          `json:"graph_name"`
	Preset                     string          `json:"preset"`
	UnitsCount                 int             `json:"units_count"`
	ArcsCount                  int             `json:"arcs_count"`
	SCCsCount                  int             `json:"sccs_count"`
	MaxSCCSize                 int             `json:"max_scc_size"`
	MaxAllowedSCCSize          int             `json:"max_allowed_scc_size"`
	BoundaryStackContractions  int             `json:"boundary_stack_contractions"`
	PeakBoundaryStackDepth     int             `json:"peak_boundary_stack_depth"`
	CondensationCriticalStages int             `json:"condensation_critical_stages"`
	MaxStageCap                int             `json:"max_stage_cap"`
	LivelockWitnessUnits       []string        `json:"livelock_witness_units"`
	StageUtilizationPct        float64         `json:"stage_utilization_pct"`
	ClampedStageRingPct        int             `json:"clamped_stage_ring_pct"`
	ZeroLowlinkZeroTransposeOK bool            `json:"zero_lowlink_zero_transpose_ok"`
	MutualReachabilityVerified bool            `json:"mutual_reachability_verified"`
	CondensationTopoVerified   bool            `json:"condensation_topo_verified"`
	AssuranceScorePct          int             `json:"assurance_score_pct"`
	Diagnostic                 string          `json:"diagnostic"`
	UnitItems                  []GabowUnitItem `json:"unit_items"`
	Verdict                    string          `json:"verdict"`
	GateGabowSCCSafe           bool            `json:"gate_gabow_scc_safe"`
	ProofDigestSHA256          string          `json:"proof_digest_sha256"`
}

// PresetGabowSCCSpec returns deterministic 8-unit bare-metal supervision digraphs.
func PresetGabowSCCSpec(preset, graphName string) GabowSCCSpec {
	name := graphName
	if name == "" {
		name = "gabow-twostack-scc-v54"
	}
	units := []string{
		"cgroup_root_0",
		"netlink_mon_1",
		"quorum_lease_2",
		"fencing_watchdog_3",
		"wal_shipper_4",
		"raft_applier_5",
		"ingress_mux_6",
		"readiness_seal_7",
	}

	switch preset {
	case "merged_boundary_spine_coupled_scc_warn":
		// 2-unit co-fencing cycle {quorum_lease_2 <-> wal_shipper_4} pops boundary stack B along a 7-stage chain (7/8 = 87.5% >= 85% warn).
		return GabowSCCSpec{
			GraphName:         name,
			Preset:            preset,
			Units:             units,
			MaxAllowedSCCSize: 2,
			MaxStageCap:       8,
			Arcs: []GabowSupervisionArc{
				{ArcLabel: "sup_01", FromUnit: "cgroup_root_0", ToUnit: "netlink_mon_1"},
				{ArcLabel: "sup_12", FromUnit: "netlink_mon_1", ToUnit: "quorum_lease_2"},
				{ArcLabel: "ring_24", FromUnit: "quorum_lease_2", ToUnit: "wal_shipper_4"},
				{ArcLabel: "ring_42", FromUnit: "wal_shipper_4", ToUnit: "quorum_lease_2"},
				{ArcLabel: "sup_43", FromUnit: "wal_shipper_4", ToUnit: "fencing_watchdog_3"},
				{ArcLabel: "sup_35", FromUnit: "fencing_watchdog_3", ToUnit: "raft_applier_5"},
				{ArcLabel: "sup_56", FromUnit: "raft_applier_5", ToUnit: "ingress_mux_6"},
				{ArcLabel: "sup_67", FromUnit: "ingress_mux_6", ToUnit: "readiness_seal_7"},
			},
		}
	case "multi_daemon_livelock_ring_breach":
		// 4-daemon livelock cycle {2 -> 3 -> 4 -> 5 -> 2} collapses 3 boundary frames on stack B (size 4 > max_allowed 1).
		return GabowSCCSpec{
			GraphName:         name,
			Preset:            preset,
			Units:             units,
			MaxAllowedSCCSize: 1,
			MaxStageCap:       6,
			Arcs: []GabowSupervisionArc{
				{ArcLabel: "init_01", FromUnit: "cgroup_root_0", ToUnit: "netlink_mon_1"},
				{ArcLabel: "init_12", FromUnit: "netlink_mon_1", ToUnit: "quorum_lease_2"},
				{ArcLabel: "live_23", FromUnit: "quorum_lease_2", ToUnit: "fencing_watchdog_3"},
				{ArcLabel: "live_34", FromUnit: "fencing_watchdog_3", ToUnit: "wal_shipper_4"},
				{ArcLabel: "live_45", FromUnit: "wal_shipper_4", ToUnit: "raft_applier_5"},
				{ArcLabel: "live_52", FromUnit: "raft_applier_5", ToUnit: "quorum_lease_2"},
				{ArcLabel: "exit_56", FromUnit: "raft_applier_5", ToUnit: "ingress_mux_6"},
				{ArcLabel: "exit_67", FromUnit: "ingress_mux_6", ToUnit: "readiness_seal_7"},
			},
		}
	default:
		if preset == "" {
			preset = "certified_gabow_twostack_acyclic_dag"
		}
		// Stratified 6-stage supervision DAG: 8 singleton SCCs, 0 boundary contractions, 6/8 = 75.0%.
		return GabowSCCSpec{
			GraphName:         name,
			Preset:            preset,
			Units:             units,
			MaxAllowedSCCSize: 1,
			MaxStageCap:       8,
			Arcs: []GabowSupervisionArc{
				{ArcLabel: "dag_01", FromUnit: "cgroup_root_0", ToUnit: "netlink_mon_1"},
				{ArcLabel: "dag_02", FromUnit: "cgroup_root_0", ToUnit: "quorum_lease_2"},
				{ArcLabel: "dag_13", FromUnit: "netlink_mon_1", ToUnit: "fencing_watchdog_3"},
				{ArcLabel: "dag_24", FromUnit: "quorum_lease_2", ToUnit: "wal_shipper_4"},
				{ArcLabel: "dag_35", FromUnit: "fencing_watchdog_3", ToUnit: "raft_applier_5"},
				{ArcLabel: "dag_45", FromUnit: "wal_shipper_4", ToUnit: "raft_applier_5"},
				{ArcLabel: "dag_56", FromUnit: "raft_applier_5", ToUnit: "ingress_mux_6"},
				{ArcLabel: "dag_67", FromUnit: "ingress_mux_6", ToUnit: "readiness_seal_7"},
			},
		}
	}
}

func bfsReachGabow(n int, adj [][]int) [][]bool {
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

// CertifyGabowSCC executes Gabow's single-pass two-stack path-based SCC extraction
// and certifies mutual reachability and topological condensation ordering.
func CertifyGabowSCC(spec GabowSCCSpec) (*GabowSCCReport, error) {
	n := len(spec.Units)
	if n == 0 {
		return nil, errors.New("gabowscc: units must be non-empty")
	}
	maxAllowed := spec.MaxAllowedSCCSize
	if maxAllowed <= 0 {
		maxAllowed = 1
	}
	stageCap := spec.MaxStageCap
	if stageCap <= 0 {
		stageCap = max(4, n)
	}

	idxOf := make(map[string]int, n)
	for i, u := range spec.Units {
		if u == "" {
			return nil, errors.New("gabowscc: empty unit name")
		}
		if _, dup := idxOf[u]; dup {
			return nil, fmt.Errorf("gabowscc: duplicate unit %q", u)
		}
		idxOf[u] = i
	}

	adj := make([][]int, n)
	for _, a := range spec.Arcs {
		u, okU := idxOf[a.FromUnit]
		v, okV := idxOf[a.ToUnit]
		if !okU || !okV {
			return nil, fmt.Errorf("gabowscc: unknown endpoint on arc %q", a.ArcLabel)
		}
		adj[u] = append(adj[u], v)
	}

	// Gabow's two-stack state: S (active path vertices), B (candidate root preorders)
	preorder := make([]int, n)
	assigned := make([]bool, n)
	stackS := make([]int, 0, n)
	stackB := make([]int, 0, n)
	clock := 0
	boundaryPops := 0
	peakB := 0
	var sinkFirstComps [][]int

	var dfs func(v int)
	dfs = func(v int) {
		clock++
		preorder[v] = clock
		stackS = append(stackS, v)
		stackB = append(stackB, preorder[v])
		if len(stackB) > peakB {
			peakB = len(stackB)
		}

		for _, w := range adj[v] {
			if preorder[w] == 0 {
				dfs(w)
			} else if !assigned[w] {
				for len(stackB) > 0 && stackB[len(stackB)-1] > preorder[w] {
					stackB = stackB[:len(stackB)-1]
					boundaryPops++
				}
			}
		}

		if len(stackB) > 0 && stackB[len(stackB)-1] == preorder[v] {
			stackB = stackB[:len(stackB)-1]
			var comp []int
			for len(stackS) > 0 {
				top := stackS[len(stackS)-1]
				stackS = stackS[:len(stackS)-1]
				assigned[top] = true
				comp = append(comp, top)
				if top == v {
					break
				}
			}
			sinkFirstComps = append(sinkFirstComps, comp)
		}
	}

	for i := 0; i < n; i++ {
		if preorder[i] == 0 {
			dfs(i)
		}
	}

	// Reverse sink-first components to obtain exact source-first topological SCC IDs
	numSCC := len(sinkFirstComps)
	topoComps := make([][]int, numSCC)
	topoID := make([]int, n)
	maxSCC := 0
	nonTrivial := 0
	var witness []string

	for i := 0; i < numSCC; i++ {
		comp := sinkFirstComps[numSCC-1-i]
		topoComps[i] = comp
		if len(comp) > maxSCC {
			maxSCC = len(comp)
		}
		if len(comp) > 1 {
			nonTrivial++
		}
		if len(comp) > maxAllowed && len(comp) > len(witness) {
			witness = make([]string, len(comp))
			for k, u := range comp {
				witness[k] = spec.Units[u]
			}
		}
		for _, u := range comp {
			topoID[u] = i
		}
	}

	topoOK := true
	condSeen := make(map[[2]int]bool)
	condAdj := make([][]int, numSCC)
	for u := 0; u < n; u++ {
		cu := topoID[u]
		for _, v := range adj[u] {
			cv := topoID[v]
			if cu == cv {
				continue
			}
			if cu > cv {
				topoOK = false
			}
			key := [2]int{cu, cv}
			if !condSeen[key] {
				condSeen[key] = true
				condAdj[cu] = append(condAdj[cu], cv)
			}
		}
	}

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
	critStages := 1
	for _, st := range stageDP {
		if st > critStages {
			critStages = st
		}
	}

	reach := bfsReachGabow(n, adj)
	mutualOK := true
	for i := 0; i < n && mutualOK; i++ {
		for j := i + 1; j < n; j++ {
			if (reach[i][j] && reach[j][i]) != (topoID[i] == topoID[j]) {
				mutualOK = false
				break
			}
		}
	}

	items := make([]GabowUnitItem, n)
	for i := 0; i < n; i++ {
		cid := topoID[i]
		sz := len(topoComps[cid])
		st := stageDP[cid]
		role := "SINGLETON_ROOT_B"
		if sz > maxAllowed {
			role = "LIVELOCK_MERGED_B"
		} else if sz > 1 {
			role = "COUPLED_BOUNDARY_B"
		}
		pct := max(8, min(100, int(math.Round((float64(st)/float64(max(1, critStages)))*100.0))))
		if sz > maxAllowed {
			pct = 100
		}
		items[i] = GabowUnitItem{
			UnitName:          spec.Units[i],
			PreorderIndex:     preorder[i],
			TopologicalSCCID:  cid,
			SCCSize:           sz,
			CondensationStage: st,
			StackRole:         role,
			ClampedStagePct:   pct,
		}
	}

	stageUtilPct := (float64(critStages) / float64(stageCap)) * 100.0
	ringPct := max(0, min(100, int(math.Round(stageUtilPct))))
	livelockFree := maxSCC <= maxAllowed

	verdict := "CERTIFIED_GABOW_PATH_STACK_CONDENSATION_SAFE"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf("Gabow two-stack SCC certified (0 lowlink, 0 G^T): %d/%d SCCs, B_pops=%d, stages=%d/%d (%.1f%%), mutual=%v.",
		numSCC, n, boundaryPops, critStages, stageCap, stageUtilPct, mutualOK)

	if !topoOK || !mutualOK || !livelockFree || critStages > stageCap {
		verdict = "VIOLATED_GABOW_LIVELOCK_SCC_BREACH"
		gateSafe = false
		score = 20
		ringPct = 100
		diag = fmt.Sprintf("Gabow two-stack livelock breach: max_scc=%d > allowed=%d (B_pops=%d, witness=%v), stages=%d/%d.",
			maxSCC, maxAllowed, boundaryPops, witness, critStages, stageCap)
	} else if nonTrivial > 0 || stageUtilPct >= 85.0 {
		verdict = "WARN_BOUNDARY_STACK_CYCLE_OR_DEEP_STAGE"
		gateSafe = true
		score = 84
		diag = fmt.Sprintf("Gabow condensation valid with boundary-stack cycle / deep stage warning: B_pops=%d, non_trivial=%d, stages=%d/%d (%.1f%%).",
			boundaryPops, nonTrivial, critStages, stageCap, stageUtilPct)
	}

	name := spec.GraphName
	if name == "" {
		name = "gabow-twostack-scc"
	}
	preset := spec.Preset
	if preset == "" {
		preset = "custom"
	}

	canon := fmt.Sprintf("gabowscc|%s|%s|%d|%d|%d|%d|%d|%.2f|%s",
		name, preset, n, len(spec.Arcs), numSCC, boundaryPops, critStages, stageUtilPct, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &GabowSCCReport{
		ProofID:                    "gbw_" + digest[:12],
		GraphName:                  name,
		Preset:                     preset,
		UnitsCount:                 n,
		ArcsCount:                  len(spec.Arcs),
		SCCsCount:                  numSCC,
		MaxSCCSize:                 maxSCC,
		MaxAllowedSCCSize:          maxAllowed,
		BoundaryStackContractions:  boundaryPops,
		PeakBoundaryStackDepth:     peakB,
		CondensationCriticalStages: critStages,
		MaxStageCap:                stageCap,
		LivelockWitnessUnits:       witness,
		StageUtilizationPct:        stageUtilPct,
		ClampedStageRingPct:        ringPct,
		ZeroLowlinkZeroTransposeOK: true,
		MutualReachabilityVerified: mutualOK,
		CondensationTopoVerified:   topoOK,
		AssuranceScorePct:          score,
		Diagnostic:                 diag,
		UnitItems:                  items,
		Verdict:                    verdict,
		GateGabowSCCSafe:           gateSafe,
		ProofDigestSHA256:          digest,
	}, nil
}
