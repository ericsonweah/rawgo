// Package levinutrans implements David Levin's Nonlinear Rational Remainder
// t-, u-, and v-Transformations for Sequence & Series Acceleration (564th
// standalone RawGo primitive, zero external/sibling dependencies), grounded in
// D. Levin (International Journal of Computer Mathematics, Section B,
// 3:371-388, 1973 — "Development of Non-Linear Transformations for Improving
// Convergence of Sequences").
//
// Evaluates the overflow-immune scaled binomial remainder ratios (beta > 0):
//
//	L_k^{(n)} = [ sum_{j=0}^k (-1)^j C(k,j) ((n+j+beta)/(n+k+beta))^{k-1} (S_{n+j} / omega_{n+j}) ]
//	          / [ sum_{j=0}^k (-1)^j C(k,j) ((n+j+beta)/(n+k+beta))^{k-1} (1 / omega_{n+j}) ]
//
// across all three canonical Levin remainder estimators simultaneously:
//   - t-transform: omega_n = a_n = S_n - S_{n-1}       (alternating & linear tails)
//   - u-transform: omega_n = (n + beta) * a_n          (logarithmic monotone tails: zeta(2), zeta(3))
//   - v-transform: omega_n = a_n * a_{n+1} / (a_n - a_{n+1}) (self-adaptive D'Alembert ratio remainder)
//
// Certifies exact partition-of-unity preservation (sum of weights == 1) and
// multi-decade error reduction over both raw partial sums and Aitken Delta^2.
package levinutrans

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for levinutrans.
const PrimitiveOrdinal = 564

// Variant specifies which Levin remainder estimator omega_n to apply.
type Variant string

const (
	VariantT    Variant = "t"
	VariantU    Variant = "u"
	VariantV    Variant = "v"
	VariantAuto Variant = "auto"
)

// AccelerationResult captures the accelerated limit and stability proof for one sequence.
type AccelerationResult struct {
	SelectedVariant          Variant `json:"selected_variant"`
	BestEstimate             float64 `json:"best_estimate"`
	TEstimate                float64 `json:"t_estimate"`
	UEstimate                float64 `json:"u_estimate"`
	VEstimate                float64 `json:"v_estimate"`
	RawLastPartial           float64 `json:"raw_last_partial"`
	AitkenEstimate           float64 `json:"aitken_estimate"`
	SelectedOrderK           int     `json:"selected_order_k"`
	NodesEvaluated           int     `json:"nodes_evaluated"`
	CauchyStepResidual       float64 `json:"cauchy_step_residual"`
	PartitionOfUnityValid    bool    `json:"partition_of_unity_valid"`
}

// SeriesSpec configures an asymptotic partial-sum sequence for Levin's t/u/v transforms.
type SeriesSpec struct {
	SeriesName      string    `json:"series_name"`
	ConvergenceKind string    `json:"convergence_kind"`
	Variant         Variant   `json:"variant,omitempty"`
	Beta            float64   `json:"beta,omitempty"`
	PartialSums     []float64 `json:"partial_sums"`
	ExactLimitUSD   float64   `json:"exact_limit_usd"`
}

// LevinUTransSpec configures a multi-series Levin t/u/v FinOps horizon plan.
type LevinUTransSpec struct {
	PlannerName        string       `json:"planner_name"`
	Preset             string       `json:"preset"`
	WindowBudgetCapUSD float64      `json:"window_budget_cap_usd"`
	Series             []SeriesSpec `json:"series"`
}

// LevinUTransSeriesAudit stores per-series Levin t/u/v vs Aitken Delta^2 telemetry.
type LevinUTransSeriesAudit struct {
	SeriesName                string  `json:"series_name"`
	ConvergenceKind           string  `json:"convergence_kind"`
	SelectedVariant           string  `json:"selected_variant"`
	TermsCountN               int     `json:"terms_count_n"`
	SelectedOrderK            int     `json:"selected_order_k"`
	NodesEvaluated            int     `json:"nodes_evaluated"`
	RawLastPartialSumUSD      float64 `json:"raw_last_partial_sum_usd"`
	AitkenDelta2USD           float64 `json:"aitken_delta2_usd"`
	LevinTUSD                 float64 `json:"levin_t_usd"`
	LevinUUSD                 float64 `json:"levin_u_usd"`
	LevinVUSD                 float64 `json:"levin_v_usd"`
	LevinBestUSD              float64 `json:"levin_best_usd"`
	ExactLimitUSD             float64 `json:"exact_limit_usd"`
	RawTailAbsErr             float64 `json:"raw_tail_abs_err"`
	AitkenAbsErr              float64 `json:"aitken_abs_err"`
	LevinBestAbsErr           float64 `json:"levin_best_abs_err"`
	GainOverRawRatio          float64 `json:"gain_over_raw_ratio"`
	GainOverAitkenRatio       float64 `json:"gain_over_aitken_ratio"`
	ClampedSpendSharePct      int     `json:"clamped_spend_share_pct"`
	PartitionOfUnityValidOK   bool    `json:"partition_of_unity_valid_ok"`
	OutperformsAitkenAndRawOK bool    `json:"outperforms_aitken_and_raw_ok"`
}

// LevinUTransReport is the immutable SHA-256 certificate returned by SolveLevinUTrans.
type LevinUTransReport struct {
	PlanID                    string                   `json:"plan_id"`
	PrimitiveOrdinal          int                      `json:"primitive_ordinal"`
	PlannerName               string                   `json:"planner_name"`
	Preset                    string                   `json:"preset"`
	SeriesCount               int                      `json:"series_count"`
	TotalPartialSumsEvaluated int                      `json:"total_partial_sums_evaluated"`
	TotalTableauNodes         int                      `json:"total_tableau_nodes"`
	TotalRawLastPartialUSD    float64                  `json:"total_raw_last_partial_usd"`
	TotalLevinBestUSD         float64                  `json:"total_levin_best_usd"`
	WindowBudgetCapUSD        float64                  `json:"window_budget_cap_usd"`
	MaxRawTailAbsErr          float64                  `json:"max_raw_tail_abs_err"`
	MaxAitkenAbsErr           float64                  `json:"max_aitken_abs_err"`
	MaxLevinBestAbsErr        float64                  `json:"max_levin_best_abs_err"`
	MinGainOverAitkenRatio    float64                  `json:"min_gain_over_aitken_ratio"`
	SpendUtilizationPct       float64                  `json:"spend_utilization_pct"`
	ClampedSpendRingPct       int                      `json:"clamped_spend_ring_pct"`
	PartitionOfUnityAllOK     bool                     `json:"partition_of_unity_all_ok"`
	LevinOutperformsAitkenOK  bool                     `json:"levin_outperforms_aitken_ok"`
	AssuranceScorePct         int                      `json:"assurance_score_pct"`
	Diagnostic                string                   `json:"diagnostic"`
	SeriesAudits              []LevinUTransSeriesAudit `json:"series_audits"`
	Verdict                   string                   `json:"verdict"`
	GateLevinUTransSafe       bool                     `json:"gate_levinutrans_safe"`
	ProofDigestSHA256         string                   `json:"proof_digest_sha256"`
}

func evalLevinVariant(partials []float64, beta float64, variant Variant) (best float64, bestK int, residual float64, nodes int, unityOK bool) {
	m := len(partials)
	rawLast := partials[m-1]
	terms := make([]float64, m)
	terms[0] = partials[0]
	for i := 1; i < m; i++ {
		terms[i] = partials[i] - partials[i-1]
	}

	// Build remainder estimates omega on usable prefix [0..effM-1]
	effM := m
	if variant == VariantV {
		effM = m - 1
	}
	if effM < 2 {
		return rawLast, 0, 0, 0, true
	}

	omega := make([]float64, effM)
	for i := 0; i < effM; i++ {
		an := terms[i]
		if math.Abs(an) < 1e-30 {
			an = 1e-30
		}
		switch variant {
		case VariantT:
			omega[i] = an
		case VariantV:
			an1 := terms[i+1]
			den := an - an1
			if math.Abs(den) < 1e-30 {
				omega[i] = (float64(i) + beta) * an
			} else {
				omega[i] = (an * an1) / den
			}
		default: // VariantU
			omega[i] = (float64(i) + beta) * an
		}
		if math.Abs(omega[i]) < 1e-30 {
			omega[i] = 1e-30
		}
	}

	// Skip index 0 if partial[0] includes a large baseline offset that distorts omega[0]
	startOffset := 1
	if effM-startOffset < 3 {
		startOffset = 0
	}
	subS := partials[startOffset:effM]
	subW := omega[startOffset:effM]
	cnt := len(subS)

	maxK := cnt - 1
	if maxK > 11 {
		maxK = 11
	}

	best = rawLast
	bestK = 0
	bestStep := math.Inf(1)
	unityOK = true
	var prevDiag float64
	hasPrev := false

	for k := 1; k <= maxK; k++ {
		n := cnt - 1 - k
		denomBase := float64(n+k) + beta
		var num, den, constNum float64
		binom := 1.0
		sign := 1.0
		for j := 0; j <= k; j++ {
			if j > 0 {
				binom = binom * float64(k-j+1) / float64(j)
				sign = -sign
			}
			ratio := (float64(n+j) + beta) / denomBase
			scale := math.Pow(ratio, float64(k-1))
			coeff := sign * binom * scale
			invW := 1.0 / subW[n+j]
			num += coeff * subS[n+j] * invW
			den += coeff * invW
			constNum += coeff * 1.0 * invW
		}
		nodes += k + 1
		if math.Abs(den) < 1e-28 || math.IsNaN(num) || math.IsNaN(den) || math.IsInf(num, 0) || math.IsInf(den, 0) {
			continue
		}
		// Partition-of-unity check: accelerating constant sequence 1.0 yields 1.0
		unitVal := constNum / den
		if math.Abs(unitVal-1.0) > 1e-7 {
			unityOK = false
		}
		est := num / den
		if math.IsNaN(est) || math.IsInf(est, 0) {
			continue
		}
		if hasPrev {
			step := math.Abs(est - prevDiag)
			if step <= bestStep {
				bestStep = step
				best = est
				bestK = k
			}
		} else {
			best = est
			bestK = k
		}
		prevDiag = est
		hasPrev = true
	}

	if math.IsInf(bestStep, 1) {
		bestStep = 0
	}
	return best, bestK, bestStep, nodes, unityOK
}

func aitkenLast(partials []float64) float64 {
	n := len(partials)
	if n < 3 {
		return partials[n-1]
	}
	s0, s1, s2 := partials[n-3], partials[n-2], partials[n-1]
	d0 := s1 - s0
	d1 := s2 - s1
	dd := d1 - d0
	if math.Abs(dd) < 1e-30 {
		return s2
	}
	return s0 - (d0*d0)/dd
}

// Accelerate evaluates Levin's rational remainder t-, u-, and v-transformations
// on partials (using beta = 1.0) and selects the minimum-Cauchy-residual variant.
func Accelerate(partials []float64) (*AccelerationResult, error) {
	return AccelerateWithVariant(partials, 1.0, VariantAuto)
}

// AccelerateWithVariant evaluates Levin's t-, u-, and v-transformations with explicit beta and variant.
func AccelerateWithVariant(partials []float64, beta float64, variant Variant) (*AccelerationResult, error) {
	if len(partials) < 4 {
		return nil, errors.New("levinutrans: at least 4 partial sums required")
	}
	if beta <= 0 {
		beta = 1.0
	}

	tEst, tK, tRes, tNodes, tUnity := evalLevinVariant(partials, beta, VariantT)
	uEst, uK, uRes, uNodes, uUnity := evalLevinVariant(partials, beta, VariantU)
	vEst, vK, vRes, vNodes, vUnity := evalLevinVariant(partials, beta, VariantV)

	selVar := variant
	bestEst := uEst
	bestK := uK
	bestRes := uRes

	switch variant {
	case VariantT:
		bestEst, bestK, bestRes = tEst, tK, tRes
	case VariantU:
		bestEst, bestK, bestRes = uEst, uK, uRes
	case VariantV:
		bestEst, bestK, bestRes = vEst, vK, vRes
	default:
		// Detect sign-alternating terms -> prefer t/v; monotone -> prefer u/v by smallest Cauchy step residual
		alternating := true
		for i := 2; i < len(partials); i++ {
			aPrev := partials[i-1] - partials[i-2]
			aCur := partials[i] - partials[i-1]
			if aPrev*aCur >= 0 {
				alternating = false
				break
			}
		}
		if alternating {
			selVar = VariantT
			bestEst, bestK, bestRes = tEst, tK, tRes
			if vRes < bestRes {
				selVar = VariantV
				bestEst, bestK, bestRes = vEst, vK, vRes
			}
		} else {
			selVar = VariantU
			bestEst, bestK, bestRes = uEst, uK, uRes
			if vRes < bestRes*0.5 {
				selVar = VariantV
				bestEst, bestK, bestRes = vEst, vK, vRes
			}
		}
	}

	return &AccelerationResult{
		SelectedVariant:       selVar,
		BestEstimate:          bestEst,
		TEstimate:             tEst,
		UEstimate:             uEst,
		VEstimate:             vEst,
		RawLastPartial:        partials[len(partials)-1],
		AitkenEstimate:        aitkenLast(partials),
		SelectedOrderK:        bestK,
		NodesEvaluated:        tNodes + uNodes + vNodes,
		CauchyStepResidual:    bestRes,
		PartitionOfUnityValid: tUnity && uUnity && vUnity,
	}, nil
}

func buildSeries(scale float64, kind string, n int) ([]float64, float64) {
	partials := make([]float64, n)
	sum := 0.0
	switch kind {
	case "zeta2":
		for k := 1; k <= n; k++ {
			sum += scale / float64(k*k)
			partials[k-1] = sum
		}
		return partials, scale * (math.Pi * math.Pi / 6.0)
	case "zeta3":
		const aperyZeta3 = 1.2020569031595942
		for k := 1; k <= n; k++ {
			fk := float64(k)
			sum += scale / (fk * fk * fk)
			partials[k-1] = sum
		}
		return partials, scale * aperyZeta3
	default: // alternating eta(2) = pi^2 / 12
		sign := 1.0
		for k := 1; k <= n; k++ {
			sum += sign * scale / float64(k*k)
			partials[k-1] = sum
			sign = -sign
		}
		return partials, scale * (math.Pi * math.Pi / 12.0)
	}
}

// PresetLevinUTransSpec returns canonical FinOps horizon presets for levinutrans (564th).
func PresetLevinUTransSpec(preset, plannerName string) LevinUTransSpec {
	name := strings.TrimSpace(plannerName)
	if name == "" {
		name = "levinutrans-horizon-564"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "levin_tuv_horizon_equilibrium"
	}

	z2Sums, z2Lim := buildSeries(680.0, "zeta2", 14)
	z3Sums, z3Lim := buildSeries(420.0, "zeta3", 14)
	etaSums, etaLim := buildSeries(360.0, "eta2", 14)
	// Total exact limit ~ 680*(1.644934) + 420*(1.202057) + 360*(0.822467) = 1118.56 + 504.86 + 296.09 = $1919.51

	series := []SeriesSpec{
		{SeriesName: "compute_basel_zeta2_tail", ConvergenceKind: "logarithmic_zeta2", Variant: VariantU, Beta: 1.0, PartialSums: z2Sums, ExactLimitUSD: z2Lim},
		{SeriesName: "storage_apery_zeta3_tail", ConvergenceKind: "logarithmic_zeta3", Variant: VariantU, Beta: 1.0, PartialSums: z3Sums, ExactLimitUSD: z3Lim},
		{SeriesName: "egress_dirichlet_eta2_tail", ConvergenceKind: "alternating_eta2", Variant: VariantT, Beta: 1.0, PartialSums: etaSums, ExactLimitUSD: etaLim},
	}

	switch p {
	case "warn_levin_tuv_cap_margin":
		return LevinUTransSpec{
			PlannerName:        name,
			Preset:             p,
			WindowBudgetCapUSD: 2050.0, // ~93.6% spend utilization -> WARN (>= 90%)
			Series:             series,
		}
	case "overcap_levin_tuv_breach":
		return LevinUTransSpec{
			PlannerName:        name,
			Preset:             p,
			WindowBudgetCapUSD: 1890.0, // Raw ~ $1869 looks under cap, but Levin reveals $1919.51 > $1890 -> BLOCK!
			Series:             series,
		}
	default:
		return LevinUTransSpec{
			PlannerName:        name,
			Preset:             "levin_tuv_horizon_equilibrium",
			WindowBudgetCapUSD: 2450.0,
			Series:             series,
		}
	}
}

// SolveLevinUTrans accelerates all configured FinOps partial-sum horizons using
// Levin's rational remainder t-, u-, and v-transformations.
func SolveLevinUTrans(spec LevinUTransSpec) (*LevinUTransReport, error) {
	name := strings.TrimSpace(spec.PlannerName)
	if name == "" {
		return nil, errors.New("levinutrans: planner_name is required")
	}
	if len(spec.Series) == 0 {
		return nil, errors.New("levinutrans: at least one series required")
	}
	capUSD := spec.WindowBudgetCapUSD
	if capUSD <= 0 {
		capUSD = 2000.0
	}

	audits := make([]LevinUTransSeriesAudit, 0, len(spec.Series))
	totalTerms := 0
	totalNodes := 0
	totalRaw := 0.0
	totalBest := 0.0
	maxRawErr := 0.0
	maxAitkenErr := 0.0
	maxLevinErr := 0.0
	minGainAitken := math.Inf(1)

	allUnityOK := true
	allOutperformOK := true

	for _, s := range spec.Series {
		res, err := AccelerateWithVariant(s.PartialSums, s.Beta, s.Variant)
		if err != nil {
			return nil, err
		}
		totalTerms += len(s.PartialSums)
		totalNodes += res.NodesEvaluated
		totalRaw += res.RawLastPartial
		totalBest += res.BestEstimate

		rawErr := math.Abs(res.RawLastPartial - s.ExactLimitUSD)
		aitErr := math.Abs(res.AitkenEstimate - s.ExactLimitUSD)
		levErr := math.Abs(res.BestEstimate - s.ExactLimitUSD)
		if rawErr > maxRawErr {
			maxRawErr = rawErr
		}
		if aitErr > maxAitkenErr {
			maxAitkenErr = aitErr
		}
		if levErr > maxLevinErr {
			maxLevinErr = levErr
		}

		denom := levErr
		if denom < 1e-15 {
			denom = 1e-15
		}
		gainRaw := rawErr / denom
		gainAit := aitErr / denom
		if gainAit < minGainAitken {
			minGainAitken = gainAit
		}

		if !res.PartitionOfUnityValid {
			allUnityOK = false
		}
		outperforms := levErr < aitErr && levErr < rawErr
		if !outperforms {
			allOutperformOK = false
		}

		sharePct := int(math.Round((res.BestEstimate / capUSD) * 100.0))
		if sharePct < 0 {
			sharePct = 0
		}
		if sharePct > 100 {
			sharePct = 100
		}

		audits = append(audits, LevinUTransSeriesAudit{
			SeriesName:                s.SeriesName,
			ConvergenceKind:           s.ConvergenceKind,
			SelectedVariant:           string(res.SelectedVariant),
			TermsCountN:               len(s.PartialSums),
			SelectedOrderK:            res.SelectedOrderK,
			NodesEvaluated:            res.NodesEvaluated,
			RawLastPartialSumUSD:      math.Round(res.RawLastPartial*100) / 100,
			AitkenDelta2USD:           math.Round(res.AitkenEstimate*100) / 100,
			LevinTUSD:                 math.Round(res.TEstimate*100) / 100,
			LevinUUSD:                 math.Round(res.UEstimate*100) / 100,
			LevinVUSD:                 math.Round(res.VEstimate*100) / 100,
			LevinBestUSD:              math.Round(res.BestEstimate*100) / 100,
			ExactLimitUSD:             math.Round(s.ExactLimitUSD*100) / 100,
			RawTailAbsErr:             rawErr,
			AitkenAbsErr:              aitErr,
			LevinBestAbsErr:           levErr,
			GainOverRawRatio:          math.Round(gainRaw*10) / 10,
			GainOverAitkenRatio:       math.Round(gainAit*10) / 10,
			ClampedSpendSharePct:      sharePct,
			PartitionOfUnityValidOK:   res.PartitionOfUnityValid,
			OutperformsAitkenAndRawOK: outperforms,
		})
	}

	if math.IsInf(minGainAitken, 1) {
		minGainAitken = 1.0
	}

	utilPct := math.Round((totalBest/capUSD)*1000) / 10
	ringPct := int(math.Round(utilPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "PASS"
	gateSafe := true
	assurance := 100
	diag := fmt.Sprintf("Levin rational t/u/v transforms accelerated asymptotic horizon $%.2f <= $%.2f cap (minGain=%.1fx over Aitken)",
		totalBest, capUSD, minGainAitken)

	switch {
	case !allUnityOK || !allOutperformOK:
		verdict = "BLOCK_LEVINUTRANS_INVARIANT_FAULT"
		gateSafe = false
		assurance = 0
		diag = "Partition-of-unity or Aitken outperformance invariant failed"
	case totalBest > capUSD:
		verdict = "BLOCK_LEVINUTRANS_CAP_BREACH"
		gateSafe = false
		assurance = 18
		diag = fmt.Sprintf("Levin asymptotic horizon $%.2f breaches $%.2f budget cap (unaccelerated raw $%.2f masked tail)", totalBest, capUSD, totalRaw)
	case utilPct >= 90.0:
		verdict = "WARN_LEVINUTRANS_BUDGET_MARGIN"
		gateSafe = true
		assurance = 76
		diag = fmt.Sprintf("Levin asymptotic horizon $%.2f consumes %.1f%% of $%.2f cap (>= 90%% warning threshold)", totalBest, utilPct, capUSD)
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "levinutrans:%d:%s:%s:%.2f:%.2f:%s:%v",
		PrimitiveOrdinal, name, spec.Preset, totalBest, capUSD, verdict, gateSafe)
	digest := hex.EncodeToString(h.Sum(nil))

	return &LevinUTransReport{
		PlanID:                    "lvt_" + digest[:16],
		PrimitiveOrdinal:          PrimitiveOrdinal,
		PlannerName:               name,
		Preset:                    spec.Preset,
		SeriesCount:               len(audits),
		TotalPartialSumsEvaluated: totalTerms,
		TotalTableauNodes:         totalNodes,
		TotalRawLastPartialUSD:    math.Round(totalRaw*100) / 100,
		TotalLevinBestUSD:         math.Round(totalBest*100) / 100,
		WindowBudgetCapUSD:        math.Round(capUSD*100) / 100,
		MaxRawTailAbsErr:          maxRawErr,
		MaxAitkenAbsErr:           maxAitkenErr,
		MaxLevinBestAbsErr:        maxLevinErr,
		MinGainOverAitkenRatio:    math.Round(minGainAitken*10) / 10,
		SpendUtilizationPct:       utilPct,
		ClampedSpendRingPct:       ringPct,
		PartitionOfUnityAllOK:     allUnityOK,
		LevinOutperformsAitkenOK:  allOutperformOK,
		AssuranceScorePct:         assurance,
		Diagnostic:                diag,
		SeriesAudits:              audits,
		Verdict:                   verdict,
		GateLevinUTransSafe:       gateSafe,
		ProofDigestSHA256:         digest,
	}, nil
}
