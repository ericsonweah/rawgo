// Package aitken implements Aitken's (1926) Delta^2 sequence extrapolation and
// Wynn's (1956, MTAC 10:91-96) scalar epsilon-algorithm (Shanks transformation)
// for accelerating slowly contractive cloud commitment tariff fixed-point sequences.
package aitken

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// AitkenPoolSpec defines one regional commitment pool's contractive fixed-point map x = G(x).
type AitkenPoolSpec struct {
	PoolName          string  `json:"pool_name"`
	InitialGuess      float64 `json:"initial_guess"`
	TargetEquilibrium float64 `json:"target_equilibrium"`
	ContractionRho    float64 `json:"contraction_rho"`
	NonlinearGain     float64 `json:"nonlinear_gain"`
	UnitRateUSD       float64 `json:"unit_rate_usd"`
}

// AitkenSpec configures a multi-pool Aitken Delta^2 & Wynn epsilon-table optimization run.
type AitkenSpec struct {
	SolverName            string           `json:"solver_name"`
	Preset                string           `json:"preset"`
	HourlyBudgetCapUSD    float64          `json:"hourly_budget_cap_usd"`
	FixedPointTolerance   float64          `json:"fixed_point_tolerance"`
	MaxSequenceTerms      int              `json:"max_sequence_terms"`
	Pools                 []AitkenPoolSpec `json:"pools"`
}

// AitkenPoolResult records one pool's Wynn-Aitken extrapolated fixed point vs raw Picard sequence.
type AitkenPoolResult struct {
	PoolName                string  `json:"pool_name"`
	EquilibriumUnits        float64 `json:"equilibrium_units"`
	OptimalSpendUSD         float64 `json:"optimal_spend_usd"`
	FixedPointResidualAbs   float64 `json:"fixed_point_residual_abs"`
	WynnEvenOrderUsed       int     `json:"wynn_even_order_used"`
	ExtrapolatedTermsUsed   int     `json:"extrapolated_terms_used"`
	RawPicardTermsNeeded    int     `json:"raw_picard_terms_needed"`
	ClampedSpendSharePct    int     `json:"clamped_spend_share_pct"`
}

// AitkenReport summarizes an Aitken Delta^2 & Wynn epsilon-table fixed-point tariff plan.
type AitkenReport struct {
	PlanID                    string             `json:"plan_id"`
	SolverName                string             `json:"solver_name"`
	Preset                    string             `json:"preset"`
	PoolsCount                int                `json:"pools_count"`
	TotalExtrapolatedTerms    int                `json:"total_extrapolated_terms"`
	TotalRawPicardTerms       int                `json:"total_raw_picard_terms"`
	SavedTermsVsPicard        int                `json:"saved_terms_vs_picard"`
	MaxWynnEvenColumnOrder    int                `json:"max_wynn_even_column_order"`
	TotalEquilibriumSpendUSD  float64            `json:"total_equilibrium_spend_usd"`
	HourlyBudgetCapUSD        float64            `json:"hourly_budget_cap_usd"`
	MaxFixedPointResidualAbs  float64            `json:"max_fixed_point_residual_abs"`
	SpendUtilizationPct       float64            `json:"spend_utilization_pct"`
	ClampedSpendRingPct       int                `json:"clamped_spend_ring_pct"`
	WynnCol2MatchesAitkenOK   bool               `json:"wynn_col2_matches_aitken_ok"`
	ExtrapolationGainVerified bool               `json:"extrapolation_gain_verified"`
	FixedPointConvergedOK     bool               `json:"fixed_point_converged_ok"`
	AssuranceScorePct         int                `json:"assurance_score_pct"`
	Diagnostic                string             `json:"diagnostic"`
	PoolResults               []AitkenPoolResult `json:"pool_results"`
	Verdict                   string             `json:"verdict"`
	GateAitkenSafe            bool               `json:"gate_aitken_safe"`
	ProofDigestSHA256         string             `json:"proof_digest_sha256"`
}

// PresetAitkenSpec returns one of three deterministic 4-pool fixed-point tariff portfolios.
func PresetAitkenSpec(preset, solverName string) AitkenSpec {
	name := strings.TrimSpace(solverName)
	if name == "" {
		name = "aitken-wynn-epsilon-v59"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_aitken_wynn_epsilon_optimal"
	}

	switch p {
	case "slow_contraction_near_spectral_radius_one_warn":
		// Sluggish contraction rho ~ 0.90 near spectral radius 1 (raw Picard takes 200+ steps!)
		// accelerated cleanly via Wynn's rhombus epsilon-table, landing at ~$602.5/hr vs $670/hr cap (89.9% warn).
		return AitkenSpec{
			SolverName:          name,
			Preset:              p,
			HourlyBudgetCapUSD:  670.0,
			FixedPointTolerance: 1e-11,
			MaxSequenceTerms:    28,
			Pools: []AitkenPoolSpec{
				{PoolName: "us-east-compute", InitialGuess: 14.0, TargetEquilibrium: 47.0, ContractionRho: 0.90, NonlinearGain: 0.08, UnitRateUSD: 4.15},
				{PoolName: "eu-west-gpu", InitialGuess: 10.0, TargetEquilibrium: 35.5, ContractionRho: 0.91, NonlinearGain: 0.07, UnitRateUSD: 5.20},
				{PoolName: "ap-south-nvme", InitialGuess: 12.0, TargetEquilibrium: 42.5, ContractionRho: 0.89, NonlinearGain: 0.08, UnitRateUSD: 3.10},
				{PoolName: "us-west-egress", InitialGuess: 9.0, TargetEquilibrium: 32.0, ContractionRho: 0.90, NonlinearGain: 0.07, UnitRateUSD: 2.85},
			},
		}

	case "divergent_or_surge_fixed_point_cap_breach":
		// Surge commitment demand pushes fixed-point spend to ~$726/hr above $560/hr budget cap.
		return AitkenSpec{
			SolverName:          name,
			Preset:              p,
			HourlyBudgetCapUSD:  560.0,
			FixedPointTolerance: 1e-11,
			MaxSequenceTerms:    24,
			Pools: []AitkenPoolSpec{
				{PoolName: "us-east-compute", InitialGuess: 20.0, TargetEquilibrium: 55.0, ContractionRho: 0.76, NonlinearGain: 0.06, UnitRateUSD: 4.25},
				{PoolName: "eu-west-gpu", InitialGuess: 14.0, TargetEquilibrium: 43.0, ContractionRho: 0.78, NonlinearGain: 0.06, UnitRateUSD: 5.45},
				{PoolName: "ap-south-nvme", InitialGuess: 16.0, TargetEquilibrium: 47.0, ContractionRho: 0.75, NonlinearGain: 0.05, UnitRateUSD: 3.15},
				{PoolName: "us-west-egress", InitialGuess: 12.0, TargetEquilibrium: 38.0, ContractionRho: 0.77, NonlinearGain: 0.05, UnitRateUSD: 2.89},
			},
		}

	default:
		// Certified 4-pool tariff clearing (~$457.90/hr vs $670/hr cap = ~68.3%),
		// Wynn-Aitken extrapolates in ~9 sequence terms/pool (~36 total) vs ~480 raw Picard terms!
		return AitkenSpec{
			SolverName:          name,
			Preset:              "certified_aitken_wynn_epsilon_optimal",
			HourlyBudgetCapUSD:  670.0,
			FixedPointTolerance: 1e-11,
			MaxSequenceTerms:    24,
			Pools: []AitkenPoolSpec{
				{PoolName: "us-east-compute", InitialGuess: 12.0, TargetEquilibrium: 36.5, ContractionRho: 0.80, NonlinearGain: 0.06, UnitRateUSD: 4.02},
				{PoolName: "eu-west-gpu", InitialGuess: 9.0, TargetEquilibrium: 28.0, ContractionRho: 0.82, NonlinearGain: 0.06, UnitRateUSD: 4.92},
				{PoolName: "ap-south-nvme", InitialGuess: 11.0, TargetEquilibrium: 33.5, ContractionRho: 0.79, NonlinearGain: 0.05, UnitRateUSD: 2.94},
				{PoolName: "us-west-egress", InitialGuess: 8.0, TargetEquilibrium: 26.0, ContractionRho: 0.81, NonlinearGain: 0.06, UnitRateUSD: 2.88},
			},
		}
	}
}

// fixedPointMap evaluates G(x) = x* + rho*(x - x*) + gain*atan(0.12*(x - x*))
// whose unique fixed point is x* (G(x*) == x*) with asymptotic contraction factor rho + 0.12*gain < 1.
func fixedPointMap(pl AitkenPoolSpec, x float64) float64 {
	dx := x - pl.TargetEquilibrium
	return pl.TargetEquilibrium + pl.ContractionRho*dx + pl.NonlinearGain*math.Atan(0.12*dx)
}

func aitkenDelta2(s0, s1, s2 float64) (float64, bool) {
	denom := s2 - 2.0*s1 + s0
	if math.Abs(denom) < 1e-24 {
		return s2, false
	}
	ds := s1 - s0
	return s0 - (ds*ds)/denom, true
}

// SolveAitkenTariff executes Aitken Delta^2 and Wynn's scalar epsilon-table extrapolation.
func SolveAitkenTariff(spec AitkenSpec) (*AitkenReport, error) {
	name := strings.TrimSpace(spec.SolverName)
	if name == "" {
		return nil, errors.New("aitken: solver_name is required")
	}
	if len(spec.Pools) < 1 {
		return nil, errors.New("aitken: at least 1 pool is required")
	}
	if spec.HourlyBudgetCapUSD <= 0 || spec.FixedPointTolerance <= 0 || spec.MaxSequenceTerms < 5 {
		return nil, errors.New("aitken: invalid budget cap, tolerance, or max_sequence_terms")
	}

	results := make([]AitkenPoolResult, len(spec.Pools))
	totalExtrapTerms := 0
	totalRawTerms := 0
	maxEvenCol := 0
	totalSpend := 0.0
	maxRes := 0.0
	wynnAitkenMatchOK := true
	allConverged := true

	for idx, pl := range spec.Pools {
		if pl.UnitRateUSD <= 0 || math.Abs(pl.ContractionRho) >= 0.995 {
			return nil, fmt.Errorf("aitken: invalid pool %q rate or contraction_rho", pl.PoolName)
		}

		// Build Wynn's rhombus epsilon table incrementally on sequence s_0, s_1, ..., s_m:
		// row[n] stores [eps_0^(n), eps_1^(n), eps_2^(n), ...] along anti-diagonals.
		seq := []float64{pl.InitialGuess}
		epsTable := [][]float64{{pl.InitialGuess}} // epsTable[k] holds column k entries eps_k^(0), eps_k^(1), ...

		bestX := pl.InitialGuess
		bestRes := math.Abs(fixedPointMap(pl, bestX) - bestX)
		bestOrder := 0
		termsUsed := 1

		for m := 1; m < spec.MaxSequenceTerms; m++ {
			sNext := fixedPointMap(pl, seq[len(seq)-1])
			seq = append(seq, sNext)
			termsUsed = len(seq)

			// Column 0: eps_0^(m) = s_m
			epsTable[0] = append(epsTable[0], sNext)

			// Advance Wynn's rhombus rule: eps_{k+1}^(n) = eps_{k-1}^(n+1) + 1 / (eps_k^(n+1) - eps_k^(n))
			// where n = m - k - 1 along the latest anti-diagonal.
			for k := 0; k < m; k++ {
				n := m - k - 1
				if len(epsTable) <= k+1 {
					epsTable = append(epsTable, nil)
				}
				colK := epsTable[k]
				if len(colK) <= n+1 || len(epsTable[k+1]) != n {
					break
				}
				diff := colK[n+1] - colK[n]
				if math.Abs(diff) < 1e-26 {
					break
				}
				prevEven := 0.0 // eps_{-1}^(n+1) == 0
				if k >= 1 {
					if len(epsTable[k-1]) <= n+1 {
						break
					}
					prevEven = epsTable[k-1][n+1]
				}
				val := prevEven + 1.0/diff
				epsTable[k+1] = append(epsTable[k+1], val)

				// Even columns (k+1 is even: 2, 4, 6, ...) are Shanks sequence approximations!
				colOrder := k + 1
				if colOrder%2 == 0 {
					// Cross-check exact algebraic identity: Wynn eps_2^(n) === Aitken Delta^2(s_n, s_{n+1}, s_{n+2})
					if colOrder == 2 && len(epsTable[2]) == 1 && len(seq) >= 3 {
						aitVal, ok := aitkenDelta2(seq[0], seq[1], seq[2])
						if ok && math.Abs(val-aitVal) > 1e-8*math.Max(1.0, math.Abs(aitVal)) {
							wynnAitkenMatchOK = false
						}
					}
					res := math.Abs(fixedPointMap(pl, val) - val)
					if res < bestRes {
						bestRes = res
						bestX = val
						bestOrder = colOrder
						if colOrder > maxEvenCol {
							maxEvenCol = colOrder
						}
					}
				}
			}

			if bestRes <= spec.FixedPointTolerance {
				break
			}
		}

		// Steffensen-style restart polish if ultra-tight tolerance needs 1 extra Aitken triple from bestX
		if bestRes > spec.FixedPointTolerance {
			y0 := bestX
			y1 := fixedPointMap(pl, y0)
			y2 := fixedPointMap(pl, y1)
			termsUsed += 2
			if pol, ok := aitkenDelta2(y0, y1, y2); ok {
				polRes := math.Abs(fixedPointMap(pl, pol) - pol)
				if polRes < bestRes {
					bestX = pol
					bestRes = polRes
					if bestOrder < 2 {
						bestOrder = 2
					}
				}
			}
		}

		if bestRes > maxRes {
			maxRes = bestRes
		}
		if bestRes > math.Max(spec.FixedPointTolerance*100.0, 1e-8) {
			allConverged = false
		}

		// Benchmark against raw unaccelerated Picard iteration s_{k+1} = G(s_k) (capped at 220 terms)
		rx := pl.InitialGuess
		rawTerms := 1
		for k := 0; k < 219; k++ {
			nx := fixedPointMap(pl, rx)
			rawTerms++
			if math.Abs(nx-rx) <= spec.FixedPointTolerance && math.Abs(fixedPointMap(pl, nx)-nx) <= spec.FixedPointTolerance {
				break
			}
			rx = nx
		}

		spend := bestX * pl.UnitRateUSD
		totalSpend += spend
		totalExtrapTerms += termsUsed
		totalRawTerms += rawTerms

		results[idx] = AitkenPoolResult{
			PoolName:              pl.PoolName,
			EquilibriumUnits:      math.Round(bestX*10000) / 10000,
			OptimalSpendUSD:       math.Round(spend*100) / 100,
			FixedPointResidualAbs: bestRes,
			WynnEvenOrderUsed:     bestOrder,
			ExtrapolatedTermsUsed: termsUsed,
			RawPicardTermsNeeded:  rawTerms,
		}
	}

	for i := range results {
		denom := math.Max(1.0, totalSpend)
		results[i].ClampedSpendSharePct = max(0, min(100, int(math.Round(results[i].OptimalSpendUSD*100.0/denom))))
	}

	savedTerms := max(0, totalRawTerms-totalExtrapTerms)
	gainOK := totalExtrapTerms < totalRawTerms && maxEvenCol >= 2
	utilPct := totalSpend * 100.0 / spec.HourlyBudgetCapUSD
	clampedRingPct := max(0, min(100, int(math.Round(utilPct))))

	verdict := "CERTIFIED_AITKEN_WYNN_EPSILON_OPTIMAL"
	gateSafe := true
	score := 100
	var diag string

	if !wynnAitkenMatchOK || !allConverged || totalSpend > spec.HourlyBudgetCapUSD {
		verdict = "VIOLATED_AITKEN_STAGNATION_OR_BUDGET_BREACH"
		gateSafe = false
		score = 24
		diag = fmt.Sprintf("Aitken-Wynn budget or convergence breach on %s: spend=$%.2f/hr vs $%.2f/hr cap (%.1f%%), res=%.2e.",
			name, totalSpend, spec.HourlyBudgetCapUSD, utilPct, maxRes)
	} else if utilPct >= 85.0 {
		verdict = "WARN_AITKEN_SLOW_CONTRACTION_NEAR_CAP"
		gateSafe = true
		score = 86
		diag = fmt.Sprintf("Aitken-Wynn slow-contraction clearing near cap on %s: spend=$%.2f/$%.2f/hr (%.1f%%), %d vs %d Picard terms (eps_%d).",
			name, totalSpend, spec.HourlyBudgetCapUSD, utilPct, totalExtrapTerms, totalRawTerms, maxEvenCol)
	} else {
		diag = fmt.Sprintf("Certified Aitken Delta^2 & Wynn eps_%d clearing on %s: spend=$%.2f/$%.2f/hr (%.1f%%), %d vs %d Picard terms (-%d).",
			maxEvenCol, name, totalSpend, spec.HourlyBudgetCapUSD, utilPct, totalExtrapTerms, totalRawTerms, savedTerms)
	}

	canon := fmt.Sprintf("aitken|v1|%s|%s|%d|%d|%d|%d|%.2f|%.4e|%t|%t|%t|%s",
		name, spec.Preset, len(spec.Pools), totalExtrapTerms, totalRawTerms, maxEvenCol,
		totalSpend, maxRes, wynnAitkenMatchOK, gainOK, allConverged, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &AitkenReport{
		PlanID:                    "ait_" + digest[:12],
		SolverName:                name,
		Preset:                    spec.Preset,
		PoolsCount:                len(spec.Pools),
		TotalExtrapolatedTerms:    totalExtrapTerms,
		TotalRawPicardTerms:       totalRawTerms,
		SavedTermsVsPicard:        savedTerms,
		MaxWynnEvenColumnOrder:    maxEvenCol,
		TotalEquilibriumSpendUSD:  math.Round(totalSpend*100) / 100,
		HourlyBudgetCapUSD:        spec.HourlyBudgetCapUSD,
		MaxFixedPointResidualAbs:  maxRes,
		SpendUtilizationPct:       math.Round(utilPct*10) / 10,
		ClampedSpendRingPct:       clampedRingPct,
		WynnCol2MatchesAitkenOK:   wynnAitkenMatchOK,
		ExtrapolationGainVerified: gainOK,
		FixedPointConvergedOK:     allConverged,
		AssuranceScorePct:         score,
		Diagnostic:                diag,
		PoolResults:               results,
		Verdict:                   verdict,
		GateAitkenSafe:            gateSafe,
		ProofDigestSHA256:         digest,
	}, nil
}
