// Package driftpenalty implements Neely's Stochastic Network Optimization
// Lyapunov Drift-Plus-Penalty controller over coupled actual backlog queues Q_i(t)
// and virtual inequality-constraint debt queues Z_k(t), certifying [O(1/V), O(V)]
// utility-delay tradeoff bounds and mean-rate queue stability.
package driftpenalty

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// QueueSpec defines one physical ingress/compute backlog queue Q_i(t).
type QueueSpec struct {
	Name        string  `json:"name"`
	InitialLoad float64 `json:"initial_load"`
}

// VirtualQueueSpec defines one long-term time-average inequality constraint E[C_k] <= BudgetCap
// enforced via virtual debt queue Z_k(t+1) = max(Z_k(t) - BudgetCap, 0) + C_k(alpha(t)).
type VirtualQueueSpec struct {
	Name      string  `json:"name"`
	BudgetCap float64 `json:"budget_cap"`
	WeightEta float64 `json:"weight_eta"`
}

// BurstScenario defines one exogenous arrival vector A(omega) with stationary probability Prob.
type BurstScenario struct {
	Name     string    `json:"name"`
	Prob     float64   `json:"prob"`
	Arrivals []float64 `json:"arrivals"`
}

// ControlMode defines one server scheduling/frequency control action alpha in A.
type ControlMode struct {
	Name          string    `json:"name"`
	ServiceRates  []float64 `json:"service_rates"`
	PenaltyCost   float64   `json:"penalty_cost"`
	VirtualCosts  []float64 `json:"virtual_costs"`
}

// DriftPenaltySpec configures a Neely Lyapunov Drift-Plus-Penalty evaluation.
type DriftPenaltySpec struct {
	ControllerName   string             `json:"controller_name"`
	Preset           string             `json:"preset"`
	HorizonSlots     int                `json:"horizon_slots"`
	TradeoffParamV   float64            `json:"tradeoff_param_v"`
	BacklogCap       float64            `json:"backlog_cap"`
	Queues           []QueueSpec        `json:"queues"`
	VirtualQueues    []VirtualQueueSpec `json:"virtual_queues"`
	BurstScenarios   []BurstScenario    `json:"burst_scenarios"`
	ControlModes     []ControlMode      `json:"control_modes"`
}

// QueueStabilityAudit summarizes one physical or virtual queue's trajectory.
type QueueStabilityAudit struct {
	QueueName        string  `json:"queue_name"`
	Kind             string  `json:"kind"` // "actual" or "virtual"
	TimeAvgBacklog   float64 `json:"time_avg_backlog"`
	PeakBacklog      float64 `json:"peak_backlog"`
	TerminalDriftRat float64 `json:"terminal_drift_ratio"`
	UtilizationPct   float64 `json:"utilization_pct"`
	ClampedBarPct    int     `json:"clamped_bar_pct"`
	MeanRateStable   bool    `json:"mean_rate_stable"`
}

// ModeUsageItem summarizes empirical selection frequency of each control mode.
type ModeUsageItem struct {
	ModeName     string  `json:"mode_name"`
	SelectionPct float64 `json:"selection_pct"`
	PenaltyCost  float64 `json:"penalty_cost"`
}

// DriftPenaltyReport contains certified Lyapunov drift-plus-penalty metrics and proof digest.
type DriftPenaltyReport struct {
	PlanID                    string                `json:"plan_id"`
	ControllerName            string                `json:"controller_name"`
	Preset                    string                `json:"preset"`
	HorizonSlots              int                   `json:"horizon_slots"`
	QueuesCount               int                   `json:"queues_count"`
	VirtualQueuesCount        int                   `json:"virtual_queues_count"`
	TradeoffParamV            float64               `json:"tradeoff_param_v"`
	SecondMomentConstantB     float64               `json:"second_moment_constant_b"`
	SlaterEpsilonMargin       float64               `json:"slater_epsilon_margin"`
	OracleMinPenalty          float64               `json:"oracle_min_penalty"`
	AchievedAvgPenalty        float64               `json:"achieved_avg_penalty"`
	NeelyPenaltyUpperBound    float64               `json:"neely_penalty_upper_bound"`
	TimeAvgTotalBacklog       float64               `json:"time_avg_total_backlog"`
	TheoreticalBacklogBound   float64               `json:"theoretical_backlog_bound"`
	BacklogCap                float64               `json:"backlog_cap"`
	BacklogUtilizationPct     float64               `json:"backlog_utilization_pct"`
	PenaltyBoundVerified      bool                  `json:"penalty_bound_verified"`
	BacklogBoundVerified      bool                  `json:"backlog_bound_verified"`
	MeanRateStabilityVerified bool                  `json:"mean_rate_stability_verified"`
	VirtualBudgetsSatisfied   bool                  `json:"virtual_budgets_satisfied"`
	StabilityScorePct         int                   `json:"stability_score_pct"`
	Diagnostic                string                `json:"diagnostic"`
	QueueAudits               []QueueStabilityAudit `json:"queue_audits"`
	ModeUsages                []ModeUsageItem       `json:"mode_usages"`
	Verdict                   string                `json:"verdict"`
	GateSafe                  bool                  `json:"gate_safe"`
	ProofDigestSHA256         string                `json:"proof_digest_sha256"`
}

// PresetDriftPenaltySpec returns one of three canonical stochastic host-queue regimes.
func PresetDriftPenaltySpec(preset, controllerName string) DriftPenaltySpec {
	name := strings.TrimSpace(controllerName)
	if name == "" {
		name = "lyapunov-drift-penalty-host-v36"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_slater_lyapunov_v_balanced"
	}

	baseQueues := []QueueSpec{
		{Name: "http_edge_ingress_q", InitialLoad: 6.0},
		{Name: "rpc_worker_dispatch_q", InitialLoad: 4.0},
		{Name: "async_wal_flush_q", InitialLoad: 3.0},
	}
	baseVirtual := []VirtualQueueSpec{
		{Name: "thermal_throttle_debt_z", BudgetCap: 18.0, WeightEta: 1.0},
		{Name: "tail_shed_slo_debt_z", BudgetCap: 4.0, WeightEta: 2.0},
	}
	baseModes := []ControlMode{
		{
			Name:         "eco_pinned_2core",
			ServiceRates: []float64{10.0, 7.0, 6.0},
			PenaltyCost:  24.0,
			VirtualCosts: []float64{6.0, 3.0},
		},
		{
			Name:         "balanced_dvfs_4core",
			ServiceRates: []float64{18.0, 14.0, 11.0},
			PenaltyCost:  46.0,
			VirtualCosts: []float64{13.0, 1.2},
		},
		{
			Name:         "turbo_numa_8core",
			ServiceRates: []float64{28.0, 22.0, 18.0},
			PenaltyCost:  84.0,
			VirtualCosts: []float64{26.0, 0.2},
		},
		{
			Name:         "burst_drain_overclock",
			ServiceRates: []float64{34.0, 27.0, 22.0},
			PenaltyCost:  112.0,
			VirtualCosts: []float64{17.0, 0.5},
		},
	}

	switch p {
	case "high_v_aggressive_cost_backlog_graze":
		return DriftPenaltySpec{
			ControllerName: name,
			Preset:         p,
			HorizonSlots:   800,
			TradeoffParamV: 68.0,
			BacklogCap:     260.0,
			Queues:         baseQueues,
			VirtualQueues:  baseVirtual,
			BurstScenarios: []BurstScenario{
				{Name: "steady_diurnal", Prob: 0.50, Arrivals: []float64{13.0, 10.0, 8.0}},
				{Name: "canary_surge", Prob: 0.35, Arrivals: []float64{20.0, 15.0, 12.0}},
				{Name: "webhook_microburst", Prob: 0.15, Arrivals: []float64{26.0, 19.0, 15.0}},
			},
			ControlModes: baseModes,
		}
	case "super_capacity_arrival_burst_unstable":
		return DriftPenaltySpec{
			ControllerName: name,
			Preset:         p,
			HorizonSlots:   600,
			TradeoffParamV: 25.0,
			BacklogCap:     160.0,
			Queues:         baseQueues,
			VirtualQueues:  baseVirtual,
			BurstScenarios: []BurstScenario{
				{Name: "ddos_ingress_flood", Prob: 0.55, Arrivals: []float64{39.0, 31.0, 25.0}},
				{Name: "retry_storm_wave", Prob: 0.45, Arrivals: []float64{43.0, 34.0, 28.0}},
			},
			ControlModes: baseModes,
		}
	default:
		return DriftPenaltySpec{
			ControllerName: name,
			Preset:         "certified_slater_lyapunov_v_balanced",
			HorizonSlots:   800,
			TradeoffParamV: 22.0,
			BacklogCap:     160.0,
			Queues:         baseQueues,
			VirtualQueues:  baseVirtual,
			BurstScenarios: []BurstScenario{
				{Name: "steady_diurnal", Prob: 0.55, Arrivals: []float64{12.0, 9.0, 7.0}},
				{Name: "canary_surge", Prob: 0.30, Arrivals: []float64{19.0, 14.0, 11.0}},
				{Name: "webhook_microburst", Prob: 0.15, Arrivals: []float64{25.0, 18.0, 14.0}},
			},
			ControlModes: baseModes,
		}
	}
}

// EvaluateDriftPenalty executes Neely's min-drift-plus-penalty online controller
// and verifies [O(1/V), O(V)] performance-backlog bounds and Slater stability.
func EvaluateDriftPenalty(spec DriftPenaltySpec) (*DriftPenaltyReport, error) {
	nQ := len(spec.Queues)
	nZ := len(spec.VirtualQueues)
	nS := len(spec.BurstScenarios)
	nM := len(spec.ControlModes)
	if nQ == 0 || nS == 0 || nM == 0 {
		return nil, errors.New("driftpenalty: queues, burst_scenarios, and control_modes must be non-empty")
	}
	if spec.HorizonSlots < 50 || spec.HorizonSlots > 20000 {
		return nil, errors.New("driftpenalty: horizon_slots must be in [50, 20000]")
	}
	if spec.TradeoffParamV <= 0 || math.IsNaN(spec.TradeoffParamV) || math.IsInf(spec.TradeoffParamV, 0) {
		return nil, errors.New("driftpenalty: tradeoff_param_v must be positive and finite")
	}
	if spec.BacklogCap <= 0 {
		return nil, errors.New("driftpenalty: backlog_cap must be positive")
	}

	probSum := 0.0
	meanArr := make([]float64, nQ)
	maxArr := make([]float64, nQ)
	for _, sc := range spec.BurstScenarios {
		if sc.Prob < 0 || len(sc.Arrivals) != nQ {
			return nil, errors.New("driftpenalty: invalid burst scenario probability or arrival dimension")
		}
		probSum += sc.Prob
		for i, a := range sc.Arrivals {
			if a < 0 {
				return nil, errors.New("driftpenalty: negative arrival rate")
			}
			meanArr[i] += sc.Prob * a
			if a > maxArr[i] {
				maxArr[i] = a
			}
		}
	}
	if math.Abs(probSum-1.0) > 1e-5 {
		return nil, fmt.Errorf("driftpenalty: scenario probabilities sum to %.6f != 1", probSum)
	}

	maxMu := make([]float64, nQ)
	maxVC := make([]float64, nZ)
	pMin, pMax := math.Inf(1), math.Inf(-1)
	for _, md := range spec.ControlModes {
		if len(md.ServiceRates) != nQ || len(md.VirtualCosts) != nZ {
			return nil, errors.New("driftpenalty: control mode dimension mismatch")
		}
		if md.PenaltyCost < pMin {
			pMin = md.PenaltyCost
		}
		if md.PenaltyCost > pMax {
			pMax = md.PenaltyCost
		}
		for i, mu := range md.ServiceRates {
			if mu > maxMu[i] {
				maxMu[i] = mu
			}
		}
		for k, vc := range md.VirtualCosts {
			if vc > maxVC[k] {
				maxVC[k] = vc
			}
		}
	}

	// Uniform second-moment constant B:
	// B = 0.5 * sum_i (A_i,max^2 + mu_i,max^2) + 0.5 * sum_k eta_k * (C_k,max^2 + c_k,cap^2)
	constantB := 0.0
	for i := 0; i < nQ; i++ {
		constantB += 0.5 * (maxArr[i]*maxArr[i] + maxMu[i]*maxMu[i])
	}
	for k := 0; k < nZ; k++ {
		eta := spec.VirtualQueues[k].WeightEta
		if eta <= 0 {
			eta = 1.0
		}
		capK := spec.VirtualQueues[k].BudgetCap
		constantB += 0.5 * eta * (maxVC[k]*maxVC[k] + capK*capK)
	}

	// Compute stationary Slater margin epsilon and stationary oracle minimum penalty P^opt
	// over convex combinations of control modes (grid simplex search over 4 modes + vertices).
	slaterEps, oracleOpt := computeStationaryOracle(meanArr, spec.VirtualQueues, spec.ControlModes)

	// Simulate slotted trajectory using deterministic low-discrepancy Golden-Ratio Weyl sequence
	// u_t = frac((t + 0.5) * phi_inv) so empirical arrival frequencies match pi_m to O(1/T).
	qCur := make([]float64, nQ)
	qSum := make([]float64, nQ)
	qPeak := make([]float64, nQ)
	l0 := 0.0
	for i := 0; i < nQ; i++ {
		qCur[i] = math.Max(0, spec.Queues[i].InitialLoad)
		qPeak[i] = qCur[i]
		l0 += 0.5 * qCur[i] * qCur[i]
	}
	zCur := make([]float64, nZ)
	zSum := make([]float64, nZ)
	zPeak := make([]float64, nZ)
	vcSum := make([]float64, nZ)

	modeCounts := make([]int, nM)
	penaltyTotal := 0.0
	const phiInv = 0.6180339887498949

	cumProbs := make([]float64, nS)
	acc := 0.0
	for sIdx, sc := range spec.BurstScenarios {
		acc += sc.Prob
		cumProbs[sIdx] = acc
	}

	for t := 0; t < spec.HorizonSlots; t++ {
		_, u := math.Modf((float64(t) + 0.5) * phiInv)
		sChoice := nS - 1
		for sIdx, cp := range cumProbs {
			if u <= cp {
				sChoice = sIdx
				break
			}
		}
		arr := spec.BurstScenarios[sChoice].Arrivals

		// Min-Drift-Plus-Penalty online decision:
		// argmin_alpha [ V * P(alpha) - sum_i Q_i(t)*mu_i(alpha) + sum_k eta_k*Z_k(t)*C_k(alpha) ]
		bestMode := 0
		bestObj := math.Inf(1)
		for mIdx, md := range spec.ControlModes {
			obj := spec.TradeoffParamV * md.PenaltyCost
			for i := 0; i < nQ; i++ {
				obj -= qCur[i] * md.ServiceRates[i]
			}
			for k := 0; k < nZ; k++ {
				eta := spec.VirtualQueues[k].WeightEta
				if eta <= 0 {
					eta = 1.0
				}
				obj += eta * zCur[k] * md.VirtualCosts[k]
			}
			if obj < bestObj-1e-12 {
				bestObj = obj
				bestMode = mIdx
			}
		}

		chosen := spec.ControlModes[bestMode]
		modeCounts[bestMode]++
		penaltyTotal += chosen.PenaltyCost

		for i := 0; i < nQ; i++ {
			qSum[i] += qCur[i]
			nextQ := math.Max(qCur[i]-chosen.ServiceRates[i], 0) + arr[i]
			qCur[i] = nextQ
			if nextQ > qPeak[i] {
				qPeak[i] = nextQ
			}
		}
		for k := 0; k < nZ; k++ {
			zSum[k] += zCur[k]
			vcSum[k] += chosen.VirtualCosts[k]
			nextZ := math.Max(zCur[k]-spec.VirtualQueues[k].BudgetCap, 0) + chosen.VirtualCosts[k]
			zCur[k] = nextZ
			if nextZ > zPeak[k] {
				zPeak[k] = nextZ
			}
		}
	}

	T := float64(spec.HorizonSlots)
	avgPenalty := penaltyTotal / T
	neelyPenaltyUB := oracleOpt + (constantB / spec.TradeoffParamV) + (l0 / (spec.TradeoffParamV * T))

	totalAvgBacklog := 0.0
	meanRateStable := slaterEps > 1e-6
	audits := make([]QueueStabilityAudit, 0, nQ+nZ)

	for i := 0; i < nQ; i++ {
		avgQ := qSum[i] / T
		totalAvgBacklog += avgQ
		driftRat := qCur[i] / T
		qStable := slaterEps > 1e-6 && driftRat < 0.35
		if !qStable {
			meanRateStable = false
		}
		perQueueCap := spec.BacklogCap * 0.65
		util := (avgQ / perQueueCap) * 100.0
		clamped := int(math.Round(math.Max(0, math.Min(100, util))))
		audits = append(audits, QueueStabilityAudit{
			QueueName:        spec.Queues[i].Name,
			Kind:             "actual",
			TimeAvgBacklog:   avgQ,
			PeakBacklog:      qPeak[i],
			TerminalDriftRat: driftRat,
			UtilizationPct:   util,
			ClampedBarPct:    clamped,
			MeanRateStable:   qStable,
		})
	}

	virtualOK := true
	for k := 0; k < nZ; k++ {
		avgZ := zSum[k] / T
		avgVC := vcSum[k] / T
		capK := spec.VirtualQueues[k].BudgetCap
		driftRat := zCur[k] / T
		zStable := driftRat < 0.25 && avgVC <= capK*1.03
		if !zStable {
			virtualOK = false
		}
		util := (avgVC / capK) * 100.0
		clamped := int(math.Round(math.Max(0, math.Min(100, util))))
		audits = append(audits, QueueStabilityAudit{
			QueueName:        spec.VirtualQueues[k].Name,
			Kind:             "virtual",
			TimeAvgBacklog:   avgZ,
			PeakBacklog:      zPeak[k],
			TerminalDriftRat: driftRat,
			UtilizationPct:   util,
			ClampedBarPct:    clamped,
			MeanRateStable:   zStable,
		})
	}

	theoreticalBacklogUB := 0.0
	backlogBoundOK := false
	if slaterEps > 1e-6 {
		theoreticalBacklogUB = (constantB + spec.TradeoffParamV*math.Max(0, pMax-pMin)) / slaterEps
		backlogBoundOK = totalAvgBacklog <= theoreticalBacklogUB+1e-6
	}
	penaltyBoundOK := slaterEps > 1e-6 && avgPenalty <= neelyPenaltyUB+1.5

	usages := make([]ModeUsageItem, nM)
	for mIdx, md := range spec.ControlModes {
		usages[mIdx] = ModeUsageItem{
			ModeName:     md.Name,
			SelectionPct: (float64(modeCounts[mIdx]) / T) * 100.0,
			PenaltyCost:  md.PenaltyCost,
		}
	}

	backlogUtilPct := (totalAvgBacklog / spec.BacklogCap) * 100.0

	verdict := "CERTIFIED_DRIFT_PENALTY_QUEUE_STABLE"
	gateSafe := true
	score := 98
	diag := fmt.Sprintf("Certified Neely Drift-Plus-Penalty (V=%.1f): E[Q]=%.1f/%.1f (%.1f%%), E[P]=%.2f <= %.2f bound, Slater eps=%.2f.",
		spec.TradeoffParamV, totalAvgBacklog, spec.BacklogCap, backlogUtilPct, avgPenalty, neelyPenaltyUB, slaterEps)

	if !meanRateStable || slaterEps <= 0 || backlogUtilPct > 100.0 || !virtualOK {
		verdict = "VIOLATED_CAPACITY_REGION_UNSTABLE"
		gateSafe = false
		score = 22
		diag = fmt.Sprintf("Stochastic arrival vector EXCEEDS capacity region Lambda (Slater eps=%.2f): E[Q]=%.1f/%.1f (%.1f%%), queues unstable.",
			slaterEps, totalAvgBacklog, spec.BacklogCap, backlogUtilPct)
	} else if backlogUtilPct >= 75.0 || spec.TradeoffParamV >= 60.0 {
		verdict = "WARN_HIGH_V_BACKLOG_DELAY_TRADEOFF"
		gateSafe = true
		score = 83
		diag = fmt.Sprintf("High V=%.1f cost-aggressive [O(1/V), O(V)] tradeoff: E[P]=%.2f near P*=%0.2f, pushing E[Q]=%.1f/%.1f (%.1f%%) toward latency buffer cap.",
			spec.TradeoffParamV, avgPenalty, oracleOpt, totalAvgBacklog, spec.BacklogCap, backlogUtilPct)
	}

	canon := fmt.Sprintf("driftpenalty:v1|ctrl=%s|preset=%s|T=%d|V=%.4f|B=%.4f|eps=%.4f|P=%.4f|Q=%.4f|verdict=%s",
		spec.ControllerName, spec.Preset, spec.HorizonSlots, spec.TradeoffParamV, constantB, slaterEps, avgPenalty, totalAvgBacklog, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &DriftPenaltyReport{
		PlanID:                    "dpp_" + digest[:12],
		ControllerName:            spec.ControllerName,
		Preset:                    spec.Preset,
		HorizonSlots:              spec.HorizonSlots,
		QueuesCount:               nQ,
		VirtualQueuesCount:        nZ,
		TradeoffParamV:            spec.TradeoffParamV,
		SecondMomentConstantB:     constantB,
		SlaterEpsilonMargin:       slaterEps,
		OracleMinPenalty:          oracleOpt,
		AchievedAvgPenalty:        avgPenalty,
		NeelyPenaltyUpperBound:    neelyPenaltyUB,
		TimeAvgTotalBacklog:       totalAvgBacklog,
		TheoreticalBacklogBound:   theoreticalBacklogUB,
		BacklogCap:                spec.BacklogCap,
		BacklogUtilizationPct:     backlogUtilPct,
		PenaltyBoundVerified:      penaltyBoundOK,
		BacklogBoundVerified:      backlogBoundOK,
		MeanRateStabilityVerified: meanRateStable,
		VirtualBudgetsSatisfied:   virtualOK,
		StabilityScorePct:         score,
		Diagnostic:                diag,
		QueueAudits:               audits,
		ModeUsages:                usages,
		Verdict:                   verdict,
		GateSafe:                  gateSafe,
		ProofDigestSHA256:         digest,
	}, nil
}

func computeStationaryOracle(meanArr []float64, vqs []VirtualQueueSpec, modes []ControlMode) (maxSlater float64, minPenalty float64) {
	nQ := len(meanArr)
	nZ := len(vqs)
	nM := len(modes)
	maxSlater = math.Inf(-1)
	minPenalty = math.Inf(1)

	evalWeights := func(w []float64) {
		minMargin := math.Inf(1)
		pen := 0.0
		for m := 0; m < nM; m++ {
			pen += w[m] * modes[m].PenaltyCost
		}
		for i := 0; i < nQ; i++ {
			mu := 0.0
			for m := 0; m < nM; m++ {
				mu += w[m] * modes[m].ServiceRates[i]
			}
			margin := mu - meanArr[i]
			if margin < minMargin {
				minMargin = margin
			}
		}
		for k := 0; k < nZ; k++ {
			vc := 0.0
			for m := 0; m < nM; m++ {
				vc += w[m] * modes[m].VirtualCosts[k]
			}
			margin := vqs[k].BudgetCap - vc
			if margin < minMargin {
				minMargin = margin
			}
		}
		if minMargin > maxSlater {
			maxSlater = minMargin
		}
		if minMargin >= 1e-4 && pen < minPenalty {
			minPenalty = pen
		}
	}

	w := make([]float64, nM)
	const steps = 40
	if nM == 4 {
		for a := 0; a <= steps; a++ {
			for b := 0; b <= steps-a; b++ {
				for c := 0; c <= steps-a-b; c++ {
					d := steps - a - b - c
					w[0] = float64(a) / steps
					w[1] = float64(b) / steps
					w[2] = float64(c) / steps
					w[3] = float64(d) / steps
					evalWeights(w)
				}
			}
		}
	} else {
		for m := 0; m < nM; m++ {
			for j := range w {
				w[j] = 0
			}
			w[m] = 1.0
			evalWeights(w)
		}
		for j := range w {
			w[j] = 1.0 / float64(nM)
		}
		evalWeights(w)
	}
	if math.IsInf(minPenalty, 1) {
		minPenalty = modes[nM-1].PenaltyCost
	}
	return maxSlater, minPenalty
}
