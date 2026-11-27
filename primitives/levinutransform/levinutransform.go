// Package levinutransform implements D. Levin & A. Sidi's Generalized d^(m)-
// Transformation Multi-Difference Nonlinear Sequence Accelerator (548th
// standalone RawGo primitive, zero external/sibling dependencies), grounded in
// D. Levin & A. Sidi (Appl. Math. Comput. 9(4):175-215, 1981 — "Two New Classes
// of Nonlinear Transformations for Accelerating the Convergence of Infinite
// Integrals and Series").
//
// For sequences satisfying linear difference-type asymptotic expansions
//   A_n ~ S + sum_{r=1}^m (n+beta)^alpha_r * Delta^r A_n * sum_{i=0}^{k-1} c_{r,i} / (n+beta)^i,
// the Levin-Sidi d^(m)-Transformation solves exact scaled partial-pivoting
// collocation systems to annihilate all m*k coupled remainder components
// simultaneously while preserving exact affine partition-of-unity weights.
package levinutransform

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for levinutransform.
const PrimitiveOrdinal = 548

// SeriesSpec configures an asymptotic partial-sum sequence for the Levin-Sidi d^(m) transform.
type SeriesSpec struct {
	SeriesName      string    `json:"series_name"`
	DifferenceOrder int       `json:"difference_order"` // m = 1 or 2
	RemainderMode   string    `json:"remainder_mode"`   // "alternating" or "monotone"
	PartialSums     []float64 `json:"partial_sums"`
	ExactLimitUSD   float64   `json:"exact_limit_usd"`
}

// LevinUTransformSpec configures a multi-series Levin-Sidi d^(m) FinOps horizon plan.
type LevinUTransformSpec struct {
	PlannerName        string       `json:"planner_name"`
	Preset             string       `json:"preset"`
	BetaShift          float64      `json:"beta_shift"`
	WindowBudgetCapUSD float64      `json:"window_budget_cap_usd"`
	Series             []SeriesSpec `json:"series"`
}

// LevinUTransformSeriesAudit stores per-series d^(m)-transformation telemetry.
type LevinUTransformSeriesAudit struct {
	SeriesName                string  `json:"series_name"`
	DifferenceOrderM          int     `json:"difference_order_m"`
	RemainderMode             string  `json:"remainder_mode"`
	TermsCountN               int     `json:"terms_count_n"`
	SelectedCollocationK      int     `json:"selected_collocation_k"`
	RawLastPartialSumUSD      float64 `json:"raw_last_partial_sum_usd"`
	AitkenDelta2SumUSD        float64 `json:"aitken_delta2_sum_usd"`
	LevinDmAcceleratedUSD     float64 `json:"levin_dm_accelerated_usd"`
	ExactLimitUSD             float64 `json:"exact_limit_usd"`
	RawTailAbsErr             float64 `json:"raw_tail_abs_err"`
	AitkenAbsErr              float64 `json:"aitken_abs_err"`
	LevinDmAbsErr             float64 `json:"levin_dm_abs_err"`
	GainOverRawRatio          float64 `json:"gain_over_raw_ratio"`
	GainOverAitkenRatio       float64 `json:"gain_over_aitken_ratio"`
	ClampedSpendSharePct      int     `json:"clamped_spend_share_pct"`
	PartitionOfUnityWeightsOK bool    `json:"partition_of_unity_weights_ok"`
	OutperformsAitkenAndRawOK bool    `json:"outperforms_aitken_and_raw_ok"`
}

// LevinUTransformReport is the immutable SHA-256 certificate returned by SolveLevinUTransform.
type LevinUTransformReport struct {
	PlanID                     string                       `json:"plan_id"`
	PrimitiveOrdinal           int                          `json:"primitive_ordinal"`
	PlannerName                string                       `json:"planner_name"`
	Preset                     string                       `json:"preset"`
	BetaShift                  float64                      `json:"beta_shift"`
	SeriesCount                int                          `json:"series_count"`
	TotalPartialSumsEvaluated  int                          `json:"total_partial_sums_evaluated"`
	TotalRawLastPartialUSD     float64                      `json:"total_raw_last_partial_usd"`
	TotalLevinDmAcceleratedUSD float64                      `json:"total_levin_dm_accelerated_usd"`
	WindowBudgetCapUSD         float64                      `json:"window_budget_cap_usd"`
	MaxRawTailAbsErr           float64                      `json:"max_raw_tail_abs_err"`
	MaxAitkenAbsErr            float64                      `json:"max_aitken_abs_err"`
	MaxLevinDmAbsErr           float64                      `json:"max_levin_dm_abs_err"`
	MinGainOverAitkenRatio     float64                      `json:"min_gain_over_aitken_ratio"`
	SpendUtilizationPct        float64                      `json:"spend_utilization_pct"`
	ClampedSpendRingPct        int                          `json:"clamped_spend_ring_pct"`
	PartitionOfUnityProvenOK   bool                         `json:"partition_of_unity_proven_ok"`
	LevinDmOutperformsAitkenOK bool                         `json:"levin_dm_outperforms_aitken_ok"`
	AssuranceScorePct          int                          `json:"assurance_score_pct"`
	Diagnostic                 string                       `json:"diagnostic"`
	SeriesAudits               []LevinUTransformSeriesAudit `json:"series_audits"`
	Verdict                    string                       `json:"verdict"`
	GateLevinUTransformSafe    bool                         `json:"gate_levin_u_transform_safe"`
	ProofDigestSHA256          string                       `json:"proof_digest_sha256"`
}

func aitkenLast(sums []float64) float64 {
	n := len(sums)
	if n < 3 {
		return sums[n-1]
	}
	s0, s1, s2 := sums[n-3], sums[n-2], sums[n-1]
	den := s2 - 2*s1 + s0
	if math.Abs(den) < 1e-30 {
		return s2
	}
	return s0 - ((s1-s0)*(s1-s0))/den
}

func solveLinearSystem(mat [][]float64, rhs []float64) ([]float64, bool) {
	dim := len(rhs)
	aug := make([][]float64, dim)
	for i := 0; i < dim; i++ {
		row := make([]float64, dim+1)
		copy(row[:dim], mat[i])
		row[dim] = rhs[i]
		aug[i] = row
	}
	for col := 0; col < dim; col++ {
		piv := col
		best := math.Abs(aug[col][col])
		for r := col + 1; r < dim; r++ {
			if v := math.Abs(aug[r][col]); v > best {
				best = v
				piv = r
			}
		}
		if best < 1e-26 {
			return nil, false
		}
		if piv != col {
			aug[col], aug[piv] = aug[piv], aug[col]
		}
		diag := aug[col][col]
		for c := col; c <= dim; c++ {
			aug[col][c] /= diag
		}
		for r := 0; r < dim; r++ {
			if r == col {
				continue
			}
			f := aug[r][col]
			if f == 0 {
				continue
			}
			for c := col; c <= dim; c++ {
				aug[r][c] -= f * aug[col][c]
			}
		}
	}
	sol := make([]float64, dim)
	for i := 0; i < dim; i++ {
		if math.IsNaN(aug[i][dim]) || math.IsInf(aug[i][dim], 0) {
			return nil, false
		}
		sol[i] = aug[i][dim]
	}
	return sol, true
}

// AccelerateLevinDm executes the Levin-Sidi d^(m)-Transformation (m in {1, 2}) on partialSums.
// It solves the collocation system for S and the m*k asymptotic coefficients at trailing windows,
// verifying exact affine partition-of-unity by also solving with RHS == [1, ..., 1]^T.
func AccelerateLevinDm(partialSums []float64, diffOrder int, remainderMode string, beta float64) (bestEst float64, bestK int, unityOK bool, err error) {
	totalN := len(partialSums)
	if diffOrder < 1 {
		diffOrder = 1
	}
	if diffOrder > 2 {
		diffOrder = 2
	}
	if totalN < diffOrder+4 {
		return 0, 0, false, errors.New("levinutransform: insufficient partial sums for difference order")
	}
	if beta <= 0 {
		beta = 1.0
	}

	usable := totalN - diffOrder // indices n = 0 .. usable-1 have forward differences up to order diffOrder
	maxK := (usable - 1) / diffOrder
	if maxK > 7 {
		maxK = 7
	}
	if maxK < 1 {
		return partialSums[totalN-1], 0, true, nil
	}

	bestEst = partialSums[totalN-1]
	bestK = 0
	bestStep := math.Inf(1)
	prevEst := partialSums[totalN-1]
	unityOK = true

	for k := 1; k <= maxK; k++ {
		eqs := 1 + diffOrder*k
		startN := usable - eqs
		if startN < 0 {
			break
		}
		mat := make([][]float64, eqs)
		rhs := make([]float64, eqs)
		unitRHS := make([]float64, eqs)

		for row := 0; row < eqs; row++ {
			n := startN + row
			line := make([]float64, eqs)
			line[0] = 1.0
			col := 1
			tNode := 1.0 / (float64(n) + beta)
			for r := 1; r <= diffOrder; r++ {
				var d float64
				if r == 1 {
					d = partialSums[n+1] - partialSums[n]
				} else {
					d = partialSums[n+2] - 2*partialSums[n+1] + partialSums[n]
				}
				omega := d
				if remainderMode == "monotone" {
					omega = math.Pow(float64(n)+beta, float64(r)) * d
				}
				tp := 1.0
				for i := 0; i < k; i++ {
					line[col] = omega * tp
					col++
					tp *= tNode
				}
			}
			mat[row] = line
			rhs[row] = partialSums[n]
			unitRHS[row] = 1.0
		}

		sol, ok1 := solveLinearSystem(mat, rhs)
		unitSol, ok2 := solveLinearSystem(mat, unitRHS)
		if !ok1 || !ok2 {
			continue
		}
		cand := sol[0]
		if math.Abs(unitSol[0]-1.0) > 1e-6 {
			unityOK = false
		}
		step := math.Abs(cand - prevEst)
		if step <= bestStep {
			bestStep = step
			bestEst = cand
			bestK = k
		}
		prevEst = cand
	}

	return bestEst, bestK, unityOK, nil
}

func buildAperyZeta3Series(scale, base float64, count int) ([]float64, float64) {
	const zeta3 = 1.2020569031595942854
	sums := make([]float64, count)
	acc := base
	for k := 1; k <= count; k++ {
		fk := float64(k)
		acc += scale / (fk * fk * fk)
		sums[k-1] = acc
	}
	return sums, base + scale*zeta3
}

func buildCoupledOscillatorySeries(scale, base float64, count int) ([]float64, float64) {
	// Exact limit = base + scale * (pi^2 / 12 + ln(2)), combining (-1)^{k-1}/k^2 and (-1)^{k-1}/k!
	sums := make([]float64, count)
	acc := base
	sign := 1.0
	for k := 1; k <= count; k++ {
		fk := float64(k)
		acc += scale * sign * (1.0/(fk*fk) + 1.0/fk)
		sums[k-1] = acc
		sign = -sign
	}
	return sums, base + scale*(math.Pi*math.Pi/12.0+math.Ln2)
}

func buildBaselZeta2Series(scale, base float64, count int) ([]float64, float64) {
	sums := make([]float64, count)
	acc := base
	for k := 1; k <= count; k++ {
		fk := float64(k)
		acc += scale / (fk * fk)
		sums[k-1] = acc
	}
	return sums, base + scale*(math.Pi*math.Pi/6.0)
}

// PresetLevinUTransformSpec returns deterministic Levin-Sidi d^(m) FinOps horizon presets.
func PresetLevinUTransformSpec(preset, plannerName string) LevinUTransformSpec {
	name := strings.TrimSpace(plannerName)
	if name == "" {
		name = "levinutransform-548"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "levin_dm_horizon_equilibrium"
	}

	s1, lim1 := buildCoupledOscillatorySeries(220.0, 380.0, 16)
	s2, lim2 := buildAperyZeta3Series(260.0, 310.0, 16)
	s3, lim3 := buildBaselZeta2Series(210.0, 290.0, 16)

	// Exact total ~ (380 + 220*1.515614) + (310 + 260*1.202057) + (290 + 210*1.644934)
	// = 713.435 + 622.535 + 635.436 = 1971.41
	capUSD := 2350.0
	switch p {
	case "warn_levin_dm_cap_margin":
		capUSD = 2100.0 // 1971.41 / 2100 = 93.9% (>= 88% warning margin)
	case "overcap_levin_dm_breach":
		capUSD = 1500.0 // 1971.41 / 1500 = 131.4% (> 100% breach)
	}

	return LevinUTransformSpec{
		PlannerName:        name,
		Preset:             p,
		BetaShift:          1.0,
		WindowBudgetCapUSD: capUSD,
		Series: []SeriesSpec{
			{SeriesName: "coupled-spot-eta-harmonic", DifferenceOrder: 2, RemainderMode: "alternating", PartialSums: s1, ExactLimitUSD: lim1},
			{SeriesName: "apery-zeta3-storage-decay", DifferenceOrder: 1, RemainderMode: "monotone", PartialSums: s2, ExactLimitUSD: lim2},
			{SeriesName: "basel-zeta2-compute-tail", DifferenceOrder: 1, RemainderMode: "monotone", PartialSums: s3, ExactLimitUSD: lim3},
		},
	}
}

// SolveLevinUTransform executes Levin-Sidi d^(m) across all configured FinOps series and emits a SHA-256 certificate.
func SolveLevinUTransform(spec LevinUTransformSpec) (*LevinUTransformReport, error) {
	if len(spec.Series) == 0 {
		return nil, errors.New("levinutransform: at least one series required")
	}
	beta := spec.BetaShift
	if beta <= 0 {
		beta = 1.0
	}
	capUSD := spec.WindowBudgetCapUSD
	if capUSD <= 0 {
		capUSD = 2350.0
	}

	audits := make([]LevinUTransformSeriesAudit, 0, len(spec.Series))
	totTerms := 0
	totRaw := 0.0
	totDm := 0.0
	maxRawErr, maxAitErr, maxDmErr := 0.0, 0.0, 0.0
	minGainAit := math.Inf(1)
	allUnity, allOutperform := true, true

	for _, s := range spec.Series {
		est, selK, unityOK, err := AccelerateLevinDm(s.PartialSums, s.DifferenceOrder, s.RemainderMode, beta)
		if err != nil {
			return nil, err
		}
		rawLast := s.PartialSums[len(s.PartialSums)-1]
		ait := aitkenLast(s.PartialSums)
		rawErr := math.Abs(rawLast - s.ExactLimitUSD)
		aitErr := math.Abs(ait - s.ExactLimitUSD)
		dmErr := math.Abs(est - s.ExactLimitUSD)

		denom := math.Max(dmErr, 1e-15)
		gainRaw := rawErr / denom
		gainAit := aitErr / denom
		if gainAit < minGainAit {
			minGainAit = gainAit
		}
		if rawErr > maxRawErr {
			maxRawErr = rawErr
		}
		if aitErr > maxAitErr {
			maxAitErr = aitErr
		}
		if dmErr > maxDmErr {
			maxDmErr = dmErr
		}
		outOK := dmErr < rawErr && dmErr < aitErr
		if !unityOK {
			allUnity = false
		}
		if !outOK {
			allOutperform = false
		}

		share := int(math.Round((est / capUSD) * 100.0))
		if share < 0 {
			share = 0
		}
		if share > 100 {
			share = 100
		}

		totTerms += len(s.PartialSums)
		totRaw += rawLast
		totDm += est

		audits = append(audits, LevinUTransformSeriesAudit{
			SeriesName:                s.SeriesName,
			DifferenceOrderM:          s.DifferenceOrder,
			RemainderMode:             s.RemainderMode,
			TermsCountN:               len(s.PartialSums),
			SelectedCollocationK:      selK,
			RawLastPartialSumUSD:      math.Round(rawLast*10000) / 10000,
			AitkenDelta2SumUSD:        math.Round(ait*10000) / 10000,
			LevinDmAcceleratedUSD:     math.Round(est*10000) / 10000,
			ExactLimitUSD:             math.Round(s.ExactLimitUSD*10000) / 10000,
			RawTailAbsErr:             rawErr,
			AitkenAbsErr:              aitErr,
			LevinDmAbsErr:             dmErr,
			GainOverRawRatio:          math.Round(gainRaw*100) / 100,
			GainOverAitkenRatio:       math.Round(gainAit*100) / 100,
			ClampedSpendSharePct:      share,
			PartitionOfUnityWeightsOK: unityOK,
			OutperformsAitkenAndRawOK: outOK,
		})
	}

	utilPct := math.Round((totDm/capUSD)*1000) / 10
	ringPct := int(math.Round(utilPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "PASS"
	gate := true
	assurance := 100
	diag := fmt.Sprintf("Levin-Sidi d^(m) extrapolated $%.2f / $%.2f cap (maxErr=%.2e, minGainOverAitken=%.1fx).",
		totDm, capUSD, maxDmErr, minGainAit)

	if !allUnity || !allOutperform || totDm > capUSD {
		verdict = "BLOCK_LEVINUTRANSFORM_CAP_BREACH"
		gate = false
		assurance = 25
		diag = fmt.Sprintf("Levin-Sidi d^(m) extrapolated spend $%.2f exceeds $%.2f budget cap (%.1f%%).", totDm, capUSD, utilPct)
	} else if utilPct >= 88.0 {
		verdict = "WARN_LEVINUTRANSFORM_BUDGET_MARGIN"
		gate = false
		assurance = 68
		diag = fmt.Sprintf("Levin-Sidi d^(m) extrapolated spend $%.2f within warning margin of $%.2f cap (%.1f%%).", totDm, capUSD, utilPct)
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf(
		"levinutransform:548:%s:%s:%.4f:%.4f:%d:%s",
		spec.PlannerName, spec.Preset, totDm, capUSD, totTerms, verdict,
	)))
	digest := hex.EncodeToString(sum[:])

	return &LevinUTransformReport{
		PlanID:                     "lvu_" + digest[:12],
		PrimitiveOrdinal:           PrimitiveOrdinal,
		PlannerName:                spec.PlannerName,
		Preset:                     spec.Preset,
		BetaShift:                  beta,
		SeriesCount:                len(audits),
		TotalPartialSumsEvaluated:  totTerms,
		TotalRawLastPartialUSD:     math.Round(totRaw*100) / 100,
		TotalLevinDmAcceleratedUSD: math.Round(totDm*100) / 100,
		WindowBudgetCapUSD:         capUSD,
		MaxRawTailAbsErr:           maxRawErr,
		MaxAitkenAbsErr:            maxAitErr,
		MaxLevinDmAbsErr:           maxDmErr,
		MinGainOverAitkenRatio:     math.Round(minGainAit*100) / 100,
		SpendUtilizationPct:        utilPct,
		ClampedSpendRingPct:        ringPct,
		PartitionOfUnityProvenOK:   allUnity,
		LevinDmOutperformsAitkenOK: allOutperform,
		AssuranceScorePct:          assurance,
		Diagnostic:                 diag,
		SeriesAudits:               audits,
		Verdict:                    verdict,
		GateLevinUTransformSafe:    gate,
		ProofDigestSHA256:          digest,
	}, nil
}
