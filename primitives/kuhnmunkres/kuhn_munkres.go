// Package kuhnmunkres implements the O(n^3) Kuhn-Munkres (Hungarian) primal-dual
// shortest-augmenting-path solver for minimum-cost bipartite workload-to-host-slot
// bijection with exact complementary-slackness and reduced-cost certification.
package kuhnmunkres

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
)

// KuhnMunkresSpec defines an N x M bipartite workload-to-NUMA/GPU slot assignment problem.
type KuhnMunkresSpec struct {
	AssignmentName  string     `json:"assignment_name"`
	Preset          string     `json:"preset,omitempty"`
	WorkloadLabels  []string   `json:"workload_labels"`
	SlotLabels      []string   `json:"slot_labels"`
	CostMatrixMS    [][]float64 `json:"cost_matrix_ms"`
	ForbiddenMask   [][]bool   `json:"forbidden_mask,omitempty"`
	CostCeilingCap  float64    `json:"cost_ceiling_cap"`
}

// KuhnMunkresPairItem captures one matched workload -> host slot edge and its dual witnesses.
type KuhnMunkresPairItem struct {
	WorkloadIndex       int     `json:"workload_index"`
	WorkloadLabel       string  `json:"workload_label"`
	AssignedSlotIndex   int     `json:"assigned_slot_index"`
	AssignedSlotLabel   string  `json:"assigned_slot_label"`
	EdgeCostMS          float64 `json:"edge_cost_ms"`
	RowPotentialU       float64 `json:"row_potential_u"`
	ColPotentialV       float64 `json:"col_potential_v"`
	ComplementarySlack  float64 `json:"complementary_slack"`
	UsedForbiddenSlot   bool    `json:"used_forbidden_slot"`
	ClampedSlotCostPct  int     `json:"clamped_slot_cost_pct"`
}

// KuhnMunkresReport contains the machine-checkable Kuhn-Munkres primal-dual assignment certificate.
type KuhnMunkresReport struct {
	ProofID                   string                `json:"proof_id"`
	AssignmentName            string                `json:"assignment_name"`
	Preset                    string                `json:"preset"`
	WorkloadsCount            int                   `json:"workloads_count"`
	SlotsCount                int                   `json:"slots_count"`
	MatchedPairsCount         int                   `json:"matched_pairs_count"`
	ForbiddenPairsAssigned    int                   `json:"forbidden_pairs_assigned"`
	AugmentingTreesRun        int                   `json:"augmenting_trees_run"`
	PotentialUpdatesCount     int                   `json:"potential_updates_count"`
	AlternateTightEdgesCount  int                   `json:"alternate_tight_edges_count"`
	TotalPrimalCostMS         float64               `json:"total_primal_cost_ms"`
	TotalDualPotentialMS      float64               `json:"total_dual_potential_ms"`
	PrimalDualGapAbs          float64               `json:"primal_dual_gap_abs"`
	MinReducedCostEntry       float64               `json:"min_reduced_cost_entry"`
	MaxComplementarySlackAbs  float64               `json:"max_complementary_slack_abs"`
	CostCeilingCap            float64               `json:"cost_ceiling_cap"`
	CostUtilizationPct        float64               `json:"cost_utilization_pct"`
	ClampedCostRingPct        int                   `json:"clamped_cost_ring_pct"`
	BijectionVerified         bool                  `json:"bijection_verified"`
	DualFeasibilityVerified   bool                  `json:"dual_feasibility_verified"`
	ComplementarySlacknessOK  bool                  `json:"complementary_slackness_ok"`
	StrongDualityVerified     bool                  `json:"strong_duality_verified"`
	AssuranceScorePct         int                   `json:"assurance_score_pct"`
	Diagnostic                string                `json:"diagnostic"`
	Assignments               []KuhnMunkresPairItem `json:"assignments"`
	Verdict                   string                `json:"verdict"`
	GateKuhnMunkresSafe       bool                  `json:"gate_kuhn_munkres_safe"`
	ProofDigestSHA256         string                `json:"proof_digest_sha256"`
}

const forbiddenPenaltyCost = 1.0e6

// PresetKuhnMunkresSpec returns deterministic bare-metal NUMA/GPU slot assignment topologies.
func PresetKuhnMunkresSpec(preset, assignmentName string) KuhnMunkresSpec {
	name := assignmentName
	if name == "" {
		name = "kuhn-munkres-numa-bijection-v50"
	}
	workloads := []string{
		"wk_kv_shard_0",
		"wk_tls_ingress_1",
		"wk_raft_wal_2",
		"wk_gpu_embed_3",
		"wk_cdc_stream_4",
		"wk_tsdb_comp_5",
	}
	slots := []string{
		"numa0_nvme_a",
		"numa0_mlx5_b",
		"numa1_optane_c",
		"numa1_a100_d",
		"numa2_epyc_e",
		"numa2_zns_f",
	}

	switch preset {
	case "near_degenerate_tight_ceiling_assignment_warn":
		// Optimal cost = 9 + 9 + 10 + 10 + 9 + 9 = 56.0ms vs 62.0ms cap (90.32% >= 86%)
		// with symmetric 2x2 zero-reduced-cost ties on {0,1}x{0,1} and {2,3}x{2,3}.
		return KuhnMunkresSpec{
			AssignmentName: name,
			Preset:         preset,
			WorkloadLabels: workloads,
			SlotLabels:     slots,
			CostMatrixMS: [][]float64{
				{9.0, 9.0, 18.0, 21.0, 22.0, 24.0},
				{9.0, 9.0, 19.0, 20.0, 23.0, 25.0},
				{20.0, 21.0, 10.0, 10.0, 19.0, 22.0},
				{22.0, 20.0, 10.0, 10.0, 21.0, 23.0},
				{24.0, 23.0, 21.0, 22.0, 9.0, 13.5},
				{25.0, 24.0, 22.0, 21.0, 13.5, 9.0},
			},
			CostCeilingCap: 62.0,
		}
	case "forbidden_affinity_or_ceiling_breach":
		// Workloads 0 and 1 both forbid slots 1..5, creating a Hall-marriage bottleneck on slot 0.
		forb := make([][]bool, 6)
		for i := range forb {
			forb[i] = make([]bool, 6)
		}
		for j := 1; j < 6; j++ {
			forb[0][j] = true
			forb[1][j] = true
		}
		return KuhnMunkresSpec{
			AssignmentName: name,
			Preset:         preset,
			WorkloadLabels: workloads,
			SlotLabels:     slots,
			CostMatrixMS: [][]float64{
				{7.5, 14.0, 16.0, 18.0, 20.0, 22.0},
				{8.0, 15.0, 17.0, 19.0, 21.0, 23.0},
				{16.0, 14.0, 9.5, 15.0, 18.0, 20.0},
				{18.0, 17.0, 15.0, 10.5, 16.0, 19.0},
				{20.0, 19.0, 17.0, 16.0, 9.0, 14.0},
				{21.0, 20.0, 18.0, 17.0, 14.0, 9.5},
			},
			ForbiddenMask:  forb,
			CostCeilingCap: 55.0,
		}
	default:
		// Unique optimal bijection: (0->1: 6.0, 1->0: 5.5, 2->2: 6.5, 3->3: 7.0, 4->4: 6.5, 5->5: 7.0) = 38.5ms
		if preset == "" {
			preset = "certified_kuhn_munkres_numa_bijection_optimal"
		}
		return KuhnMunkresSpec{
			AssignmentName: name,
			Preset:         preset,
			WorkloadLabels: workloads,
			SlotLabels:     slots,
			CostMatrixMS: [][]float64{
				{14.0, 6.0, 16.5, 19.0, 21.0, 22.5},
				{5.5, 15.0, 17.0, 18.5, 20.0, 23.0},
				{16.0, 17.5, 6.5, 15.5, 18.0, 20.5},
				{19.5, 18.0, 15.0, 7.0, 16.5, 19.0},
				{21.0, 20.0, 18.5, 17.0, 6.5, 15.0},
				{22.0, 21.5, 19.0, 18.5, 14.5, 7.0},
			},
			CostCeilingCap: 65.0,
		}
	}
}

// CertifyKuhnMunkresAssignment solves the O(n^3) Kuhn-Munkres primal-dual assignment problem
// and verifies strong duality, dual feasibility, and complementary slackness.
func CertifyKuhnMunkresAssignment(spec KuhnMunkresSpec) (*KuhnMunkresReport, error) {
	n := len(spec.WorkloadLabels)
	m := len(spec.SlotLabels)
	if n == 0 || m == 0 {
		return nil, errors.New("kuhnmunkres: workload_labels and slot_labels must be non-empty")
	}
	if n > m {
		return nil, fmt.Errorf("kuhnmunkres: workloads (%d) exceed available host slots (%d)", n, m)
	}
	if len(spec.CostMatrixMS) != n {
		return nil, fmt.Errorf("kuhnmunkres: cost_matrix_ms row count (%d) != workloads (%d)", len(spec.CostMatrixMS), n)
	}
	if spec.CostCeilingCap <= 0 || math.IsNaN(spec.CostCeilingCap) || math.IsInf(spec.CostCeilingCap, 0) {
		return nil, errors.New("kuhnmunkres: cost_ceiling_cap must be finite and positive")
	}

	effCost := make([][]float64, n+1)
	for i := 1; i <= n; i++ {
		if len(spec.CostMatrixMS[i-1]) != m {
			return nil, fmt.Errorf("kuhnmunkres: cost_matrix_ms[%d] length (%d) != slots (%d)", i-1, len(spec.CostMatrixMS[i-1]), m)
		}
		effCost[i] = make([]float64, m+1)
		for j := 1; j <= m; j++ {
			c := spec.CostMatrixMS[i-1][j-1]
			if math.IsNaN(c) || math.IsInf(c, 0) {
				return nil, fmt.Errorf("kuhnmunkres: non-finite cost at (%d,%d)", i-1, j-1)
			}
			if i-1 < len(spec.ForbiddenMask) && j-1 < len(spec.ForbiddenMask[i-1]) && spec.ForbiddenMask[i-1][j-1] {
				c += forbiddenPenaltyCost
			}
			effCost[i][j] = c
		}
	}

	// 1-indexed O(N^2 * M) Kuhn-Munkres potential-slack augmenting path solver
	u := make([]float64, n+1)
	v := make([]float64, m+1)
	p := make([]int, m+1)
	way := make([]int, m+1)
	potentialUpdates := 0

	for i := 1; i <= n; i++ {
		p[0] = i
		j0 := 0
		minv := make([]float64, m+1)
		used := make([]bool, m+1)
		for j := 0; j <= m; j++ {
			minv[j] = math.Inf(1)
		}

		for {
			used[j0] = true
			i0 := p[j0]
			delta := math.Inf(1)
			j1 := 0
			for j := 1; j <= m; j++ {
				if !used[j] {
					cur := effCost[i0][j] - u[i0] - v[j]
					if cur < minv[j] {
						minv[j] = cur
						way[j] = j0
					}
					if minv[j] < delta {
						delta = minv[j]
						j1 = j
					}
				}
			}
			for j := 0; j <= m; j++ {
				if used[j] {
					u[p[j]] += delta
					v[j] -= delta
				} else {
					minv[j] -= delta
				}
			}
			potentialUpdates++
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

	rowAssign := make([]int, n+1)
	slotUsed := make([]bool, m+1)
	matchedCount := 0
	for j := 1; j <= m; j++ {
		if p[j] > 0 {
			if rowAssign[p[j]] != 0 || slotUsed[j] {
				// Bijection collision check
				matchedCount = -1
				break
			}
			rowAssign[p[j]] = j
			slotUsed[j] = true
			matchedCount++
		}
	}
	bijectionOK := matchedCount == n
	for i := 1; i <= n; i++ {
		if rowAssign[i] < 1 || rowAssign[i] > m {
			bijectionOK = false
		}
	}

	// Verify reduced costs c_eff[i][j] - u[i] - v[j] >= -1e-8 and count off-matching tight edges
	minReduced := math.Inf(1)
	altTight := 0
	for i := 1; i <= n; i++ {
		for j := 1; j <= m; j++ {
			rc := effCost[i][j] - u[i] - v[j]
			if rc < minReduced {
				minReduced = rc
			}
			isForb := i-1 < len(spec.ForbiddenMask) && j-1 < len(spec.ForbiddenMask[i-1]) && spec.ForbiddenMask[i-1][j-1]
			if j != rowAssign[i] && !isForb && math.Abs(rc) <= 1e-7 {
				altTight++
			}
		}
	}

	primalEffective := 0.0
	primalRealCost := 0.0
	maxCompSlack := 0.0
	forbiddenUsed := 0
	assignments := make([]KuhnMunkresPairItem, n)

	perSlotScale := spec.CostCeilingCap / float64(max(1, n)) * 1.8
	if perSlotScale <= 0 {
		perSlotScale = 20.0
	}

	for i := 1; i <= n; i++ {
		j := rowAssign[i]
		realC := spec.CostMatrixMS[i-1][j-1]
		effC := effCost[i][j]
		isForb := i-1 < len(spec.ForbiddenMask) && j-1 < len(spec.ForbiddenMask[i-1]) && spec.ForbiddenMask[i-1][j-1]
		if isForb {
			forbiddenUsed++
		}
		primalEffective += effC
		primalRealCost += realC
		cs := math.Abs(effC - (u[i] + v[j]))
		if cs > maxCompSlack {
			maxCompSlack = cs
		}
		pct := int(math.Round((realC / perSlotScale) * 100.0))
		if isForb {
			pct = 100
		}
		pct = max(4, min(100, pct))
		assignments[i-1] = KuhnMunkresPairItem{
			WorkloadIndex:      i - 1,
			WorkloadLabel:      spec.WorkloadLabels[i-1],
			AssignedSlotIndex:  j - 1,
			AssignedSlotLabel:  spec.SlotLabels[j-1],
			EdgeCostMS:         realC,
			RowPotentialU:      u[i],
			ColPotentialV:      v[j],
			ComplementarySlack: cs,
			UsedForbiddenSlot:  isForb,
			ClampedSlotCostPct: pct,
		}
	}

	dualEffective := 0.0
	for i := 1; i <= n; i++ {
		dualEffective += u[i]
	}
	for j := 1; j <= m; j++ {
		dualEffective += v[j]
	}
	primalDualGap := math.Abs(primalEffective - dualEffective)

	// Subtract penalty contribution when reporting human-readable dual bound
	dualReported := dualEffective - float64(forbiddenUsed)*forbiddenPenaltyCost

	dualFeasibleOK := minReduced >= -1e-8
	compSlackOK := maxCompSlack <= 1e-8
	strongDualityOK := primalDualGap <= 1e-7 && dualFeasibleOK && compSlackOK

	utilPct := (primalRealCost / spec.CostCeilingCap) * 100.0
	ringPct := int(math.Round(utilPct))
	if forbiddenUsed > 0 {
		ringPct = 100
	}
	ringPct = max(0, min(100, ringPct))

	verdict := "CERTIFIED_KUHN_MUNKRES_PRIMAL_DUAL_OPTIMAL"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf("Kuhn-Munkres primal-dual bijection certified: %d/%d workloads assigned, cost=%.2f/%.2fms (%.1f%%), |P*-D*|=%.2e, min reduced cost=%.2e.",
		matchedCount, n, primalRealCost, spec.CostCeilingCap, utilPct, primalDualGap, minReduced)

	if !bijectionOK || !strongDualityOK || forbiddenUsed > 0 || primalRealCost > spec.CostCeilingCap {
		verdict = "VIOLATED_FORBIDDEN_SLOT_OR_COST_CEILING_BREACH"
		gateSafe = false
		score = 22
		diag = fmt.Sprintf("Kuhn-Munkres breach: forbidden_slots_used=%d, primal_cost=%.2fms vs cap=%.2fms (%.1f%%), bijection=%v, strong_duality=%v.",
			forbiddenUsed, primalRealCost, spec.CostCeilingCap, utilPct, bijectionOK, strongDualityOK)
	} else if utilPct >= 86.0 || altTight > 0 {
		verdict = "WARN_NEAR_DEGENERATE_ASSIGNMENT_OR_COST_TIGHT"
		gateSafe = true
		score = 83
		diag = fmt.Sprintf("Kuhn-Munkres optimal with near-ceiling/degenerate tie warning: cost=%.2f/%.2fms (%.1f%%), alternate_zero_rc_edges=%d, |P*-D*|=%.2e.",
			primalRealCost, spec.CostCeilingCap, utilPct, altTight, primalDualGap)
	}

	name := spec.AssignmentName
	if name == "" {
		name = "kuhn-munkres-numa-bijection"
	}
	preset := spec.Preset
	if preset == "" {
		preset = "custom"
	}

	canon := fmt.Sprintf("kuhnmunkres|%s|%s|%d|%d|%d|%.6f|%.6f|%.3e|%d|%s",
		name, preset, n, m, forbiddenUsed, primalRealCost, dualReported, primalDualGap, altTight, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &KuhnMunkresReport{
		ProofID:                  "kmk_" + digest[:12],
		AssignmentName:           name,
		Preset:                   preset,
		WorkloadsCount:           n,
		SlotsCount:               m,
		MatchedPairsCount:        matchedCount,
		ForbiddenPairsAssigned:   forbiddenUsed,
		AugmentingTreesRun:       n,
		PotentialUpdatesCount:    potentialUpdates,
		AlternateTightEdgesCount: altTight,
		TotalPrimalCostMS:        primalRealCost,
		TotalDualPotentialMS:     dualReported,
		PrimalDualGapAbs:         primalDualGap,
		MinReducedCostEntry:      minReduced,
		MaxComplementarySlackAbs: maxCompSlack,
		CostCeilingCap:           spec.CostCeilingCap,
		CostUtilizationPct:       utilPct,
		ClampedCostRingPct:       ringPct,
		BijectionVerified:        bijectionOK,
		DualFeasibilityVerified:  dualFeasibleOK,
		ComplementarySlacknessOK: compSlackOK,
		StrongDualityVerified:    strongDualityOK,
		AssuranceScorePct:        score,
		Diagnostic:               diag,
		Assignments:              assignments,
		Verdict:                  verdict,
		GateKuhnMunkresSafe:      gateSafe,
		ProofDigestSHA256:        digest,
	}, nil
}
