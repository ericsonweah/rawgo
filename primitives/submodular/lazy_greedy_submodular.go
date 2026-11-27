package submodular

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// Verdict constants for Monotone Submodular Polymatroid & Nemhauser (1 - 1/e) Sensor Placement.
const (
	VerdictCertifiedSubmodularCovered = "CERTIFIED_SUBMODULAR_LAZY_GREEDY_COVERED"
	VerdictWarnBudgetDiminishing      = "WARN_BUDGET_TIGHT_DIMINISHING_RETURNS"
	VerdictInsufficientBlindSpots     = "INSUFFICIENT_OBSERVABILITY_BLIND_SPOTS"
)

// ProbeCandidate defines one candidate eBPF/OpenTelemetry probe tap point over M failure modes.
type ProbeCandidate struct {
	SensorName     string    `json:"sensor_name"`
	CPUOverheadPct float64   `json:"cpu_overhead_pct"`
	DetectionProbs []float64 `json:"detection_probs"` // p_{v, m} in [0, 1] for each failure mode m
}

// SubmodularSpec configures a cardinality-constrained monotone submodular sensor placement problem.
type SubmodularSpec struct {
	MeshTopologyName string           `json:"mesh_topology_name"`
	Preset           string           `json:"preset"`
	MaxProbesBudgetK int              `json:"max_probes_budget_k"`
	FailureModes     []string         `json:"failure_modes"`
	ModeWeights      []float64        `json:"mode_weights"`
	Candidates       []ProbeCandidate `json:"candidates"`
}

// SelectedProbeStep records one Minoux lazy-greedy sensor selection and its marginal gain.
type SelectedProbeStep struct {
	Rank               int     `json:"rank"`
	SensorName         string  `json:"sensor_name"`
	MarginalGainPct    float64 `json:"marginal_gain_pct"`
	CumulativeCoverPct float64 `json:"cumulative_cover_pct"`
	CPUOverheadPct     float64 `json:"cpu_overhead_pct"`
}

// SubmodularReport captures lazy-greedy sensor placement, online Leskovec bound, curvature, and exact OPT ratio.
type SubmodularReport struct {
	PlacementID               string              `json:"placement_id"`
	MeshTopologyName          string              `json:"mesh_topology_name"`
	Preset                    string              `json:"preset"`
	CandidatesCount           int                 `json:"candidates_count"`
	FailureModesCount         int                 `json:"failure_modes_count"`
	BudgetK                   int                 `json:"budget_k"`
	AchievedCoveragePct       float64             `json:"achieved_coverage_pct"`
	ExactOptimalCoveragePct   float64             `json:"exact_optimal_coverage_pct"`
	OnlineLeskovecUpperPct    float64             `json:"online_leskovec_upper_pct"`
	AchievedApproxRatio       float64             `json:"achieved_approx_ratio"`
	NemhauserGuaranteeBound   float64             `json:"nemhauser_guarantee_bound"`
	TotalCurvatureC           float64             `json:"total_curvature_c"`
	OracleEvaluationsUsed     int                 `json:"oracle_evaluations_used"`
	LazyEvaluationsSkipped    int                 `json:"lazy_evaluations_skipped"`
	TotalCPUOverheadPct       float64             `json:"total_cpu_overhead_pct"`
	SubmodularityVerified     bool                `json:"submodularity_verified"`
	NemhauserBoundSatisfied   bool                `json:"nemhauser_bound_satisfied"`
	CoverageScorePct          int                 `json:"coverage_score_pct"`
	Diagnostic                string              `json:"diagnostic"`
	SelectedProbes            []SelectedProbeStep `json:"selected_probes"`
	UncoveredCriticalModes    []string            `json:"uncovered_critical_modes"`
	Verdict                   string              `json:"verdict"`
	GateHealthy               bool                `json:"gate_healthy"`
	ProofDigestSHA256         string              `json:"proof_digest_sha256"`
}

// PresetSubmodularSpec returns deterministic 8-candidate, 8-failure-mode observability placement regimes.
func PresetSubmodularSpec(preset, meshName string) SubmodularSpec {
	name := strings.TrimSpace(meshName)
	if name == "" {
		name = "ebpf-otel-submodular-mesh-v34"
	}
	modes := []string{
		"tls-handshake-stall", "jwt-replay-skew", "db-pool-starvation", "payment-idempotency-race",
		"redis-eviction-storm", "webhook-retry-loop", "grpc-head-of-line", "wal-fsync-tail-spike",
	}
	weights := []float64{14.0, 12.0, 16.0, 15.0, 11.0, 10.0, 11.0, 11.0} // sum = 100.0
	cands := []ProbeCandidate{
		{SensorName: "edge-ingress-tap", CPUOverheadPct: 0.8, DetectionProbs: []float64{0.92, 0.75, 0.20, 0.15, 0.10, 0.65, 0.78, 0.05}},
		{SensorName: "auth-gateway-probe", CPUOverheadPct: 0.6, DetectionProbs: []float64{0.55, 0.94, 0.18, 0.22, 0.45, 0.20, 0.35, 0.05}},
		{SensorName: "sql-tx-interceptor", CPUOverheadPct: 0.9, DetectionProbs: []float64{0.10, 0.12, 0.95, 0.72, 0.25, 0.15, 0.20, 0.88}},
		{SensorName: "ledger-rpc-span", CPUOverheadPct: 0.7, DetectionProbs: []float64{0.12, 0.25, 0.62, 0.94, 0.18, 0.35, 0.55, 0.42}},
		{SensorName: "cache-ring-monitor", CPUOverheadPct: 0.5, DetectionProbs: []float64{0.08, 0.48, 0.35, 0.20, 0.93, 0.28, 0.30, 0.15}},
		{SensorName: "webhook-egress-tap", CPUOverheadPct: 0.6, DetectionProbs: []float64{0.35, 0.15, 0.12, 0.30, 0.20, 0.94, 0.48, 0.10}},
		{SensorName: "mesh-envoy-filter", CPUOverheadPct: 0.8, DetectionProbs: []float64{0.70, 0.52, 0.28, 0.35, 0.30, 0.60, 0.88, 0.12}},
		{SensorName: "nvme-io-ring-probe", CPUOverheadPct: 0.5, DetectionProbs: []float64{0.05, 0.05, 0.68, 0.25, 0.32, 0.08, 0.10, 0.95}},
	}

	p := strings.TrimSpace(preset)
	switch p {
	case "tight_probe_budget_diminishing_returns":
		// Tight k=2 probe budget achieves ~76% coverage in [68%, 90%) while satisfying Nemhauser (1 - 1/e)!
		return SubmodularSpec{
			MeshTopologyName: name,
			Preset:           p,
			MaxProbesBudgetK: 2,
			FailureModes:     modes,
			ModeWeights:      weights,
			Candidates:       cands,
		}
	case "starved_budget_critical_blind_spots":
		// Starved k=1 probe budget reaches only ~47% < 68%, leaving multiple critical failure modes uncovered!
		return SubmodularSpec{
			MeshTopologyName: name,
			Preset:           p,
			MaxProbesBudgetK: 1,
			FailureModes:     modes,
			ModeWeights:      weights,
			Candidates:       cands,
		}
	default:
		// Budget k=4 probes via Minoux lazy-greedy achieves > 92% coverage across all 8 failure modes!
		return SubmodularSpec{
			MeshTopologyName: name,
			Preset:           "certified_lazy_greedy_high_coverage",
			MaxProbesBudgetK: 4,
			FailureModes:     modes,
			ModeWeights:      weights,
			Candidates:       cands,
		}
	}
}

// OptimizeSubmodularPlacement runs Minoux Accelerated Lazy-Greedy maximization, computes the online
// Leskovec dual upper bound and total curvature c, and verifies exact brute-force OPT when |V| <= 12.
func OptimizeSubmodularPlacement(spec SubmodularSpec) (*SubmodularReport, error) {
	n := len(spec.Candidates)
	m := len(spec.FailureModes)
	if n < 2 || n > 12 || m < 2 || len(spec.ModeWeights) != m {
		return nil, errors.New("submodular: require 2..12 Candidates and matching FailureModes/ModeWeights")
	}
	kBudget := spec.MaxProbesBudgetK
	if kBudget < 1 {
		kBudget = 1
	}
	if kBudget > n {
		kBudget = n
	}

	wSum := 0.0
	for _, w := range spec.ModeWeights {
		if w <= 0 {
			return nil, errors.New("submodular: ModeWeights must be > 0")
		}
		wSum += w
	}
	normW := make([]float64, m)
	for j, w := range spec.ModeWeights {
		normW[j] = 100.0 * w / wSum
	}
	for _, c := range spec.Candidates {
		if len(c.DetectionProbs) != m {
			return nil, fmt.Errorf("submodular: candidate %q DetectionProbs length mismatch", c.SensorName)
		}
	}

	oracleEvals := 0
	evalMask := func(mask int) float64 {
		oracleEvals++
		total := 0.0
		for j := 0; j < m; j++ {
			miss := 1.0
			for i := 0; i < n; i++ {
				if ((mask >> i) & 1) == 1 {
					p := clampProb(spec.Candidates[i].DetectionProbs[j])
					miss *= (1.0 - p)
				}
			}
			total += normW[j] * (1.0 - miss)
		}
		return total
	}

	// Minoux Accelerated Lazy-Greedy:
	type pqItem struct {
		idx   int
		ub    float64
		round int
	}
	pq := make([]pqItem, n)
	singletonGain := make([]float64, n)
	for i := 0; i < n; i++ {
		g := evalMask(1 << i)
		singletonGain[i] = g
		pq[i] = pqItem{idx: i, ub: g, round: 0}
	}

	selectedMask := 0
	curVal := 0.0
	lazySkips := 0
	steps := make([]SelectedProbeStep, 0, kBudget)
	totalCPU := 0.0

	for r := 1; r <= kBudget; r++ {
		for {
			sort.SliceStable(pq, func(i, j int) bool {
				if math.Abs(pq[i].ub-pq[j].ub) > 1e-12 {
					return pq[i].ub > pq[j].ub
				}
				return pq[i].idx < pq[j].idx
			})
			top := &pq[0]
			if top.round == r {
				// Guaranteed maximal marginal gain without evaluating remaining len(pq)-1 items!
				lazySkips += len(pq) - 1
				selectedMask |= (1 << top.idx)
				curVal += top.ub
				totalCPU += spec.Candidates[top.idx].CPUOverheadPct
				steps = append(steps, SelectedProbeStep{
					Rank:               r,
					SensorName:         spec.Candidates[top.idx].SensorName,
					MarginalGainPct:    top.ub,
					CumulativeCoverPct: curVal,
					CPUOverheadPct:     spec.Candidates[top.idx].CPUOverheadPct,
				})
				pq = pq[1:]
				break
			}
			newVal := evalMask(selectedMask | (1 << top.idx))
			top.ub = newVal - curVal
			top.round = r
			if len(pq) == 1 || top.ub >= pq[1].ub-1e-12 {
				lazySkips += len(pq) - 1
				selectedMask |= (1 << top.idx)
				curVal = newVal
				totalCPU += spec.Candidates[top.idx].CPUOverheadPct
				steps = append(steps, SelectedProbeStep{
					Rank:               r,
					SensorName:         spec.Candidates[top.idx].SensorName,
					MarginalGainPct:    top.ub,
					CumulativeCoverPct: curVal,
					CPUOverheadPct:     spec.Candidates[top.idx].CPUOverheadPct,
				})
				pq = pq[1:]
				break
			}
		}
	}
	evalsUsedByGreedy := oracleEvals

	// Online Leskovec data-dependent upper bound: f(S) + sum of top k marginal gains from V \ S:
	remGains := make([]float64, 0, n)
	for i := 0; i < n; i++ {
		if ((selectedMask >> i) & 1) == 0 {
			remGains = append(remGains, evalMask(selectedMask|(1<<i))-curVal)
		}
	}
	sort.Sort(sort.Reverse(sort.Float64Slice(remGains)))
	leskovecUB := curVal
	for i := 0; i < kBudget && i < len(remGains); i++ {
		if remGains[i] > 0 {
			leskovecUB += remGains[i]
		}
	}
	leskovecUB = math.Min(100.0, leskovecUB)

	// Total curvature c = 1 - min_i { Delta(i | V \ {i}) / Delta(i | empty) }:
	fullMask := (1 << n) - 1
	fullVal := evalMask(fullMask)
	minRatio := 1.0
	for i := 0; i < n; i++ {
		if singletonGain[i] > 1e-9 {
			margFull := fullVal - evalMask(fullMask & ^(1<<i))
			if r := margFull / singletonGain[i]; r < minRatio {
				minRatio = r
			}
		}
	}
	curvature := clampProb(1.0 - minRatio)

	// Exact brute-force OPT over all subsets of size <= kBudget + diminishing-returns audit:
	optVal := 0.0
	submodOK := true
	totalSubsets := 1 << n
	valsByMask := make([]float64, totalSubsets)
	for mask := 0; mask < totalSubsets; mask++ {
		// Direct fast evaluation without inflating greedy oracle counter:
		total := 0.0
		bits := 0
		for i := 0; i < n; i++ {
			if ((mask >> i) & 1) == 1 {
				bits++
			}
		}
		for j := 0; j < m; j++ {
			miss := 1.0
			for i := 0; i < n; i++ {
				if ((mask >> i) & 1) == 1 {
					miss *= (1.0 - clampProb(spec.Candidates[i].DetectionProbs[j]))
				}
			}
			total += normW[j] * (1.0 - miss)
		}
		valsByMask[mask] = total
		if bits <= kBudget && total > optVal {
			optVal = total
		}
	}
	// Check diminishing returns on adjacent pairs A subset B = A U {u} with element e not in B:
	for aMask := 0; aMask < totalSubsets; aMask++ {
		for u := 0; u < n; u++ {
			if ((aMask >> u) & 1) == 1 {
				continue
			}
			bMask := aMask | (1 << u)
			for e := 0; e < n; e++ {
				if ((bMask >> e) & 1) == 1 {
					continue
				}
				gainA := valsByMask[aMask|(1<<e)] - valsByMask[aMask]
				gainB := valsByMask[bMask|(1<<e)] - valsByMask[bMask]
				if gainA+1e-9 < gainB {
					submodOK = false
				}
			}
		}
	}

	nemhauserBound := 1.0 - math.Pow(1.0-1.0/float64(kBudget), float64(kBudget)) // >= 1 - 1/e
	approxRatio := 1.0
	if optVal > 1e-9 {
		approxRatio = curVal / optVal
	}
	nemhauserOK := approxRatio+1e-9 >= (1.0 - 1.0/math.E)

	// Identify failure modes whose detection probability under selectedMask is < 0.60:
	uncovered := make([]string, 0)
	for j := 0; j < m; j++ {
		miss := 1.0
		for i := 0; i < n; i++ {
			if ((selectedMask >> i) & 1) == 1 {
				miss *= (1.0 - clampProb(spec.Candidates[i].DetectionProbs[j]))
			}
		}
		if (1.0 - miss) < 0.60 {
			uncovered = append(uncovered, spec.FailureModes[j])
		}
	}

	var verdict, diag string
	var gateHealthy bool
	var score int

	if curVal < 68.0 || !submodOK || !nemhauserOK {
		verdict = VerdictInsufficientBlindSpots
		gateHealthy = false
		score = 0
		diag = fmt.Sprintf("Observability placement REJECTED: k=%d probe(s) cover only %.1f%% < 68%% (%d blind failure modes: %s).",
			kBudget, curVal, len(uncovered), strings.Join(uncovered, ", "))
	} else if curVal < 88.0 || len(uncovered) > 0 {
		verdict = VerdictWarnBudgetDiminishing
		gateHealthy = true
		score = 74
		diag = fmt.Sprintf("Lazy-greedy k=%d placement achieved %.1f%% coverage (%.3f of OPT=%.1f%% >= 1-1/e, %d lazy skips), but %d mode(s) remain <60%%.",
			kBudget, curVal, approxRatio, optVal, lazySkips, len(uncovered))
	} else {
		verdict = VerdictCertifiedSubmodularCovered
		gateHealthy = true
		score = 98
		diag = fmt.Sprintf("Certified submodular k=%d sensor placement: %.1f%% coverage (ratio=%.4f vs OPT=%.1f%%, Leskovec UB=%.1f%%, %d lazy skips).",
			kBudget, curVal, approxRatio, optVal, leskovecUB, lazySkips)
	}

	tName := strings.TrimSpace(spec.MeshTopologyName)
	if tName == "" {
		tName = "ebpf-otel-submodular-mesh-v34"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}
	digest := computeSubmodDigest(tName, preset, verdict, kBudget, curVal, optVal, steps)

	return &SubmodularReport{
		PlacementID:             "sm_" + digest[:12],
		MeshTopologyName:        tName,
		Preset:                  preset,
		CandidatesCount:         n,
		FailureModesCount:       m,
		BudgetK:                 kBudget,
		AchievedCoveragePct:     curVal,
		ExactOptimalCoveragePct: optVal,
		OnlineLeskovecUpperPct:  leskovecUB,
		AchievedApproxRatio:     approxRatio,
		NemhauserGuaranteeBound: nemhauserBound,
		TotalCurvatureC:         curvature,
		OracleEvaluationsUsed:   evalsUsedByGreedy,
		LazyEvaluationsSkipped:  lazySkips,
		TotalCPUOverheadPct:     totalCPU,
		SubmodularityVerified:   submodOK,
		NemhauserBoundSatisfied: nemhauserOK,
		CoverageScorePct:        score,
		Diagnostic:              diag,
		SelectedProbes:          steps,
		UncoveredCriticalModes:  uncovered,
		Verdict:                 verdict,
		GateHealthy:             gateHealthy,
		ProofDigestSHA256:       digest,
	}, nil
}

func clampProb(p float64) float64 {
	if p < 0 {
		return 0
	}
	if p > 1 {
		return 1
	}
	return p
}

func computeSubmodDigest(name, preset, verdict string, k int, cov, opt float64, steps []SelectedProbeStep) string {
	parts := make([]string, 0, len(steps)+2)
	parts = append(parts, fmt.Sprintf("name=%s|preset=%s|verdict=%s|k=%d|cov=%.6f|opt=%.6f", name, preset, verdict, k, cov, opt))
	for _, st := range steps {
		parts = append(parts, fmt.Sprintf("%d:%s:%.6f", st.Rank, st.SensorName, st.MarginalGainPct))
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(sum[:])
}
