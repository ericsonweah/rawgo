// Package kargermincut implements Stoer-Wagner deterministic O(V^3) maximum-adjacency
// global minimum cut certification cross-checked against seeded Karger-Stein weighted
// random edge contractions across multi-POP peering meshes.
package kargermincut

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
)

// MinCutPeeringLink represents a weighted undirected peering trunk in Gbps.
type MinCutPeeringLink struct {
	LinkName     string  `json:"link_name"`
	POPA         string  `json:"pop_a"`
	POPB         string  `json:"pop_b"`
	CapacityGbps float64 `json:"capacity_gbps"`
}

// KargerMinCutSpec defines a multi-POP backbone mesh and minimum global cut SLA floor.
type KargerMinCutSpec struct {
	MeshName         string              `json:"mesh_name"`
	Preset           string              `json:"preset,omitempty"`
	POPs             []string            `json:"pops"`
	Links            []MinCutPeeringLink `json:"links"`
	ContractionTrials int                `json:"contraction_trials"`
	RandomSeed       uint64              `json:"random_seed"`
	MinCutFloorGbps  float64             `json:"min_cut_floor_gbps"`
}

// MinCutPOPDegreeItem captures per-POP weighted degree and partition membership in the global min-cut.
type MinCutPOPDegreeItem struct {
	POPName              string  `json:"pop_name"`
	WeightedDegreeGbps   float64 `json:"weighted_degree_gbps"`
	PartitionSide        string  `json:"partition_side"`
	CrossCutContribGbps  float64 `json:"cross_cut_contrib_gbps"`
	ClampedDegreeSharePct int    `json:"clamped_degree_share_pct"`
}

// KargerMinCutReport contains the machine-checkable Stoer-Wagner + Karger-Stein global min-cut certificate.
type KargerMinCutReport struct {
	ProofID                   string                `json:"proof_id"`
	MeshName                  string                `json:"mesh_name"`
	Preset                    string                `json:"preset"`
	POPsCount                 int                   `json:"pops_count"`
	LinksCount                int                   `json:"links_count"`
	StoerWagnerPhasesRun      int                   `json:"stoer_wagner_phases_run"`
	KargerTrialsRun           int                   `json:"karger_trials_run"`
	KargerOptimalHitsCount    int                   `json:"karger_optimal_hits_count"`
	GlobalMinCutGbps          float64               `json:"global_min_cut_gbps"`
	KargerBestCutGbps         float64               `json:"karger_best_cut_gbps"`
	MinVertexDegreeGbps       float64               `json:"min_vertex_degree_gbps"`
	MinCutFloorGbps           float64               `json:"min_cut_floor_gbps"`
	KargerOptimalHitRatePct   float64               `json:"karger_optimal_hit_rate_pct"`
	CutStressUtilizationPct   float64               `json:"cut_stress_utilization_pct"`
	ClampedCutStressRingPct   int                   `json:"clamped_cut_stress_ring_pct"`
	PartitionSetA             []string              `json:"partition_set_a"`
	PartitionSetB             []string              `json:"partition_set_b"`
	CutEdgesWitness           []string              `json:"cut_edges_witness"`
	CutPartitionVerified      bool                  `json:"cut_partition_verified"`
	StoerKargerAgreementOK    bool                  `json:"stoer_karger_agreement_ok"`
	FloorResilienceVerified   bool                  `json:"floor_resilience_verified"`
	AssuranceScorePct         int                   `json:"assurance_score_pct"`
	Diagnostic                string                `json:"diagnostic"`
	POPItems                  []MinCutPOPDegreeItem `json:"pop_items"`
	Verdict                   string                `json:"verdict"`
	GateMinCutSafe            bool                  `json:"gate_min_cut_safe"`
	ProofDigestSHA256         string                `json:"proof_digest_sha256"`
}

// PresetKargerMinCutSpec returns deterministic 6-POP backbone peering topologies.
func PresetKargerMinCutSpec(preset, meshName string) KargerMinCutSpec {
	name := meshName
	if name == "" {
		name = "stoer-karger-backbone-v51"
	}
	pops := []string{"iad_us_east", "ewr_ny_core", "ord_midwest", "dfw_south", "sfo_pacific", "fra_eu_west"}

	switch preset {
	case "narrow_bisection_bottleneck_near_floor_warn":
		// East {iad, ewr, fra} and West {ord, dfw, sfo} joined by 38 + 35 + 35 = 108 Gbps
		// vs MinCutFloorGbps = 100 Gbps -> stress = 100/108 = 92.6% >= 86.0% warn threshold.
		return KargerMinCutSpec{
			MeshName:          name,
			Preset:            preset,
			POPs:              pops,
			ContractionTrials: 64,
			RandomSeed:        0x517cc1b727220a95,
			MinCutFloorGbps:   100.0,
			Links: []MinCutPeeringLink{
				{LinkName: "iad_ewr_metro", POPA: "iad_us_east", POPB: "ewr_ny_core", CapacityGbps: 90},
				{LinkName: "iad_fra_tat1", POPA: "iad_us_east", POPB: "fra_eu_west", CapacityGbps: 80},
				{LinkName: "ewr_fra_tat2", POPA: "ewr_ny_core", POPB: "fra_eu_west", CapacityGbps: 85},
				{LinkName: "ord_dfw_core", POPA: "ord_midwest", POPB: "dfw_south", CapacityGbps: 90},
				{LinkName: "ord_sfo_north", POPA: "ord_midwest", POPB: "sfo_pacific", CapacityGbps: 85},
				{LinkName: "dfw_sfo_south", POPA: "dfw_south", POPB: "sfo_pacific", CapacityGbps: 85},
				{LinkName: "iad_ord_mid1", POPA: "iad_us_east", POPB: "ord_midwest", CapacityGbps: 38},
				{LinkName: "ewr_ord_mid2", POPA: "ewr_ny_core", POPB: "ord_midwest", CapacityGbps: 35},
				{LinkName: "iad_dfw_mid3", POPA: "iad_us_east", POPB: "dfw_south", CapacityGbps: 35},
			},
		}
	case "thin_transatlantic_cut_floor_breach":
		// Trans-cluster cut between {iad, ewr, ord, dfw, sfo} and {fra} (or 3-vs-3) = 42 Gbps < 100 Gbps floor.
		return KargerMinCutSpec{
			MeshName:          name,
			Preset:            preset,
			POPs:              pops,
			ContractionTrials: 64,
			RandomSeed:        0x517cc1b727220a95,
			MinCutFloorGbps:   100.0,
			Links: []MinCutPeeringLink{
				{LinkName: "iad_ewr_metro", POPA: "iad_us_east", POPB: "ewr_ny_core", CapacityGbps: 95},
				{LinkName: "iad_ord_core", POPA: "iad_us_east", POPB: "ord_midwest", CapacityGbps: 80},
				{LinkName: "ewr_ord_core", POPA: "ewr_ny_core", POPB: "ord_midwest", CapacityGbps: 75},
				{LinkName: "ord_dfw_core", POPA: "ord_midwest", POPB: "dfw_south", CapacityGbps: 85},
				{LinkName: "dfw_sfo_core", POPA: "dfw_south", POPB: "sfo_pacific", CapacityGbps: 85},
				{LinkName: "ord_sfo_core", POPA: "ord_midwest", POPB: "sfo_pacific", CapacityGbps: 75},
				{LinkName: "iad_fra_thin1", POPA: "iad_us_east", POPB: "fra_eu_west", CapacityGbps: 22},
				{LinkName: "ewr_fra_thin2", POPA: "ewr_ny_core", POPB: "fra_eu_west", CapacityGbps: 20},
			},
		}
	default:
		if preset == "" {
			preset = "certified_stoer_wagner_backbone_mincut_safe"
		}
		// Rich 6-POP mesh where global min-cut = 140 Gbps vs 100 Gbps floor (stress = 71.4% < 86%).
		return KargerMinCutSpec{
			MeshName:          name,
			Preset:            preset,
			POPs:              pops,
			ContractionTrials: 64,
			RandomSeed:        0x517cc1b727220a95,
			MinCutFloorGbps:   100.0,
			Links: []MinCutPeeringLink{
				{LinkName: "iad_ewr_metro", POPA: "iad_us_east", POPB: "ewr_ny_core", CapacityGbps: 80},
				{LinkName: "iad_ord_core", POPA: "iad_us_east", POPB: "ord_midwest", CapacityGbps: 65},
				{LinkName: "iad_dfw_south", POPA: "iad_us_east", POPB: "dfw_south", CapacityGbps: 55},
				{LinkName: "ewr_fra_tat1", POPA: "ewr_ny_core", POPB: "fra_eu_west", CapacityGbps: 75},
				{LinkName: "iad_fra_tat2", POPA: "iad_us_east", POPB: "fra_eu_west", CapacityGbps: 65},
				{LinkName: "ewr_ord_north", POPA: "ewr_ny_core", POPB: "ord_midwest", CapacityGbps: 55},
				{LinkName: "ord_dfw_mid", POPA: "ord_midwest", POPB: "dfw_south", CapacityGbps: 60},
				{LinkName: "ord_sfo_west1", POPA: "ord_midwest", POPB: "sfo_pacific", CapacityGbps: 75},
				{LinkName: "dfw_sfo_west2", POPA: "dfw_south", POPB: "sfo_pacific", CapacityGbps: 70},
			},
		}
	}
}

type xorshift64Star struct {
	state uint64
}

func (r *xorshift64Star) nextFloat64() float64 {
	x := r.state
	if x == 0 {
		x = 0x9e3779b97f4a7c15
	}
	x ^= x >> 12
	x ^= x << 25
	x ^= x >> 27
	r.state = x
	val := (x * 0x2545F4914F6CDD1D) >> 11
	return float64(val) / float64(uint64(1)<<53)
}

// CertifyGlobalMinCut executes Stoer-Wagner deterministic global min-cut alongside
// seeded Karger-Stein weighted random edge contractions and verifies cut-partition equality.
func CertifyGlobalMinCut(spec KargerMinCutSpec) (*KargerMinCutReport, error) {
	n := len(spec.POPs)
	if n < 2 {
		return nil, errors.New("kargermincut: at least 2 POPs are required")
	}
	if spec.MinCutFloorGbps <= 0 {
		return nil, errors.New("kargermincut: min_cut_floor_gbps must be positive")
	}
	idxOf := make(map[string]int, n)
	for i, p := range spec.POPs {
		if p == "" {
			return nil, errors.New("kargermincut: empty POP name")
		}
		if _, dup := idxOf[p]; dup {
			return nil, fmt.Errorf("kargermincut: duplicate POP %q", p)
		}
		idxOf[p] = i
	}

	origW := make([][]float64, n)
	for i := 0; i < n; i++ {
		origW[i] = make([]float64, n)
	}
	for _, ln := range spec.Links {
		u, okU := idxOf[ln.POPA]
		v, okV := idxOf[ln.POPB]
		if !okU || !okV {
			return nil, fmt.Errorf("kargermincut: unknown POP on link %q", ln.LinkName)
		}
		if ln.CapacityGbps < 0 || math.IsNaN(ln.CapacityGbps) || math.IsInf(ln.CapacityGbps, 0) {
			return nil, fmt.Errorf("kargermincut: invalid capacity on link %q", ln.LinkName)
		}
		if u == v {
			continue
		}
		origW[u][v] += ln.CapacityGbps
		origW[v][u] += ln.CapacityGbps
	}

	// Phase 1: Deterministic Stoer-Wagner O(V^3) Global Minimum Cut
	w := make([][]float64, n)
	members := make([][]int, n)
	active := make([]bool, n)
	for i := 0; i < n; i++ {
		w[i] = make([]float64, n)
		copy(w[i], origW[i])
		members[i] = []int{i}
		active[i] = true
	}

	bestCut := math.Inf(1)
	var bestSide []int
	phases := 0

	for phase := 0; phase < n-1; phase++ {
		phases++
		inA := make([]bool, n)
		accW := make([]float64, n)
		prev, last := -1, -1
		remActive := n - phase

		for step := 0; step < remActive; step++ {
			pick := -1
			maxVal := -1.0
			for v := 0; v < n; v++ {
				if active[v] && !inA[v] && accW[v] > maxVal {
					maxVal = accW[v]
					pick = v
				}
			}
			inA[pick] = true
			prev = last
			last = pick
			if step == remActive-1 {
				if maxVal < bestCut {
					bestCut = maxVal
					bestSide = make([]int, len(members[last]))
					copy(bestSide, members[last])
				}
				// Merge supernode `last` into `prev`
				for v := 0; v < n; v++ {
					if v != prev && active[v] {
						w[prev][v] += w[last][v]
						w[v][prev] = w[prev][v]
					}
				}
				members[prev] = append(members[prev], members[last]...)
				active[last] = false
			} else {
				for v := 0; v < n; v++ {
					if active[v] && !inA[v] {
						accW[v] += w[pick][v]
					}
				}
			}
		}
	}

	// Phase 2: Seeded Karger-Stein Weighted Edge Contraction Trials
	trials := spec.ContractionTrials
	if trials <= 0 {
		trials = 64
	}
	seed := spec.RandomSeed
	if seed == 0 {
		seed = 0x517cc1b727220a95
	}
	rng := &xorshift64Star{state: seed}
	kargerBest := math.Inf(1)
	kargerHits := 0

	for tr := 0; tr < trials; tr++ {
		parent := make([]int, n)
		for i := 0; i < n; i++ {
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
		superNodes := n
		for superNodes > 2 {
			totCap := 0.0
			for i := 0; i < n; i++ {
				for j := i + 1; j < n; j++ {
					if origW[i][j] > 0 && find(i) != find(j) {
						totCap += origW[i][j]
					}
				}
			}
			if totCap <= 1e-12 {
				break
			}
			target := rng.nextFloat64() * totCap
			cum := 0.0
			pickU, pickV := -1, -1
			for i := 0; i < n && pickU < 0; i++ {
				for j := i + 1; j < n; j++ {
					if origW[i][j] > 0 && find(i) != find(j) {
						cum += origW[i][j]
						if cum >= target {
							pickU, pickV = find(i), find(j)
							break
						}
					}
				}
			}
			if pickU < 0 {
				break
			}
			parent[pickV] = pickU
			superNodes--
		}
		cutTr := 0.0
		for i := 0; i < n; i++ {
			for j := i + 1; j < n; j++ {
				if find(i) != find(j) {
					cutTr += origW[i][j]
				}
			}
		}
		if cutTr < kargerBest {
			kargerBest = cutTr
		}
		if math.Abs(cutTr-bestCut) <= 1e-7 {
			kargerHits++
		}
	}

	// Verify Stoer-Wagner partition directly on original graph
	inBest := make([]bool, n)
	for _, idx := range bestSide {
		inBest[idx] = true
	}
	directCut := 0.0
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			if inBest[i] != inBest[j] {
				directCut += origW[i][j]
			}
		}
	}
	partA := make([]string, 0, n)
	partB := make([]string, 0, n)
	for i := 0; i < n; i++ {
		if inBest[i] {
			partA = append(partA, spec.POPs[i])
		} else {
			partB = append(partB, spec.POPs[i])
		}
	}
	sort.Strings(partA)
	sort.Strings(partB)

	cutEdges := make([]string, 0)
	for _, ln := range spec.Links {
		u := idxOf[ln.POPA]
		v := idxOf[ln.POPB]
		if inBest[u] != inBest[v] && ln.CapacityGbps > 0 {
			cutEdges = append(cutEdges, fmt.Sprintf("%s(%.0fG)", ln.LinkName, ln.CapacityGbps))
		}
	}
	sort.Strings(cutEdges)

	deg := make([]float64, n)
	maxDeg := 1.0
	minDeg := math.Inf(1)
	for i := 0; i < n; i++ {
		s := 0.0
		for j := 0; j < n; j++ {
			s += origW[i][j]
		}
		deg[i] = s
		if s > maxDeg {
			maxDeg = s
		}
		if s < minDeg {
			minDeg = s
		}
	}

	popItems := make([]MinCutPOPDegreeItem, n)
	for i := 0; i < n; i++ {
		cross := 0.0
		for j := 0; j < n; j++ {
			if inBest[i] != inBest[j] {
				cross += origW[i][j]
			}
		}
		side := "PARTITION_CORE"
		if inBest[i] {
			side = "MINCUT_SHORE_S"
		}
		popItems[i] = MinCutPOPDegreeItem{
			POPName:               spec.POPs[i],
			WeightedDegreeGbps:    deg[i],
			PartitionSide:         side,
			CrossCutContribGbps:   cross,
			ClampedDegreeSharePct: max(6, min(100, int(math.Round((deg[i]/maxDeg)*100.0)))),
		}
	}

	cutPartitionOK := len(partA) >= 1 && len(partB) >= 1 && math.Abs(directCut-bestCut) <= 1e-8 && bestCut <= minDeg+1e-8
	stoerKargerOK := math.Abs(kargerBest-bestCut) <= 1e-7
	hitRatePct := (float64(kargerHits) / float64(trials)) * 100.0
	floorOK := bestCut >= spec.MinCutFloorGbps

	stressPct := 100.0
	if bestCut > 1e-9 {
		stressPct = (spec.MinCutFloorGbps / bestCut) * 100.0
	}
	ringPct := max(0, min(100, int(math.Round(stressPct))))

	verdict := "CERTIFIED_GLOBAL_MINCUT_FLOOR_RESILIENT"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf("Stoer-Wagner + Karger-Stein global min-cut certified: lambda(G)=%.1f Gbps >= %.1f Gbps floor (stress=%.1f%%), Karger hit rate=%.1f%% (%d/%d), cut=|%d vs %d|.",
		bestCut, spec.MinCutFloorGbps, stressPct, hitRatePct, kargerHits, trials, len(partA), len(partB))

	if !cutPartitionOK || !floorOK {
		verdict = "VIOLATED_GLOBAL_MINCUT_BELOW_SLA_FLOOR"
		gateSafe = false
		score = 21
		ringPct = 100
		diag = fmt.Sprintf("Global min-cut SLA floor breach: lambda(G)=%.1f Gbps < %.1f Gbps floor (cut edges=%v), Karger best=%.1f Gbps.",
			bestCut, spec.MinCutFloorGbps, cutEdges, kargerBest)
	} else if stressPct >= 86.0 || !stoerKargerOK {
		verdict = "WARN_GLOBAL_MINCUT_NEAR_SLA_FLOOR"
		gateSafe = true
		score = 84
		diag = fmt.Sprintf("Global min-cut near SLA floor warning: lambda(G)=%.1f Gbps vs %.1f Gbps floor (stress=%.1f%%), Karger hit rate=%.1f%%.",
			bestCut, spec.MinCutFloorGbps, stressPct, hitRatePct)
	}

	name := spec.MeshName
	if name == "" {
		name = "stoer-karger-backbone"
	}
	preset := spec.Preset
	if preset == "" {
		preset = "custom"
	}

	canon := fmt.Sprintf("kargermincut|%s|%s|%d|%d|%.4f|%.4f|%d|%d|%s",
		name, preset, n, len(spec.Links), bestCut, kargerBest, kargerHits, trials, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &KargerMinCutReport{
		ProofID:                 "kmc_" + digest[:12],
		MeshName:                name,
		Preset:                  preset,
		POPsCount:               n,
		LinksCount:              len(spec.Links),
		StoerWagnerPhasesRun:    phases,
		KargerTrialsRun:         trials,
		KargerOptimalHitsCount:  kargerHits,
		GlobalMinCutGbps:        bestCut,
		KargerBestCutGbps:       kargerBest,
		MinVertexDegreeGbps:     minDeg,
		MinCutFloorGbps:         spec.MinCutFloorGbps,
		KargerOptimalHitRatePct: hitRatePct,
		CutStressUtilizationPct: stressPct,
		ClampedCutStressRingPct: ringPct,
		PartitionSetA:           partA,
		PartitionSetB:           partB,
		CutEdgesWitness:         cutEdges,
		CutPartitionVerified:    cutPartitionOK,
		StoerKargerAgreementOK:  stoerKargerOK,
		FloorResilienceVerified: floorOK,
		AssuranceScorePct:       score,
		Diagnostic:              diag,
		POPItems:                popItems,
		Verdict:                 verdict,
		GateMinCutSafe:          gateSafe,
		ProofDigestSHA256:       digest,
	}, nil
}
