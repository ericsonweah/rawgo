// Package homeier implements the 540th MILESTONE standalone RawGo primitive:
// H. H. H. Homeier (Journal of Computational and Applied Mathematics 122(1-2):
// 81-149, 2000, "Scalar Levin-Type Sequence Transformations") iterative
// J-transformation recursive divided-difference nonlinear sequence accelerator
// annihilating inverse-Pochhammer asymptotic tails across both logarithmically
// convergent monotone series (Basel zeta(2), Apery zeta(3)) and alternating/
// divergent series with verified barycentric partition-of-unity weights.
//
// Zero third-party dependencies. Zero sibling RawGo primitive imports.
package homeier

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for homeier (540th Milestone!).
const PrimitiveOrdinal = 540

// ForecastSeriesSpec defines a partial-sum sequence accelerated by Homeier's J-transformation.
type ForecastSeriesSpec struct {
	SeriesName    string    `json:"series_name"`
	RemainderKind string    `json:"remainder_kind"` // "u" ((beta+n)*Delta s_n) or "t" (Delta s_n)
	PartialSums   []float64 `json:"partial_sums"`
	ExactLimitUSD float64   `json:"exact_limit_usd"`
}

// HomeierSpec configures a 540th-milestone Homeier (2000) J-transformation FinOps plan.
type HomeierSpec struct {
	PlannerName        string               `json:"planner_name"`
	Preset             string               `json:"preset"`
	BetaShift          float64              `json:"beta_shift"`
	WindowBudgetCapUSD float64              `json:"window_budget_cap_usd"`
	Series             []ForecastSeriesSpec `json:"series"`
}

// HomeierSeriesAudit records iterative J-table convergence vs Aitken Delta^2 and raw partial sums.
type HomeierSeriesAudit struct {
	SeriesName                string  `json:"series_name"`
	RemainderKind             string  `json:"remainder_kind"`
	TermsCountM               int     `json:"terms_count_m"`
	SelectedOrderK            int     `json:"selected_order_k"`
	RawLastPartialSumUSD      float64 `json:"raw_last_partial_sum_usd"`
	AitkenDelta2SumUSD        float64 `json:"aitken_delta2_sum_usd"`
	HomeierJAcceleratedUSD    float64 `json:"homeier_j_accelerated_usd"`
	ExactLimitUSD             float64 `json:"exact_limit_usd"`
	RawTailAbsErr             float64 `json:"raw_tail_abs_err"`
	AitkenAbsErr              float64 `json:"aitken_abs_err"`
	HomeierJAbsErr            float64 `json:"homeier_j_abs_err"`
	GainOverRawRatio          float64 `json:"gain_over_raw_ratio"`
	GainOverAitkenRatio       float64 `json:"gain_over_aitken_ratio"`
	ClampedSpendSharePct      int     `json:"clamped_spend_share_pct"`
	BarycentricUnityWeightsOK bool    `json:"barycentric_unity_weights_ok"`
	OutperformsAitkenAndRawOK bool    `json:"outperforms_aitken_and_raw_ok"`
}

// HomeierReport is the auditable mathematical proof artifact for the 540th Milestone primitive.
type HomeierReport struct {
	PlanID                      string               `json:"plan_id"`
	PrimitiveOrdinal            int                  `json:"primitive_ordinal"`
	PlannerName                 string               `json:"planner_name"`
	Preset                      string               `json:"preset"`
	BetaShift                   float64              `json:"beta_shift"`
	SeriesCount                 int                  `json:"series_count"`
	TotalPartialSumsEvaluated   int                  `json:"total_partial_sums_evaluated"`
	TotalRawLastPartialUSD      float64              `json:"total_raw_last_partial_usd"`
	TotalHomeierJAcceleratedUSD float64              `json:"total_homeier_j_accelerated_usd"`
	WindowBudgetCapUSD          float64              `json:"window_budget_cap_usd"`
	MaxRawTailAbsErr            float64              `json:"max_raw_tail_abs_err"`
	MaxAitkenAbsErr             float64              `json:"max_aitken_abs_err"`
	MaxHomeierJAbsErr           float64              `json:"max_homeier_j_abs_err"`
	MinGainOverAitkenRatio      float64              `json:"min_gain_over_aitken_ratio"`
	SpendUtilizationPct         float64              `json:"spend_utilization_pct"`
	ClampedSpendRingPct         int                  `json:"clamped_spend_ring_pct"`
	AssuranceScorePct           int                  `json:"assurance_score_pct"`
	BarycentricUnityProvenOK    bool                 `json:"barycentric_unity_proven_ok"`
	HomeierOutperformsAitkenOK  bool                 `json:"homeier_outperforms_aitken_ok"`
	Diagnostic                  string               `json:"diagnostic"`
	SeriesAudits                []HomeierSeriesAudit `json:"series_audits"`
	Verdict                     string               `json:"verdict"`
	GateHomeierSafe             bool                 `json:"gate_homeier_safe"`
	ProofDigestSHA256           string               `json:"proof_digest_sha256"`
}

// AccelerateHomeierJ executes Homeier's (2000) iterative J-transformation triangular recurrence:
//   N_n^{(0)} = s_n / omega_n,  D_n^{(0)} = 1 / omega_n
//   X_n^{(k)} = ((beta + n + 2k - 2)*(beta + n + 2k - 1) / k) * (X_{n+1}^{(k-1)} - X_n^{(k-1)})
// simultaneously tracking the linear operator weights on s_0..s_{m-2} to verify exact
// barycentric partition-of-unity sum_j w_j / D == 1.0!
func AccelerateHomeierJ(s []float64, beta float64, remainderKind string) (bestEst, aitkenEst, rawEst float64, bestOrder int, unityOK bool, err error) {
	m := len(s)
	if m < 5 {
		return 0, 0, 0, 0, false, errors.New("homeier: at least 5 partial sums are required")
	}
	if beta <= 0 {
		beta = 1.0
	}
	rawEst = s[m-1]

	// Aitken Delta^2 on last 3 partial sums
	s0, s1, s2 := s[m-3], s[m-2], s[m-1]
	d0 := s1 - s0
	d1 := s2 - s1
	dd := d1 - d0
	if math.Abs(dd) > 1e-30 {
		aitkenEst = s0 - (d0*d0)/dd
	} else {
		aitkenEst = rawEst
	}

	nBase := m - 1 // omega_0..omega_{nBase-1} from Delta s_n = s[n+1] - s[n]
	num := make([]float64, nBase)
	den := make([]float64, nBase)
	weights := make([][]float64, nBase)

	kind := strings.ToLower(strings.TrimSpace(remainderKind))
	for n := 0; n < nBase; n++ {
		ds := s[n+1] - s[n]
		if math.Abs(ds) < 1e-300 {
			ds = 1e-300
		}
		omega := ds
		if kind != "t" {
			// u-type remainder estimate: (beta + n + 1) * Delta s_n (annihilates 1/(beta+n)^j cleanly!)
			omega = (beta + float64(n) + 1.0) * ds
		}
		invW := 1.0 / omega
		num[n] = s[n] * invW
		den[n] = invW
		wRow := make([]float64, nBase)
		wRow[n] = invW
		weights[n] = wRow
	}

	bestEst = rawEst
	bestStepDiff := math.MaxFloat64
	prevEst := s[nBase-1]
	unityOK = true

	maxK := nBase - 1
	if maxK > 12 {
		maxK = 12
	}

	for k := 1; k <= maxK; k++ {
		curLen := nBase - k
		kf := float64(k)
		for n := 0; n < curLen; n++ {
			scale := ((beta + float64(n) + 2.0*kf - 2.0) * (beta + float64(n) + 2.0*kf - 1.0)) / kf
			num[n] = scale * (num[n+1] - num[n])
			den[n] = scale * (den[n+1] - den[n])
			for j := 0; j < nBase; j++ {
				weights[n][j] = scale * (weights[n+1][j] - weights[n][j])
			}
		}

		idx := curLen - 1
		if math.Abs(den[idx]) < 1e-280 || math.IsNaN(num[idx]) || math.IsNaN(den[idx]) {
			continue
		}
		cand := num[idx] / den[idx]
		if math.IsNaN(cand) || math.IsInf(cand, 0) {
			continue
		}

		// Verify barycentric partition of unity at (k, idx): sum_j weights[idx][j] / den[idx] == 1.0
		wSum := 0.0
		for j := 0; j < nBase; j++ {
			wSum += weights[idx][j] / den[idx]
		}
		if math.Abs(wSum-1.0) > 1e-7 {
			unityOK = false
		}

		step := math.Abs(cand - prevEst)
		if k >= 2 && step <= bestStepDiff {
			bestStepDiff = step
			bestEst = cand
			bestOrder = k
		} else if bestOrder == 0 {
			bestEst = cand
			bestOrder = k
		}
		prevEst = cand
	}

	return bestEst, aitkenEst, rawEst, bestOrder, unityOK, nil
}

// PresetHomeierSpec returns deterministic 540th-milestone FinOps presets
// ("homeier_j_horizon_equilibrium", "warn_homeier_j_cap_margin", "overcap_homeier_j_breach").
func PresetHomeierSpec(preset, plannerName string) HomeierSpec {
	name := strings.TrimSpace(plannerName)
	if name == "" {
		name = "homeier-j-milestone-540"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "homeier_j_horizon_equilibrium"
	}

	const mTerms = 14
	const zeta3 = 1.2020569031595942

	scaleFactor := 1.0
	capUSD := 1250.0
	switch p {
	case "warn_homeier_j_cap_margin":
		scaleFactor = 1.22
	case "overcap_homeier_j_breach":
		scaleFactor = 1.52
	default:
		p = "homeier_j_horizon_equilibrium"
	}

	// 1. Monotone Basel zeta(2) = sum_{j=1}^infty 1/j^2 = pi^2/6 (logarithmic convergence where Aitken stagnates!)
	bBase, bScale := 140.0*scaleFactor, 180.0*scaleFactor
	baselSums := make([]float64, mTerms)
	acc := 0.0
	for j := 1; j <= mTerms; j++ {
		jf := float64(j)
		acc += 1.0 / (jf * jf)
		baselSums[j-1] = bBase + bScale*acc
	}

	// 2. Monotone Apery zeta(3) = sum_{j=1}^infty 1/j^3 = 1.2020569031595942...
	aBase, aScale := 120.0*scaleFactor, 160.0*scaleFactor
	aperySums := make([]float64, mTerms)
	acc = 0.0
	for j := 1; j <= mTerms; j++ {
		jf := float64(j)
		acc += 1.0 / (jf * jf * jf)
		aperySums[j-1] = aBase + aScale*acc
	}

	// 3. Alternating harmonic credit schedule sum_{j=1}^infty (-1)^{j-1}/j = ln(2)
	lBase, lScale := 110.0*scaleFactor, 190.0*scaleFactor
	ln2Sums := make([]float64, mTerms)
	acc = 0.0
	sign := 1.0
	for j := 1; j <= mTerms; j++ {
		acc += sign / float64(j)
		sign = -sign
		ln2Sums[j-1] = lBase + lScale*acc
	}

	return HomeierSpec{
		PlannerName:        name,
		Preset:             p,
		BetaShift:          1.0,
		WindowBudgetCapUSD: capUSD,
		Series: []ForecastSeriesSpec{
			{
				SeriesName:    "compute-basel-zeta2-tail",
				RemainderKind: "u",
				PartialSums:   baselSums,
				ExactLimitUSD: bBase + bScale*(math.Pi*math.Pi/6.0),
			},
			{
				SeriesName:    "storage-apery-zeta3-tail",
				RemainderKind: "u",
				PartialSums:   aperySums,
				ExactLimitUSD: aBase + aScale*zeta3,
			},
			{
				SeriesName:    "egress-alternating-ln2-credits",
				RemainderKind: "t",
				PartialSums:   ln2Sums,
				ExactLimitUSD: lBase + lScale*math.Ln2,
			},
		},
	}
}

// SolveHomeier executes the 540th Milestone Homeier (2000) iterative J-transformation FinOps solver.
func SolveHomeier(spec HomeierSpec) (*HomeierReport, error) {
	name := strings.TrimSpace(spec.PlannerName)
	if name == "" {
		name = "homeier-j-milestone-540"
	}
	if len(spec.Series) == 0 {
		return nil, errors.New("homeier: at least one series is required")
	}
	beta := spec.BetaShift
	if beta <= 0 {
		beta = 1.0
	}
	capUSD := spec.WindowBudgetCapUSD
	if capUSD <= 0 {
		capUSD = 1250.0
	}

	audits := make([]HomeierSeriesAudit, 0, len(spec.Series))
	totalTerms := 0
	totalRaw := 0.0
	totalHomeier := 0.0
	maxRawErr := 0.0
	maxAitkenErr := 0.0
	maxHomeierErr := 0.0
	minGainAitken := math.MaxFloat64

	allUnityOK := true
	allBeatAitkenOK := true

	for _, sr := range spec.Series {
		hUSD, aUSD, rUSD, ordK, unityOK, err := AccelerateHomeierJ(sr.PartialSums, beta, sr.RemainderKind)
		if err != nil {
			return nil, fmt.Errorf("series %s: %w", sr.SeriesName, err)
		}
		rawErr := math.Abs(rUSD - sr.ExactLimitUSD)
		aitkenErr := math.Abs(aUSD - sr.ExactLimitUSD)
		homeierErr := math.Abs(hUSD - sr.ExactLimitUSD)

		denom := homeierErr
		if denom < 1e-15 {
			denom = 1e-15
		}
		gainRaw := rawErr / denom
		gainAitken := aitkenErr / denom
		if gainAitken < minGainAitken {
			minGainAitken = gainAitken
		}

		beats := homeierErr < aitkenErr && homeierErr < rawErr
		if !unityOK {
			allUnityOK = false
		}
		if !beats {
			allBeatAitkenOK = false
		}

		totalTerms += len(sr.PartialSums)
		totalRaw += rUSD
		totalHomeier += hUSD
		if rawErr > maxRawErr {
			maxRawErr = rawErr
		}
		if aitkenErr > maxAitkenErr {
			maxAitkenErr = aitkenErr
		}
		if homeierErr > maxHomeierErr {
			maxHomeierErr = homeierErr
		}

		audits = append(audits, HomeierSeriesAudit{
			SeriesName:                sr.SeriesName,
			RemainderKind:             sr.RemainderKind,
			TermsCountM:               len(sr.PartialSums),
			SelectedOrderK:            ordK,
			RawLastPartialSumUSD:      rUSD,
			AitkenDelta2SumUSD:        aUSD,
			HomeierJAcceleratedUSD:    hUSD,
			ExactLimitUSD:             sr.ExactLimitUSD,
			RawTailAbsErr:             rawErr,
			AitkenAbsErr:              aitkenErr,
			HomeierJAbsErr:            homeierErr,
			GainOverRawRatio:          gainRaw,
			GainOverAitkenRatio:       gainAitken,
			BarycentricUnityWeightsOK: unityOK,
			OutperformsAitkenAndRawOK: beats,
		})
	}

	for i := range audits {
		share := 0
		if totalHomeier > 0 {
			share = int((audits[i].HomeierJAcceleratedUSD/totalHomeier)*100.0 + 0.5)
		}
		if share < 0 {
			share = 0
		}
		if share > 100 {
			share = 100
		}
		audits[i].ClampedSpendSharePct = share
	}

	utilPct := (totalHomeier / capUSD) * 100.0
	clampedRing := int(utilPct + 0.5)
	if clampedRing < 0 {
		clampedRing = 0
	}
	if clampedRing > 100 {
		clampedRing = 100
	}

	verdict := "PASS"
	gateSafe := true
	assurance := 100
	diag := fmt.Sprintf("Homeier J-Transform (540th Milestone!) settled $%.2f/$%.2f (maxErr=%.2e vs Aitken $%.2e, %.0fx sharper).",
		totalHomeier, capUSD, maxHomeierErr, maxAitkenErr, minGainAitken)

	if !allUnityOK || !allBeatAitkenOK {
		verdict = "BLOCK_HOMEIER_INVARIANT_FAULT"
		gateSafe = false
		assurance = 0
		diag = "Homeier J-transformation barycentric unity or Aitken dominance invariant failed."
	} else if totalHomeier > capUSD {
		verdict = "BLOCK_HOMEIER_CAP_BREACH"
		gateSafe = false
		assurance = 22
		diag = fmt.Sprintf("Homeier J-Transform (540th) settled spend $%.2f exceeds $%.2f cap (%.1f%%).",
			totalHomeier, capUSD, utilPct)
	} else if utilPct >= 85.0 {
		verdict = "WARN_HOMEIER_BUDGET_MARGIN"
		gateSafe = true
		assurance = 76
		diag = fmt.Sprintf("Homeier J-Transform (540th) settled spend $%.2f within 15%% margin of $%.2f cap (%.1f%%).",
			totalHomeier, capUSD, utilPct)
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf(
		"homeier:540|%s|%s|%d|%.6f|%.2e|%s",
		name, spec.Preset, totalTerms, totalHomeier, maxHomeierErr, verdict,
	)))
	digest := hex.EncodeToString(sum[:])

	return &HomeierReport{
		PlanID:                      "hmr_" + digest[:12],
		PrimitiveOrdinal:            PrimitiveOrdinal,
		PlannerName:                 name,
		Preset:                      spec.Preset,
		BetaShift:                   beta,
		SeriesCount:                 len(audits),
		TotalPartialSumsEvaluated:   totalTerms,
		TotalRawLastPartialUSD:      totalRaw,
		TotalHomeierJAcceleratedUSD: totalHomeier,
		WindowBudgetCapUSD:          capUSD,
		MaxRawTailAbsErr:            maxRawErr,
		MaxAitkenAbsErr:             maxAitkenErr,
		MaxHomeierJAbsErr:           maxHomeierErr,
		MinGainOverAitkenRatio:      minGainAitken,
		SpendUtilizationPct:         utilPct,
		ClampedSpendRingPct:         clampedRing,
		AssuranceScorePct:           assurance,
		BarycentricUnityProvenOK:    allUnityOK,
		HomeierOutperformsAitkenOK:  allBeatAitkenOK,
		Diagnostic:                  diag,
		SeriesAudits:                audits,
		Verdict:                     verdict,
		GateHomeierSafe:             gateSafe,
		ProofDigestSHA256:           digest,
	}, nil
}
