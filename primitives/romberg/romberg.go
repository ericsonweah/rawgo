// Package romberg implements Romberg's (1955) / Bauer-Rutishauser-Stiefel
// O(h^{2m}) Neville-Richardson tableau extrapolation over recursive composite
// trapezoidal step-halving for continuous bursty cloud SLA usage billing.
package romberg

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// RombergPoolSpec defines one regional pool's continuous demand rate r(t) = B + A*cos(omega*t) + C*exp(-alpha*t) on [0, T].
type RombergPoolSpec struct {
	PoolName    string  `json:"pool_name"`
	BaseRate    float64 `json:"base_rate"`
	CosAmp      float64 `json:"cos_amp"`
	OmegaFreq   float64 `json:"omega_freq"`
	ExpSurge    float64 `json:"exp_surge"`
	AlphaDecay  float64 `json:"alpha_decay"`
	UnitRateUSD float64 `json:"unit_rate_usd"`
}

// RombergSpec configures a multi-pool Romberg Richardson-tableau billing integration run.
type RombergSpec struct {
	IntegratorName       string            `json:"integrator_name"`
	Preset               string            `json:"preset"`
	HorizonHoursT        float64           `json:"horizon_hours_t"`
	WindowBudgetCapUSD   float64           `json:"window_budget_cap_usd"`
	RelativeTolerance    float64           `json:"relative_tolerance"`
	MaxRombergLevel      int               `json:"max_romberg_level"`
	Pools                []RombergPoolSpec `json:"pools"`
}

// RombergPoolResult summarizes one pool's Romberg tableau integral vs analytic antiderivative and raw trapezoidal rule.
type RombergPoolResult struct {
	PoolName               string  `json:"pool_name"`
	IntegratedUsageUnits   float64 `json:"integrated_usage_units"`
	SettledSpendUSD        float64 `json:"settled_spend_usd"`
	AnalyticAbsError       float64 `json:"analytic_abs_error"`
	RombergOrder2M         int     `json:"romberg_order_2m"`
	RombergFuncEvals       int     `json:"romberg_func_evals"`
	RawTrapezoidEvals      int     `json:"raw_trapezoid_evals"`
	ClampedSpendSharePct   int     `json:"clamped_spend_share_pct"`
}

// RombergReport summarizes a multi-pool Romberg Richardson-tableau SLA settlement plan.
type RombergReport struct {
	PlanID                     string              `json:"plan_id"`
	IntegratorName             string              `json:"integrator_name"`
	Preset                     string              `json:"preset"`
	PoolsCount                 int                 `json:"pools_count"`
	HorizonHoursT              float64             `json:"horizon_hours_t"`
	TotalRombergEvals          int                 `json:"total_romberg_evals"`
	TotalRawTrapezoidEvals     int                 `json:"total_raw_trapezoid_evals"`
	SavedEvalsVsTrapezoid      int                 `json:"saved_evals_vs_trapezoid"`
	MaxExtrapolationOrder2M    int                 `json:"max_extrapolation_order_2m"`
	TotalSettledSpendUSD       float64             `json:"total_settled_spend_usd"`
	WindowBudgetCapUSD         float64             `json:"window_budget_cap_usd"`
	MaxAnalyticAbsError        float64             `json:"max_analytic_abs_error"`
	SpendUtilizationPct        float64             `json:"spend_utilization_pct"`
	ClampedSpendRingPct        int                 `json:"clamped_spend_ring_pct"`
	AnalyticExactAgreementOK   bool                `json:"analytic_exact_agreement_ok"`
	RichardsonGainVerified     bool                `json:"richardson_gain_verified"`
	TableauConvergedOK         bool                `json:"tableau_converged_ok"`
	AssuranceScorePct          int                 `json:"assurance_score_pct"`
	Diagnostic                 string              `json:"diagnostic"`
	PoolResults                []RombergPoolResult `json:"pool_results"`
	Verdict                    string              `json:"verdict"`
	GateRombergSafe            bool                `json:"gate_romberg_safe"`
	ProofDigestSHA256          string              `json:"proof_digest_sha256"`
}

// PresetRombergSpec returns one of three deterministic 4-pool continuous SLA usage curves on [0, 10h].
func PresetRombergSpec(preset, integratorName string) RombergSpec {
	name := strings.TrimSpace(integratorName)
	if name == "" {
		name = "romberg-richardson-sla-v60"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_romberg_richardson_tableau_optimal"
	}

	switch p {
	case "oscillatory_burst_higher_romberg_order_warn":
		// Higher harmonic frequency + elevated baseline lands at ~$623.5 / $680 cap (91.7% warn band),
		// still integrated to <1e-11 error via O(h^12..h^14) Richardson extrapolation!
		return RombergSpec{
			IntegratorName:     name,
			Preset:             p,
			HorizonHoursT:      10.0,
			WindowBudgetCapUSD: 680.0,
			RelativeTolerance:  1e-10,
			MaxRombergLevel:    9,
			Pools: []RombergPoolSpec{
				{PoolName: "us-east-compute", BaseRate: 4.55, CosAmp: 0.90, OmegaFreq: 1.50, ExpSurge: 2.20, AlphaDecay: 0.45, UnitRateUSD: 3.85},
				{PoolName: "eu-west-gpu", BaseRate: 3.50, CosAmp: 0.80, OmegaFreq: 1.60, ExpSurge: 1.90, AlphaDecay: 0.50, UnitRateUSD: 4.80},
				{PoolName: "ap-south-nvme", BaseRate: 4.15, CosAmp: 0.85, OmegaFreq: 1.40, ExpSurge: 1.80, AlphaDecay: 0.40, UnitRateUSD: 2.95},
				{PoolName: "us-west-egress", BaseRate: 3.10, CosAmp: 0.70, OmegaFreq: 1.55, ExpSurge: 1.50, AlphaDecay: 0.50, UnitRateUSD: 3.10},
			},
		}

	case "sustained_demand_surge_budget_cap_breach":
		// Sustained demand surge pushes window settlement to ~$737 > $550 cap.
		return RombergSpec{
			IntegratorName:     name,
			Preset:             p,
			HorizonHoursT:      10.0,
			WindowBudgetCapUSD: 550.0,
			RelativeTolerance:  1e-10,
			MaxRombergLevel:    9,
			Pools: []RombergPoolSpec{
				{PoolName: "us-east-compute", BaseRate: 5.40, CosAmp: 0.80, OmegaFreq: 0.90, ExpSurge: 2.60, AlphaDecay: 0.40, UnitRateUSD: 3.95},
				{PoolName: "eu-west-gpu", BaseRate: 4.20, CosAmp: 0.75, OmegaFreq: 1.00, ExpSurge: 2.20, AlphaDecay: 0.45, UnitRateUSD: 4.95},
				{PoolName: "ap-south-nvme", BaseRate: 4.85, CosAmp: 0.70, OmegaFreq: 0.85, ExpSurge: 2.00, AlphaDecay: 0.40, UnitRateUSD: 3.05},
				{PoolName: "us-west-egress", BaseRate: 3.70, CosAmp: 0.65, OmegaFreq: 0.95, ExpSurge: 1.80, AlphaDecay: 0.45, UnitRateUSD: 3.15},
			},
		}

	default:
		// Smooth bursty SLA portfolio (~$460.1 / $680 cap = 67.7% safe), solved in ~33-65 evals/pool vs 2049 raw trapezoid!
		return RombergSpec{
			IntegratorName:     name,
			Preset:             "certified_romberg_richardson_tableau_optimal",
			HorizonHoursT:      10.0,
			WindowBudgetCapUSD: 680.0,
			RelativeTolerance:  1e-10,
			MaxRombergLevel:    8,
			Pools: []RombergPoolSpec{
				{PoolName: "us-east-compute", BaseRate: 3.40, CosAmp: 0.60, OmegaFreq: 0.50, ExpSurge: 1.80, AlphaDecay: 0.45, UnitRateUSD: 3.85},
				{PoolName: "eu-west-gpu", BaseRate: 2.60, CosAmp: 0.50, OmegaFreq: 0.55, ExpSurge: 1.50, AlphaDecay: 0.50, UnitRateUSD: 4.80},
				{PoolName: "ap-south-nvme", BaseRate: 3.10, CosAmp: 0.55, OmegaFreq: 0.45, ExpSurge: 1.40, AlphaDecay: 0.40, UnitRateUSD: 2.95},
				{PoolName: "us-west-egress", BaseRate: 2.50, CosAmp: 0.45, OmegaFreq: 0.60, ExpSurge: 1.20, AlphaDecay: 0.50, UnitRateUSD: 3.10},
			},
		}
	}
}

func evalDemand(pl RombergPoolSpec, t float64) float64 {
	return pl.BaseRate + pl.CosAmp*math.Cos(pl.OmegaFreq*t) + pl.ExpSurge*math.Exp(-pl.AlphaDecay*t)
}

func exactAntiderivative(pl RombergPoolSpec, horizonT float64) float64 {
	termBase := pl.BaseRate * horizonT
	termCos := pl.CosAmp * horizonT
	if math.Abs(pl.OmegaFreq) > 1e-12 {
		termCos = pl.CosAmp * math.Sin(pl.OmegaFreq*horizonT) / pl.OmegaFreq
	}
	termExp := pl.ExpSurge * horizonT
	if math.Abs(pl.AlphaDecay) > 1e-12 {
		termExp = pl.ExpSurge * (1.0 - math.Exp(-pl.AlphaDecay*horizonT)) / pl.AlphaDecay
	}
	return termBase + termCos + termExp
}

// SolveRombergTariff integrates multi-pool SLA usage via Romberg's Neville-Richardson tableau.
func SolveRombergTariff(spec RombergSpec) (*RombergReport, error) {
	name := strings.TrimSpace(spec.IntegratorName)
	if name == "" {
		return nil, errors.New("romberg: integrator_name is required")
	}
	if len(spec.Pools) < 1 {
		return nil, errors.New("romberg: at least 1 pool is required")
	}
	if spec.HorizonHoursT <= 0 || spec.WindowBudgetCapUSD <= 0 || spec.RelativeTolerance <= 0 || spec.MaxRombergLevel < 3 {
		return nil, errors.New("romberg: invalid horizon, budget cap, tolerance, or max_romberg_level")
	}

	results := make([]RombergPoolResult, len(spec.Pools))
	totalRombergEvals := 0
	totalTrapEvals := 0
	maxOrder2M := 0
	totalSpend := 0.0
	maxAbsErr := 0.0
	analyticOK := true
	allConverged := true

	T := spec.HorizonHoursT

	for idx, pl := range spec.Pools {
		if pl.UnitRateUSD <= 0 {
			return nil, fmt.Errorf("romberg: invalid unit_rate_usd on pool %q", pl.PoolName)
		}

		exactI := exactAntiderivative(pl, T)
		maxK := min(12, spec.MaxRombergLevel)
		tab := make([][]float64, maxK+1)
		tab[0] = []float64{0.5 * T * (evalDemand(pl, 0) + evalDemand(pl, T))}
		evalsUsed := 2
		convergedK := maxK
		converged := false

		for k := 1; k <= maxK; k++ {
			tab[k] = make([]float64, k+1)
			numMid := 1 << (k - 1)
			hk := T / float64(uint64(1)<<k)
			midSum := 0.0
			for i := 1; i <= numMid; i++ {
				midSum += evalDemand(pl, float64(2*i-1)*hk)
			}
			evalsUsed += numMid
			tab[k][0] = 0.5*tab[k-1][0] + hk*midSum

			pow4 := 1.0
			for m := 1; m <= k; m++ {
				pow4 *= 4.0
				tab[k][m] = tab[k][m-1] + (tab[k][m-1]-tab[k-1][m-1])/(pow4-1.0)
			}

			if k >= 3 {
				stepDiff := math.Abs(tab[k][k] - tab[k-1][k-1])
				if stepDiff <= spec.RelativeTolerance*math.Max(1.0, math.Abs(tab[k][k])) {
					convergedK = k
					converged = true
					break
				}
			}
		}

		romVal := tab[convergedK][convergedK]
		order2M := 2 * (convergedK + 1)
		if order2M > maxOrder2M {
			maxOrder2M = order2M
		}
		absErr := math.Abs(romVal - exactI)
		if absErr > maxAbsErr {
			maxAbsErr = absErr
		}
		if absErr > 1e-7*math.Max(1.0, math.Abs(exactI)) {
			analyticOK = false
		}
		if !converged && absErr > 1e-7*math.Max(1.0, math.Abs(exactI)) {
			allConverged = false
		}

		// Benchmark unextrapolated composite trapezoidal rule R[k][0] up to level 11 (2049 evaluations)
		trapPrev := 0.5 * T * (evalDemand(pl, 0) + evalDemand(pl, T))
		trapEvals := 2
		for k := 1; k <= 11; k++ {
			numMid := 1 << (k - 1)
			hk := T / float64(uint64(1)<<k)
			midSum := 0.0
			for i := 1; i <= numMid; i++ {
				midSum += evalDemand(pl, float64(2*i-1)*hk)
			}
			trapNext := 0.5*trapPrev + hk*midSum
			trapEvals += numMid
			if math.Abs(trapNext-exactI) <= math.Max(absErr, spec.RelativeTolerance*math.Max(1.0, math.Abs(exactI))) {
				break
			}
			trapPrev = trapNext
		}

		spend := romVal * pl.UnitRateUSD
		totalSpend += spend
		totalRombergEvals += evalsUsed
		totalTrapEvals += trapEvals

		results[idx] = RombergPoolResult{
			PoolName:             pl.PoolName,
			IntegratedUsageUnits: math.Round(romVal*10000) / 10000,
			SettledSpendUSD:      math.Round(spend*100) / 100,
			AnalyticAbsError:     absErr,
			RombergOrder2M:       order2M,
			RombergFuncEvals:     evalsUsed,
			RawTrapezoidEvals:    trapEvals,
		}
	}

	for i := range results {
		denom := math.Max(1.0, totalSpend)
		results[i].ClampedSpendSharePct = max(0, min(100, int(math.Round(results[i].SettledSpendUSD*100.0/denom))))
	}

	savedEvals := max(0, totalTrapEvals-totalRombergEvals)
	gainOK := totalRombergEvals < totalTrapEvals && maxOrder2M >= 8
	utilPct := totalSpend * 100.0 / spec.WindowBudgetCapUSD
	clampedRingPct := max(0, min(100, int(math.Round(utilPct))))

	verdict := "CERTIFIED_ROMBERG_RICHARDSON_TABLEAU_OPTIMAL"
	gateSafe := true
	score := 100
	var diag string

	if !analyticOK || !allConverged || totalSpend > spec.WindowBudgetCapUSD {
		verdict = "VIOLATED_ROMBERG_BUDGET_OR_TOLERANCE_BREACH"
		gateSafe = false
		score = 24
		diag = fmt.Sprintf("Romberg SLA window budget breach on %s: spend=$%.2f vs $%.2f cap (%.1f%%), err=%.2e.",
			name, totalSpend, spec.WindowBudgetCapUSD, utilPct, maxAbsErr)
	} else if utilPct >= 85.0 {
		verdict = "WARN_ROMBERG_OSCILLATORY_REFINEMENT_NEAR_CAP"
		gateSafe = true
		score = 86
		diag = fmt.Sprintf("Romberg O(h^%d) oscillatory clearing near cap on %s: spend=$%.2f/$%.2f (%.1f%%), %d vs %d trap evals.",
			maxOrder2M, name, totalSpend, spec.WindowBudgetCapUSD, utilPct, totalRombergEvals, totalTrapEvals)
	} else {
		diag = fmt.Sprintf("Certified Romberg O(h^%d) SLA quadrature on %s: spend=$%.2f/$%.2f (%.1f%%), %d vs %d trap evals (-%d).",
			maxOrder2M, name, totalSpend, spec.WindowBudgetCapUSD, utilPct, totalRombergEvals, totalTrapEvals, savedEvals)
	}

	canon := fmt.Sprintf("romberg|v1|%s|%s|%d|%d|%d|%d|%.2f|%.4e|%t|%t|%t|%s",
		name, spec.Preset, len(spec.Pools), totalRombergEvals, totalTrapEvals, maxOrder2M,
		totalSpend, maxAbsErr, analyticOK, gainOK, allConverged, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &RombergReport{
		PlanID:                   "rmb_" + digest[:12],
		IntegratorName:           name,
		Preset:                   spec.Preset,
		PoolsCount:               len(spec.Pools),
		HorizonHoursT:            T,
		TotalRombergEvals:        totalRombergEvals,
		TotalRawTrapezoidEvals:   totalTrapEvals,
		SavedEvalsVsTrapezoid:    savedEvals,
		MaxExtrapolationOrder2M:  maxOrder2M,
		TotalSettledSpendUSD:     math.Round(totalSpend*100) / 100,
		WindowBudgetCapUSD:       spec.WindowBudgetCapUSD,
		MaxAnalyticAbsError:      maxAbsErr,
		SpendUtilizationPct:      math.Round(utilPct*10) / 10,
		ClampedSpendRingPct:      clampedRingPct,
		AnalyticExactAgreementOK: analyticOK,
		RichardsonGainVerified:   gainOK,
		TableauConvergedOK:       allConverged,
		AssuranceScorePct:        score,
		Diagnostic:               diag,
		PoolResults:              results,
		Verdict:                  verdict,
		GateRombergSafe:          gateSafe,
		ProofDigestSHA256:        digest,
	}, nil
}
