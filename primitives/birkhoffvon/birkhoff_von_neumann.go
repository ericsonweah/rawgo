// Package birkhoffvon implements Garrett Birkhoff's (1946) & John von Neumann's (1953)
// Exact Doubly-Stochastic Permutation Decomposition Theorem (with von Neumann Slack
// Augmentation and Hall Bipartite Matching Peeling) for conflict-free CLOS/crossbar scheduling.
package birkhoffvon

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// BirkhoffSwitchSpec configures an n x n crossbar packet-switch decomposition.
type BirkhoffSwitchSpec struct {
	SwitchName       string      `json:"switch_name"`
	Preset           string      `json:"preset"`
	PortNames        []string    `json:"port_names"`
	PortLineRateGbps float64     `json:"port_line_rate_gbps"`
	FrameDurationUS  float64     `json:"frame_duration_us"`
	ReconfigGuardUS  float64     `json:"reconfig_guard_us"`
	TrafficGbps      [][]float64 `json:"traffic_gbps"`
}

// PermutationSlotItem represents one conflict-free crossbar matching P_k and its time-share alpha_k.
type PermutationSlotItem struct {
	SlotIndex       int     `json:"slot_index"`
	WeightAlpha     float64 `json:"weight_alpha"`
	DurationUS      float64 `json:"duration_us"`
	PortMapping     []int   `json:"port_mapping"`
	MappingSummary  string  `json:"mapping_summary"`
}

// BirkhoffSwitchReport contains the exact convex combination sum_k alpha_k P_k = S and guard-band capacity analysis.
type BirkhoffSwitchReport struct {
	ProofID                    string                `json:"proof_id"`
	SwitchName                 string                `json:"switch_name"`
	Preset                     string                `json:"preset"`
	PortsCount                 int                   `json:"ports_count"`
	PermutationsCount          int                   `json:"permutations_count"`
	MarcusReeUpperBound        int                   `json:"marcus_ree_upper_bound"`
	PortLineRateGbps           float64               `json:"port_line_rate_gbps"`
	PeakPortDemandGbps         float64               `json:"peak_port_demand_gbps"`
	RawPortUtilizationPct      float64               `json:"raw_port_utilization_pct"`
	ReconfigGuardOverheadPct   float64               `json:"reconfig_guard_overhead_pct"`
	EffectiveFrameLoadPct      float64               `json:"effective_frame_load_pct"`
	ClampedFrameRingPct        int                   `json:"clamped_frame_ring_pct"`
	DecompositionErrorLInf     float64               `json:"decomposition_error_linf"`
	DoublyStochasticVerified   bool                  `json:"doubly_stochastic_verified"`
	MarcusReeBoundVerified     bool                  `json:"marcus_ree_bound_verified"`
	ConflictFreeExactVerified  bool                  `json:"conflict_free_exact_verified"`
	AssuranceScorePct          int                   `json:"assurance_score_pct"`
	Diagnostic                 string                `json:"diagnostic"`
	DoublyStochasticRows       []string              `json:"doubly_stochastic_rows"`
	PermutationSlots           []PermutationSlotItem `json:"permutation_slots"`
	Verdict                    string                `json:"verdict"`
	GateConflictFree           bool                  `json:"gate_conflict_free"`
	ProofDigestSHA256          string                `json:"proof_digest_sha256"`
}

// PresetBirkhoffSwitchSpec returns one of three canonical 4x4 100-Gbps crossbar traffic matrices.
func PresetBirkhoffSwitchSpec(preset, switchName string) BirkhoffSwitchSpec {
	name := strings.TrimSpace(switchName)
	if name == "" {
		name = "birkhoff-clos-crossbar-v40"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_birkhoff_clos_schedule_exact"
	}
	ports := []string{"tor0", "tor1", "tor2", "tor3"}

	switch p {
	case "dense_fragmented_reconfig_guard_warn":
		// Fragmented 4x4 demand (peak port = 81 Gbps) with 2.0us optical guard time across ~7-8 matchings (~14-16% guard overhead)
		// pushes EffectiveFrameLoadPct = 81 / (100 - guard) into ~94..97% of frame capacity!
		return BirkhoffSwitchSpec{
			SwitchName:       name,
			Preset:           p,
			PortNames:        ports,
			PortLineRateGbps: 100.0,
			FrameDurationUS:  100.0,
			ReconfigGuardUS:  1.9,
			TrafficGbps: [][]float64{
				{31.0, 22.0, 17.0, 11.0},
				{14.0, 29.0, 21.0, 16.0},
				{19.0, 13.0, 28.0, 18.0},
				{17.0, 15.0, 13.0, 34.0},
			},
		}
	case "oversubscribed_incast_port_breach":
		// 4-to-1 storage incast onto egress port tor0 (44 + 36 + 32 + 22 = 134 Gbps > 100 Gbps line rate)!
		return BirkhoffSwitchSpec{
			SwitchName:       name,
			Preset:           p,
			PortNames:        ports,
			PortLineRateGbps: 100.0,
			FrameDurationUS:  100.0,
			ReconfigGuardUS:  1.5,
			TrafficGbps: [][]float64{
				{44.0, 12.0, 10.0, 8.0},
				{36.0, 20.0, 12.0, 10.0},
				{32.0, 14.0, 22.0, 10.0},
				{22.0, 12.0, 14.0, 26.0},
			},
		}
	default:
		// Structured elephant + mice flows (peak port = 74 Gbps, 1.2us guard time):
		// Decomposes into <= 6 conflict-free matchings with ~79.7% effective frame load!
		return BirkhoffSwitchSpec{
			SwitchName:       name,
			Preset:           "certified_birkhoff_clos_schedule_exact",
			PortNames:        ports,
			PortLineRateGbps: 100.0,
			FrameDurationUS:  100.0,
			ReconfigGuardUS:  1.2,
			TrafficGbps: [][]float64{
				{42.0, 18.0, 14.0, 0.0},
				{14.0, 44.0, 0.0, 16.0},
				{18.0, 0.0, 40.0, 16.0},
				{0.0, 12.0, 20.0, 42.0},
			},
		}
	}
}

// DecomposeBirkhoffSwitch executes von Neumann doubly-stochastic completion and Birkhoff bipartite matching peeling.
func DecomposeBirkhoffSwitch(spec BirkhoffSwitchSpec) (*BirkhoffSwitchReport, error) {
	n := len(spec.PortNames)
	if n < 2 || n > 16 || len(spec.TrafficGbps) != n {
		return nil, errors.New("birkhoffvon: requires 2..16 ports and matching traffic_gbps matrix")
	}
	if spec.PortLineRateGbps <= 0 || spec.FrameDurationUS <= 0 || spec.ReconfigGuardUS < 0 {
		return nil, errors.New("birkhoffvon: invalid line rate, frame duration, or guard time")
	}

	rowSum := make([]float64, n)
	colSum := make([]float64, n)
	for i := 0; i < n; i++ {
		if len(spec.TrafficGbps[i]) != n {
			return nil, errors.New("birkhoffvon: non-square traffic_gbps row")
		}
		for j := 0; j < n; j++ {
			v := spec.TrafficGbps[i][j]
			if v < 0 {
				return nil, errors.New("birkhoffvon: negative traffic entry")
			}
			rowSum[i] += v
			colSum[j] += v
		}
	}

	peakPortGbps := 0.0
	for i := 0; i < n; i++ {
		if rowSum[i] > peakPortGbps {
			peakPortGbps = rowSum[i]
		}
		if colSum[i] > peakPortGbps {
			peakPortGbps = colSum[i]
		}
	}

	// Normalize by max(PortLineRateGbps, peakPortGbps) so M is substochastic (row_i <= 1, col_j <= 1),
	// then apply exact von Neumann (1953) rank-1 slack completion S_{ij} = M_{ij} + (1-r_i)(1-c_j)/Delta!
	normCap := math.Max(spec.PortLineRateGbps, peakPortGbps)
	S := make([][]float64, n)
	rSub := make([]float64, n)
	cSub := make([]float64, n)
	for i := 0; i < n; i++ {
		S[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			mij := spec.TrafficGbps[i][j] / normCap
			S[i][j] = mij
			rSub[i] += mij
			cSub[j] += mij
		}
	}
	delta := 0.0
	for i := 0; i < n; i++ {
		delta += (1.0 - rSub[i])
	}
	if delta > 1e-13 {
		for i := 0; i < n; i++ {
			for j := 0; j < n; j++ {
				S[i][j] += ((1.0 - rSub[i]) * (1.0 - cSub[j])) / delta
			}
		}
	}

	dsOK := true
	dsRows := make([]string, n)
	R := make([][]float64, n)
	for i := 0; i < n; i++ {
		R[i] = make([]float64, n)
		copy(R[i], S[i])
		var rs, cs float64
		parts := make([]string, n)
		for j := 0; j < n; j++ {
			rs += S[i][j]
			cs += S[j][i]
			parts[j] = fmt.Sprintf("%.3f", S[i][j])
		}
		if math.Abs(rs-1.0) > 1e-10 || math.Abs(cs-1.0) > 1e-10 {
			dsOK = false
		}
		dsRows[i] = fmt.Sprintf("%s: [%s]", spec.PortNames[i], strings.Join(parts, ", "))
	}

	// Birkhoff-von Neumann peeling loop via Hall perfect bipartite matching on positive support
	marcusReeBound := (n-1)*(n-1) + 1
	var slots []PermutationSlotItem
	remWeight := 1.0

	for step := 1; step <= n*n+4 && remWeight > 1e-11; step++ {
		match, ok := findSupportPerfectMatching(R, 1e-11)
		if !ok {
			match, ok = findSupportPerfectMatching(R, 1e-14)
		}
		if !ok {
			break
		}
		alpha := math.Inf(1)
		for i := 0; i < n; i++ {
			if R[i][match[i]] < alpha {
				alpha = R[i][match[i]]
			}
		}
		if alpha <= 1e-13 {
			break
		}
		mapParts := make([]string, n)
		permCopy := make([]int, n)
		for i := 0; i < n; i++ {
			j := match[i]
			permCopy[i] = j
			R[i][j] -= alpha
			if R[i][j] < 1e-13 {
				R[i][j] = 0.0
			}
			mapParts[i] = fmt.Sprintf("%s->%s", spec.PortNames[i], spec.PortNames[j])
		}
		remWeight -= alpha
		slots = append(slots, PermutationSlotItem{
			SlotIndex:      len(slots) + 1,
			WeightAlpha:    alpha,
			PortMapping:    permCopy,
			MappingSummary: strings.Join(mapParts, ", "),
		})
	}

	// Reconstruct sum_k alpha_k P_k and measure L_inf exactness
	recon := make([][]float64, n)
	for i := 0; i < n; i++ {
		recon[i] = make([]float64, n)
	}
	for _, sl := range slots {
		for i, j := range sl.PortMapping {
			recon[i][j] += sl.WeightAlpha
		}
	}
	errLInf := 0.0
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			if d := math.Abs(S[i][j] - recon[i][j]); d > errLInf {
				errLInf = d
			}
		}
	}

	K := len(slots)
	guardTotalUS := float64(K) * spec.ReconfigGuardUS
	guardPct := (guardTotalUS / spec.FrameDurationUS) * 100.0
	usableUS := math.Max(0.0, spec.FrameDurationUS-guardTotalUS)
	for idx := range slots {
		slots[idx].DurationUS = slots[idx].WeightAlpha * usableUS
	}

	rawUtilPct := (peakPortGbps / spec.PortLineRateGbps) * 100.0
	effLoadPct := 999.0
	if usableUS > 1e-6 {
		effLoadPct = (rawUtilPct / (usableUS / spec.FrameDurationUS))
	}
	ringPct := int(math.Round(math.Max(0, math.Min(100, effLoadPct))))

	mrOK := K <= marcusReeBound
	exactOK := dsOK && errLInf <= 1e-9

	verdict := "CERTIFIED_BIRKHOFF_CONFLICT_FREE_EXACT"
	gateOK := true
	score := 98
	diag := fmt.Sprintf("Certified Birkhoff-von Neumann schedule (%d/%d matchings, L_inf=%.2e): peak=%.1f/%.0f Gbps, guard=%.1f%%, frame load=%.1f%%.",
		K, marcusReeBound, errLInf, peakPortGbps, spec.PortLineRateGbps, guardPct, effLoadPct)

	if peakPortGbps > spec.PortLineRateGbps+1e-9 || effLoadPct > 100.0 || !exactOK || !mrOK {
		verdict = "VIOLATED_PORT_OVERSUBSCRIPTION_CAPACITY_BREACH"
		gateOK = false
		score = 19
		diag = fmt.Sprintf("Crossbar capacity breach: peak port=%.1f/%.0f Gbps (%.1f%%), effective frame load=%.1f%% with %d guard slots.",
			peakPortGbps, spec.PortLineRateGbps, rawUtilPct, effLoadPct, K)
	} else if effLoadPct >= 88.0 || guardPct >= 12.0 {
		verdict = "WARN_RECONFIG_GUARD_OVERHEAD_NEAR_CAP"
		gateOK = true
		score = 84
		diag = fmt.Sprintf("Dense %d-slot Birkhoff schedule consumes %.1f%% optical guard time, pushing effective frame load to %.1f%%.",
			K, guardPct, effLoadPct)
	}

	canon := fmt.Sprintf("birkhoffvon:v1|sw=%s|preset=%s|k=%d|pk=%.3f|eff=%.4f|err=%.2e|verdict=%s",
		spec.SwitchName, spec.Preset, K, peakPortGbps, effLoadPct, errLInf, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &BirkhoffSwitchReport{
		ProofID:                   "bvn_" + digest[:12],
		SwitchName:                spec.SwitchName,
		Preset:                    spec.Preset,
		PortsCount:                n,
		PermutationsCount:         K,
		MarcusReeUpperBound:       marcusReeBound,
		PortLineRateGbps:          spec.PortLineRateGbps,
		PeakPortDemandGbps:        peakPortGbps,
		RawPortUtilizationPct:     rawUtilPct,
		ReconfigGuardOverheadPct:  guardPct,
		EffectiveFrameLoadPct:     effLoadPct,
		ClampedFrameRingPct:       ringPct,
		DecompositionErrorLInf:    errLInf,
		DoublyStochasticVerified:  dsOK,
		MarcusReeBoundVerified:    mrOK,
		ConflictFreeExactVerified: exactOK,
		AssuranceScorePct:         score,
		Diagnostic:                diag,
		DoublyStochasticRows:      dsRows,
		PermutationSlots:          slots,
		Verdict:                   verdict,
		GateConflictFree:          gateOK,
		ProofDigestSHA256:         digest,
	}, nil
}

func findSupportPerfectMatching(R [][]float64, tol float64) ([]int, bool) {
	n := len(R)
	matchR := make([]int, n)
	for j := 0; j < n; j++ {
		matchR[j] = -1
	}
	var dfs func(u int, seen []bool) bool
	dfs = func(u int, seen []bool) bool {
		// Prefer larger residual weights first for fewer peeling steps
		order := make([]int, n)
		for j := 0; j < n; j++ {
			order[j] = j
		}
		for a := 0; a < n; a++ {
			for b := a + 1; b < n; b++ {
				if R[u][order[b]] > R[u][order[a]] {
					order[a], order[b] = order[b], order[a]
				}
			}
		}
		for _, v := range order {
			if R[u][v] <= tol || seen[v] {
				continue
			}
			seen[v] = true
			if matchR[v] < 0 || dfs(matchR[v], seen) {
				matchR[v] = u
				return true
			}
		}
		return false
	}
	for u := 0; u < n; u++ {
		seen := make([]bool, n)
		if !dfs(u, seen) {
			return nil, false
		}
	}
	matchL := make([]int, n)
	for v, u := range matchR {
		matchL[u] = v
	}
	return matchL, true
}
