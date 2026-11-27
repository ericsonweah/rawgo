package neldermead

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// TuningKnobSpec configures one continuous/stepped autoscaler & pricing knob x_j in [LowerBound, UpperBound].
type TuningKnobSpec struct {
	Name          string  `json:"name"`
	InitialValue  float64 `json:"initial_value"`
	LowerBound    float64 `json:"lower_bound"`
	UpperBound    float64 `json:"upper_bound"`
	BaseHourlyUSD float64 `json:"base_hourly_usd"`
	TierQuantum   float64 `json:"tier_quantum"`     // discrete billing bracket quantum (non-differentiable step/kink)
	TierStepUSD   float64 `json:"tier_step_usd"`    // stepped surcharge per quantum
	LatencyGainMS float64 `json:"latency_gain_ms"`  // P99 latency relief factor LatencyGainMS / (x_j + LatencyShift)
	LatencyShift  float64 `json:"latency_shift"`
}

// NelderMeadSpec configures Lagarias-Reeds-Wright-Wright Nelder-Mead derivative-free polytope optimization.
type NelderMeadSpec struct {
	TunerName            string           `json:"tuner_name"`
	Preset               string           `json:"preset"`
	Knobs                []TuningKnobSpec `json:"knobs"`
	BaseP99LatencyMS     float64          `json:"base_p99_latency_ms"`
	LatencySLACapMS      float64          `json:"latency_sla_cap_ms"`
	SLACliffPenaltyUSD   float64          `json:"sla_cliff_penalty_usd"`
	CoupledValleyWeight  float64          `json:"coupled_valley_weight"`
	HourlyBudgetCapUSD   float64          `json:"hourly_budget_cap_usd"`
	DiameterTol          float64          `json:"diameter_tol"`
	ValueSpreadTol       float64          `json:"value_spread_tol"`
	MaxIterations        int              `json:"max_iterations"`
}

// TunedKnobAllocation reports optimal Nelder-Mead vertex coordinates and spend for one knob.
type TunedKnobAllocation struct {
	KnobName           string  `json:"knob_name"`
	OptimalValue       float64 `json:"optimal_value"`
	LowerBound         float64 `json:"lower_bound"`
	UpperBound         float64 `json:"upper_bound"`
	LineHourlyUSD      float64 `json:"line_hourly_usd"`
	CompassMinDelta    float64 `json:"compass_min_delta"`
	ClampedSpendBarPct int     `json:"clamped_spend_bar_pct"`
}

// NelderMeadReport captures Nelder-Mead simplex reflection-contraction & compass stationarity certificates.
type NelderMeadReport struct {
	PlanID                    string                `json:"plan_id"`
	TunerName                 string                `json:"tuner_name"`
	Preset                    string                `json:"preset"`
	DimensionN                int                   `json:"dimension_n"`
	SimplexVerticesCount      int                   `json:"simplex_vertices_count"`
	IterationsRun             int                   `json:"iterations_run"`
	FunctionEvaluations       int                   `json:"function_evaluations"`
	ReflectionSteps           int                   `json:"reflection_steps"`
	ExpansionSteps            int                   `json:"expansion_steps"`
	OutsideContractionSteps   int                   `json:"outside_contraction_steps"`
	InsideContractionSteps    int                   `json:"inside_contraction_steps"`
	ShrinkSteps               int                   `json:"shrink_steps"`
	TerminalSimplexDiameter   float64               `json:"terminal_simplex_diameter"`
	TerminalVertexValueSpread float64               `json:"terminal_vertex_value_spread"`
	AchievedP99LatencyMS      float64               `json:"achieved_p99_latency_ms"`
	LatencySLACapMS           float64               `json:"latency_sla_cap_ms"`
	TotalHourlySpendUSD       float64               `json:"total_hourly_spend_usd"`
	HourlyBudgetCapUSD        float64               `json:"hourly_budget_cap_usd"`
	CompositeObjectiveVal     float64               `json:"composite_objective_val"`
	MinCompassProbeDelta      float64               `json:"min_compass_probe_delta"`
	SpendUtilizationPct       float64               `json:"spend_utilization_pct"`
	ClampedSpendRingPct       int                   `json:"clamped_spend_ring_pct"`
	SimplexDiameterConverged  bool                  `json:"simplex_diameter_converged"`
	CompassStationaryVerified bool                  `json:"compass_stationary_verified"`
	LatencySLASatisfiedOK     bool                  `json:"latency_sla_satisfied_ok"`
	AssuranceScorePct         int                   `json:"assurance_score_pct"`
	Diagnostic                string                `json:"diagnostic"`
	KnobAllocations           []TunedKnobAllocation `json:"knob_allocations"`
	Verdict                   string                `json:"verdict"`
	GateTunerSafe             bool                  `json:"gate_tuner_safe"`
	ProofDigestSHA256         string                `json:"proof_digest_sha256"`
}

// PresetNelderMeadSpec returns deterministic derivative-free black-box autoscaler & spend tuning presets.
func PresetNelderMeadSpec(preset, tunerName string) NelderMeadSpec {
	name := strings.TrimSpace(tunerName)
	if name == "" {
		name = "nelder-mead-autoscaler-v47"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_nelder_mead_simplex_optimal"
	}

	knobs := []TuningKnobSpec{
		{Name: "warm_replica_pods", InitialValue: 6.0, LowerBound: 2.0, UpperBound: 16.0, BaseHourlyUSD: 18.5, TierQuantum: 4.0, TierStepUSD: 6.0, LatencyGainMS: 120.0, LatencyShift: 1.0},
		{Name: "redis_l2_shards", InitialValue: 4.0, LowerBound: 1.0, UpperBound: 12.0, BaseHourlyUSD: 14.0, TierQuantum: 3.0, TierStepUSD: 4.5, LatencyGainMS: 85.0, LatencyShift: 0.8},
		{Name: "nvme_iops_units", InitialValue: 5.0, LowerBound: 1.0, UpperBound: 14.0, BaseHourlyUSD: 11.5, TierQuantum: 4.0, TierStepUSD: 3.5, LatencyGainMS: 65.0, LatencyShift: 0.6},
		{Name: "worker_pool_lanes", InitialValue: 4.5, LowerBound: 1.0, UpperBound: 12.0, BaseHourlyUSD: 9.5, TierQuantum: 3.0, TierStepUSD: 3.0, LatencyGainMS: 45.0, LatencyShift: 0.5},
	}

	switch p {
	case "narrow_valley_shrink_or_budget_warn":
		// Curved coupled valley + tighter $620/hr cap places converged spend ($571.26/hr) at 92.1% of budget cap.
		return NelderMeadSpec{
			TunerName:           name,
			Preset:              p,
			Knobs:               knobs,
			BaseP99LatencyMS:    12.0,
			LatencySLACapMS:     42.0,
			SLACliffPenaltyUSD:  260.0,
			CoupledValleyWeight: 18.0,
			HourlyBudgetCapUSD:  620.0,
			DiameterTol:         1e-6,
			ValueSpreadTol:      1e-7,
			MaxIterations:       1200,
		}

	case "sla_cliff_stagnation_or_budget_breach":
		// Surge baseline latency (34ms) vs 36ms SLA cap forces impossible SLA cliff / $320/hr budget cap breach.
		return NelderMeadSpec{
			TunerName:           name,
			Preset:              p,
			Knobs:               knobs,
			BaseP99LatencyMS:    34.0,
			LatencySLACapMS:     36.0,
			SLACliffPenaltyUSD:  400.0,
			CoupledValleyWeight: 4.0,
			HourlyBudgetCapUSD:  320.0,
			DiameterTol:         1e-6,
			ValueSpreadTol:      1e-7,
			MaxIterations:       700,
		}

	default:
		return NelderMeadSpec{
			TunerName:           name,
			Preset:              "certified_nelder_mead_simplex_optimal",
			Knobs:               knobs,
			BaseP99LatencyMS:    10.0,
			LatencySLACapMS:     48.0,
			SLACliffPenaltyUSD:  260.0,
			CoupledValleyWeight: 2.5,
			HourlyBudgetCapUSD:  580.0,
			DiameterTol:         1e-6,
			ValueSpreadTol:      1e-7,
			MaxIterations:       900,
		}
	}
}

type nmVertex struct {
	x  []float64
	f  float64
	id int
}

// OptimizeNelderMeadTuner runs Lagarias-Reeds-Wright-Wright Nelder-Mead with a 2n positive-spanning compass audit.
func OptimizeNelderMeadTuner(spec NelderMeadSpec) (*NelderMeadReport, error) {
	n := len(spec.Knobs)
	if n == 0 {
		return nil, errors.New("neldermead: at least one tuning knob is required")
	}
	for i, k := range spec.Knobs {
		if k.UpperBound <= k.LowerBound {
			return nil, fmt.Errorf("neldermead: knob %d (%s) requires upper_bound > lower_bound", i, k.Name)
		}
	}

	diamTol := spec.DiameterTol
	if diamTol <= 0 {
		diamTol = 1e-6
	}
	spreadTol := spec.ValueSpreadTol
	if spreadTol <= 0 {
		spreadTol = 1e-7
	}
	maxIter := spec.MaxIterations
	if maxIter <= 0 {
		maxIter = 800
	}
	capUSD := spec.HourlyBudgetCapUSD
	if capUSD <= 0 {
		capUSD = 400.0
	}
	slaMS := spec.LatencySLACapMS
	if slaMS <= 0 {
		slaMS = 50.0
	}
	name := strings.TrimSpace(spec.TunerName)
	if name == "" {
		name = "nelder-mead-autoscaler-v47"
	}

	evals := 0
	evalDetailed := func(x []float64) (obj, spendUSD, p99MS float64, lineSpend []float64) {
		evals++
		lineSpend = make([]float64, n)
		boxPen := 0.0
		p99MS = spec.BaseP99LatencyMS
		for j, k := range spec.Knobs {
			xj := x[j]
			if xj < k.LowerBound {
				d := k.LowerBound - xj
				boxPen += 2500.0*d*d + 80.0*d
				xj = k.LowerBound
			} else if xj > k.UpperBound {
				d := xj - k.UpperBound
				boxPen += 2500.0*d*d + 80.0*d
				xj = k.UpperBound
			}
			// Piecewise-kinked + continuous tier envelope (continuous nondifferentiable hinge brackets)
			q := math.Max(0.5, k.TierQuantum)
			tiers := xj / q
			kink := math.Max(0, xj-q) + 0.5*math.Max(0, xj-2.0*q)
			lj := k.BaseHourlyUSD*xj + k.TierStepUSD*(0.35*tiers+0.65*(kink/q))
			lineSpend[j] = lj
			spendUSD += lj
			p99MS += k.LatencyGainMS / (xj + math.Max(0.1, k.LatencyShift))
		}
		coupled := 0.0
		if spec.CoupledValleyWeight > 0 && n >= 2 {
			// Nonsmooth L1 + curved valley coupling warm_replica_pods and redis_l2_shards
			diff := x[1] - 0.65*x[0]
			coupled = spec.CoupledValleyWeight * (diff*diff + 0.25*math.Abs(diff))
		}
		slaOver := math.Max(0, p99MS-slaMS)
		slaPen := 0.0
		if slaOver > 0 {
			cliff := spec.SLACliffPenaltyUSD
			if cliff <= 0 {
				cliff = 250.0
			}
			slaPen = cliff*slaOver + 40.0*slaOver*slaOver
		}
		obj = spendUSD + coupled + slaPen + boxPen
		return obj, spendUSD, p99MS, lineSpend
	}
	evalF := func(x []float64) float64 {
		f, _, _, _ := evalDetailed(x)
		return f
	}

	const (
		alpha = 1.0
		gamma = 2.0
		rho   = 0.5
		sigma = 0.5
	)

	reflCnt, expCnt, outConCnt, inConCnt, shrinkCnt, totalIters := 0, 0, 0, 0, 0, 0
	nextID := 1

	runPass := func(seed []float64, edgeFrac float64, budget int) ([]nmVertex, float64, float64) {
		verts := make([]nmVertex, n+1)
		v0 := make([]float64, n)
		for j, k := range spec.Knobs {
			v0[j] = math.Min(k.UpperBound, math.Max(k.LowerBound, seed[j]))
		}
		verts[0] = nmVertex{x: v0, f: evalF(v0), id: nextID}
		nextID++
		for j := 0; j < n; j++ {
			vj := make([]float64, n)
			copy(vj, v0)
			span := spec.Knobs[j].UpperBound - spec.Knobs[j].LowerBound
			step := edgeFrac * span
			if vj[j]+step <= spec.Knobs[j].UpperBound {
				vj[j] += step
			} else {
				vj[j] -= step
			}
			verts[j+1] = nmVertex{x: vj, f: evalF(vj), id: nextID}
			nextID++
		}

		sortSimplex := func() {
			sort.Slice(verts, func(i, j int) bool {
				if verts[i].f != verts[j].f {
					return verts[i].f < verts[j].f
				}
				return verts[i].id < verts[j].id
			})
		}
		metrics := func() (diam, spread float64) {
			spread = verts[n].f - verts[0].f
			for i := 1; i <= n; i++ {
				d2 := 0.0
				for j := 0; j < n; j++ {
					diff := verts[i].x[j] - verts[0].x[j]
					d2 += diff * diff
				}
				if d := math.Sqrt(d2); d > diam {
					diam = d
				}
			}
			return diam, spread
		}

		centroid := make([]float64, n)
		sortSimplex()
		diam, spread := metrics()
		for it := 0; it < budget; it++ {
			if diam <= diamTol && spread <= spreadTol {
				break
			}
			totalIters++
			for j := 0; j < n; j++ {
				s := 0.0
				for i := 0; i < n; i++ {
					s += verts[i].x[j]
				}
				centroid[j] = s / float64(n)
			}

			xr := make([]float64, n)
			for j := 0; j < n; j++ {
				xr[j] = centroid[j] + alpha*(centroid[j]-verts[n].x[j])
			}
			fr := evalF(xr)

			if fr >= verts[0].f && fr < verts[n-1].f {
				reflCnt++
				verts[n] = nmVertex{x: xr, f: fr, id: nextID}
				nextID++
			} else if fr < verts[0].f {
				xe := make([]float64, n)
				for j := 0; j < n; j++ {
					xe[j] = centroid[j] + gamma*(xr[j]-centroid[j])
				}
				fe := evalF(xe)
				if fe < fr {
					expCnt++
					verts[n] = nmVertex{x: xe, f: fe, id: nextID}
					nextID++
				} else {
					reflCnt++
					verts[n] = nmVertex{x: xr, f: fr, id: nextID}
					nextID++
				}
			} else if fr < verts[n].f {
				// Outside contraction
				xoc := make([]float64, n)
				for j := 0; j < n; j++ {
					xoc[j] = centroid[j] + rho*(xr[j]-centroid[j])
				}
				foc := evalF(xoc)
				if foc <= fr {
					outConCnt++
					verts[n] = nmVertex{x: xoc, f: foc, id: nextID}
					nextID++
				} else {
					shrinkCnt++
					for i := 1; i <= n; i++ {
						for j := 0; j < n; j++ {
							verts[i].x[j] = verts[0].x[j] + sigma*(verts[i].x[j]-verts[0].x[j])
						}
						verts[i].f = evalF(verts[i].x)
						verts[i].id = nextID
						nextID++
					}
				}
			} else {
				// Inside contraction
				xic := make([]float64, n)
				for j := 0; j < n; j++ {
					xic[j] = centroid[j] - rho*(centroid[j]-verts[n].x[j])
				}
				fic := evalF(xic)
				if fic < verts[n].f {
					inConCnt++
					verts[n] = nmVertex{x: xic, f: fic, id: nextID}
					nextID++
				} else {
					shrinkCnt++
					for i := 1; i <= n; i++ {
						for j := 0; j < n; j++ {
							verts[i].x[j] = verts[0].x[j] + sigma*(verts[i].x[j]-verts[0].x[j])
						}
						verts[i].f = evalF(verts[i].x)
						verts[i].id = nextID
						nextID++
					}
				}
			}
			sortSimplex()
			diam, spread = metrics()
		}
		return verts, diam, spread
	}

	initSeed := make([]float64, n)
	for j, k := range spec.Knobs {
		initSeed[j] = k.InitialValue
	}
	verts, diam, spread := runPass(initSeed, 0.18, maxIter)

	// Positive-spanning 2n coordinate compass probe (re-seeds once if any coordinate direction strictly improves F)
	probeStep := 1e-4
	checkCompass := func(xBest []float64, fBest float64) (minDelta float64, deltas []float64, bestNeighbor []float64) {
		minDelta = math.Inf(1)
		deltas = make([]float64, n)
		probe := make([]float64, n)
		for j, k := range spec.Knobs {
			bestJ := math.Inf(1)
			for _, dir := range []float64{-probeStep, probeStep} {
				copy(probe, xBest)
				probe[j] = math.Min(k.UpperBound, math.Max(k.LowerBound, probe[j]+dir))
				d := evalF(probe) - fBest
				if d < bestJ {
					bestJ = d
				}
				if d < minDelta {
					minDelta = d
					bestNeighbor = make([]float64, n)
					copy(bestNeighbor, probe)
				}
			}
			deltas[j] = bestJ
		}
		return minDelta, deltas, bestNeighbor
	}

	minCompassDelta, knobDeltas, neighbor := checkCompass(verts[0].x, verts[0].f)
	if minCompassDelta < -1e-4 && neighbor != nil {
		verts, diam, spread = runPass(neighbor, 0.04, maxIter/2+100)
		minCompassDelta, knobDeltas, _ = checkCompass(verts[0].x, verts[0].f)
	}

	xOpt := make([]float64, n)
	for j, k := range spec.Knobs {
		xOpt[j] = math.Min(k.UpperBound, math.Max(k.LowerBound, verts[0].x[j]))
	}
	compObj, totalSpend, p99MS, lineSpend := evalDetailed(xOpt)

	diamOK := diam <= math.Max(diamTol*10.0, 1e-4)
	compassOK := minCompassDelta >= -1e-3
	slaOK := p99MS <= slaMS+1e-6

	allocs := make([]TunedKnobAllocation, n)
	for j, k := range spec.Knobs {
		barPct := int(math.Round((lineSpend[j] / capUSD) * 100.0))
		if barPct < 0 {
			barPct = 0
		}
		if barPct > 100 {
			barPct = 100
		}
		allocs[j] = TunedKnobAllocation{
			KnobName:           k.Name,
			OptimalValue:       xOpt[j],
			LowerBound:         k.LowerBound,
			UpperBound:         k.UpperBound,
			LineHourlyUSD:      lineSpend[j],
			CompassMinDelta:    knobDeltas[j],
			ClampedSpendBarPct: barPct,
		}
	}

	utilPct := (totalSpend / capUSD) * 100.0
	ringPct := int(math.Round(utilPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "CERTIFIED_NELDER_MEAD_SIMPLEX_OPTIMAL"
	gateSafe := true
	score := 98
	var diag string

	switch {
	case !diamOK || !compassOK || !slaOK || totalSpend > capUSD+1e-6:
		verdict = "VIOLATED_SIMPLEX_STAGNATION_OR_SLA_CLIFF"
		gateSafe = false
		score = 26
		diag = fmt.Sprintf("Nelder-Mead breached SLA/budget on %s: spend=$%.2f/$%.2f/hr, P99=%.2fms/%.2fms, diam=%.2e.",
			name, totalSpend, capUSD, p99MS, slaMS, diam)
	case shrinkCnt > 0 || utilPct >= 86.0:
		verdict = "WARN_SHRINK_STEPS_OR_BUDGET_TIGHT"
		gateSafe = true
		score = 84
		diag = fmt.Sprintf("Nelder-Mead converged near budget ceiling on %s: spend=$%.2f/$%.2f/hr (%.1f%%), P99=%.2fms, shrinks=%d.",
			name, totalSpend, capUSD, utilPct, p99MS, shrinkCnt)
	default:
		diag = fmt.Sprintf("Certified Nelder-Mead polytope optimum on %s: spend=$%.2f/$%.2f/hr, P99=%.2fms (<= %.1fms), %d evals, compass stationary.",
			name, totalSpend, capUSD, p99MS, slaMS, evals)
	}

	rep := &NelderMeadReport{
		TunerName:                 name,
		Preset:                    spec.Preset,
		DimensionN:                n,
		SimplexVerticesCount:      n + 1,
		IterationsRun:             totalIters,
		FunctionEvaluations:       evals,
		ReflectionSteps:           reflCnt,
		ExpansionSteps:            expCnt,
		OutsideContractionSteps:   outConCnt,
		InsideContractionSteps:    inConCnt,
		ShrinkSteps:               shrinkCnt,
		TerminalSimplexDiameter:   diam,
		TerminalVertexValueSpread: spread,
		AchievedP99LatencyMS:      p99MS,
		LatencySLACapMS:           slaMS,
		TotalHourlySpendUSD:       totalSpend,
		HourlyBudgetCapUSD:        capUSD,
		CompositeObjectiveVal:     compObj,
		MinCompassProbeDelta:      minCompassDelta,
		SpendUtilizationPct:       utilPct,
		ClampedSpendRingPct:       ringPct,
		SimplexDiameterConverged:  diamOK,
		CompassStationaryVerified: compassOK,
		LatencySLASatisfiedOK:     slaOK,
		AssuranceScorePct:         score,
		Diagnostic:                diag,
		KnobAllocations:           allocs,
		Verdict:                   verdict,
		GateTunerSafe:             gateSafe,
	}
	rep.ProofDigestSHA256 = computeNelderMeadDigest(rep)
	rep.PlanID = "nmd_" + rep.ProofDigestSHA256[:12]
	return rep, nil
}

func computeNelderMeadDigest(r *NelderMeadReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "name=%s|preset=%s|verdict=%s|iters=%d|evals=%d|spend=%.8f|p99=%.8f|diam=%.4e|",
		r.TunerName, r.Preset, r.Verdict, r.IterationsRun, r.FunctionEvaluations,
		r.TotalHourlySpendUSD, r.AchievedP99LatencyMS, r.TerminalSimplexDiameter)
	for _, k := range r.KnobAllocations {
		fmt.Fprintf(&b, "%s:%.8f:%.8f|", k.KnobName, k.OptimalValue, k.LineHourlyUSD)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}
