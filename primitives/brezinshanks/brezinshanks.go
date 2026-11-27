// Package brezinshanks implements C. Brezinski's Nonlinear Theta-Algorithm
// (theta_{2k}^{(n)}) Hankel/Shanks Sequence Accelerator (552nd standalone RawGo
// primitive, zero external/sibling dependencies), grounded in C. Brezinski
// (Acceleration de la Convergence en Analyse Numerique, Springer LNM 584, 1977;
// C. Brezinski & M. Redivo Zaglia, Extrapolation Methods, North-Holland, 1991).
//
// Whereas Wynn's epsilon-algorithm / Shanks transformation accelerates linear
// and alternating sequences cleanly yet stagnates on logarithmically convergent
// monotone tails, Brezinski's theta-algorithm inserts a second-difference
// acceleration weight into every even column:
//   theta_{-1}^{(n)} = 0,  theta_0^{(n)} = S_n,
//   theta_{2k+1}^{(n)} = theta_{2k-1}^{(n+1)} + 1 / Delta theta_{2k}^{(n)},
//   theta_{2k+2}^{(n)} = theta_{2k}^{(n+1)} +
//     (Delta theta_{2k}^{(n+1)} * Delta theta_{2k+1}^{(n+1)}) / Delta^2 theta_{2k+1}^{(n)},
// simultaneously accelerating BOTH logarithmically convergent monotone series
// (Basel zeta(2), Apery zeta(3)) AND alternating / linear tails!
package brezinshanks

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for brezinshanks.
const PrimitiveOrdinal = 552

// SeriesSpec configures an asymptotic partial-sum sequence for Brezinski's theta-algorithm.
type SeriesSpec struct {
	SeriesName      string    `json:"series_name"`
	ConvergenceKind string    `json:"convergence_kind"` // "logarithmic_monotone" or "alternating"
	PartialSums     []float64 `json:"partial_sums"`
	ExactLimitUSD   float64   `json:"exact_limit_usd"`
}

// BrezinShanksSpec configures a multi-series Brezinski theta-algorithm FinOps horizon plan.
type BrezinShanksSpec struct {
	PlannerName        string       `json:"planner_name"`
	Preset             string       `json:"preset"`
	WindowBudgetCapUSD float64      `json:"window_budget_cap_usd"`
	Series             []SeriesSpec `json:"series"`
}

// BrezinShanksSeriesAudit stores per-series theta-lozenge vs Shanks/Aitken telemetry.
type BrezinShanksSeriesAudit struct {
	SeriesName                string  `json:"series_name"`
	ConvergenceKind           string  `json:"convergence_kind"`
	TermsCountN               int     `json:"terms_count_n"`
	SelectedEvenColumn2K      int     `json:"selected_even_column_2k"`
	RawLastPartialSumUSD      float64 `json:"raw_last_partial_sum_usd"`
	ShanksAitkenE1USD         float64 `json:"shanks_aitken_e1_usd"`
	BrezinskiThetaUSD         float64 `json:"brezinski_theta_usd"`
	ExactLimitUSD             float64 `json:"exact_limit_usd"`
	RawTailAbsErr             float64 `json:"raw_tail_abs_err"`
	ShanksAitkenAbsErr        float64 `json:"shanks_aitken_abs_err"`
	BrezinskiThetaAbsErr      float64 `json:"brezinski_theta_abs_err"`
	GainOverRawRatio          float64 `json:"gain_over_raw_ratio"`
	GainOverShanksRatio       float64 `json:"gain_over_shanks_ratio"`
	ClampedSpendSharePct      int     `json:"clamped_spend_share_pct"`
	OutperformsShanksAndRawOK bool    `json:"outperforms_shanks_and_raw_ok"`
}

// BrezinShanksReport is the immutable SHA-256 certificate returned by SolveBrezinShanks.
type BrezinShanksReport struct {
	PlanID                    string                    `json:"plan_id"`
	PrimitiveOrdinal          int                       `json:"primitive_ordinal"`
	PlannerName               string                    `json:"planner_name"`
	Preset                    string                    `json:"preset"`
	SeriesCount               int                       `json:"series_count"`
	TotalPartialSumsEvaluated int                       `json:"total_partial_sums_evaluated"`
	TotalRawLastPartialUSD    float64                   `json:"total_raw_last_partial_usd"`
	TotalBrezinskiThetaUSD    float64                   `json:"total_brezinski_theta_usd"`
	WindowBudgetCapUSD        float64                   `json:"window_budget_cap_usd"`
	MaxRawTailAbsErr          float64                   `json:"max_raw_tail_abs_err"`
	MaxShanksAitkenAbsErr     float64                   `json:"max_shanks_aitken_abs_err"`
	MaxBrezinskiThetaAbsErr   float64                   `json:"max_brezinski_theta_abs_err"`
	MinGainOverShanksRatio    float64                   `json:"min_gain_over_shanks_ratio"`
	SpendUtilizationPct       float64                   `json:"spend_utilization_pct"`
	ClampedSpendRingPct       int                       `json:"clamped_spend_ring_pct"`
	GeometricExactAnnihilOK   bool                      `json:"geometric_exact_annihil_ok"`
	ThetaOutperformsShanksOK  bool                      `json:"theta_outperforms_shanks_ok"`
	AssuranceScorePct         int                       `json:"assurance_score_pct"`
	Diagnostic                string                    `json:"diagnostic"`
	SeriesAudits              []BrezinShanksSeriesAudit `json:"series_audits"`
	Verdict                   string                    `json:"verdict"`
	GateBrezinShanksSafe      bool                      `json:"gate_brezin_shanks_safe"`
	ProofDigestSHA256         string                    `json:"proof_digest_sha256"`
}

func shanksE1Last(sums []float64) float64 {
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

// AccelerateTheta computes Brezinski's nonlinear theta-lozenge columns up to the
// highest stable even column 2k (each step consuming 3 rows: 1 for odd, 2 for even).
func AccelerateTheta(partialSums []float64) (estimate float64, selectedEvenCol int, err error) {
	n := len(partialSums)
	if n < 4 {
		return 0, 0, errors.New("brezinshanks: at least 4 partial sums required for theta_2")
	}

	prevEven := make([]float64, n)
	copy(prevEven, partialSums)
	prevOdd := make([]float64, n+1) // theta_{-1}^{(i)} == 0

	bestEst := partialSums[n-1]
	bestCauchy := math.Inf(1)
	bestCol := 0

	evenCol := 0
	curLen := n
	for curLen >= 4 {
		// Odd column 2k+1 has length curLen - 1:
		// theta_{2k+1}^{(i)} = theta_{2k-1}^{(i+1)} + 1 / (theta_{2k}^{(i+1)} - theta_{2k}^{(i)})
		oddLen := curLen - 1
		odd := make([]float64, oddLen)
		validOdd := true
		for i := 0; i < oddLen; i++ {
			diff := prevEven[i+1] - prevEven[i]
			if math.Abs(diff) < 1e-28 {
				validOdd = false
				break
			}
			v := prevOdd[i+1] + 1.0/diff
			if math.IsNaN(v) || math.IsInf(v, 0) {
				validOdd = false
				break
			}
			odd[i] = v
		}
		if !validOdd || oddLen < 3 {
			break
		}

		// Even column 2k+2 has length oddLen - 2 = curLen - 3:
		// theta_{2k+2}^{(i)} = theta_{2k}^{(i+1)} +
		//   (theta_{2k}^{(i+2)} - theta_{2k}^{(i+1)}) * (odd[i+2] - odd[i+1]) / (odd[i+2] - 2*odd[i+1] + odd[i])
		nextEvenLen := oddLen - 2
		nextEven := make([]float64, nextEvenLen)
		validEven := true
		for i := 0; i < nextEvenLen; i++ {
			d2Odd := odd[i+2] - 2.0*odd[i+1] + odd[i]
			if math.Abs(d2Odd) < 1e-28 {
				// If d2Odd == 0 (e.g. exact geometric sequence where odd[i] is affine!),
				// check if prevEven was geometric -> theta_2 reduces to exact limit!
				d2Even := prevEven[i+2] - 2.0*prevEven[i+1] + prevEven[i]
				if math.Abs(d2Even) > 1e-28 {
					d1 := prevEven[i+1] - prevEven[i]
					nextEven[i] = prevEven[i] - (d1*d1)/d2Even
					continue
				}
				validEven = false
				break
			}
			num := (prevEven[i+2] - prevEven[i+1]) * (odd[i+2] - odd[i+1])
			v := prevEven[i+1] + num/d2Odd
			if math.IsNaN(v) || math.IsInf(v, 0) {
				validEven = false
				break
			}
			nextEven[i] = v
		}
		if !validEven || nextEvenLen == 0 {
			break
		}

		evenCol += 2
		cand := nextEven[nextEvenLen-1]
		var cauchy float64
		if nextEvenLen >= 2 {
			cauchy = math.Abs(nextEven[nextEvenLen-1] - nextEven[nextEvenLen-2])
		} else {
			cauchy = math.Abs(cand - prevEven[len(prevEven)-1]) * 0.1
		}
		if cauchy <= bestCauchy {
			bestCauchy = cauchy
			bestEst = cand
			bestCol = evenCol
		}

		prevOdd = odd
		prevEven = nextEven
		curLen = nextEvenLen
	}

	if bestCol == 0 {
		return 0, 0, errors.New("brezinshanks: no stable theta even column")
	}
	return bestEst, bestCol, nil
}

func verifyGeometricExactness() bool {
	// S_n = 500 - 120 * (0.6)^n -> exact limit 500
	sums := make([]float64, 7)
	p := 1.0
	for n := 0; n < 7; n++ {
		sums[n] = 500.0 - 120.0*p
		p *= 0.6
	}
	est, _, err := AccelerateTheta(sums)
	return err == nil && math.Abs(est-500.0) < 1e-11
}

func buildBaselZeta2(scale, base float64, count int) ([]float64, float64) {
	sums := make([]float64, count)
	acc := base
	for k := 1; k <= count; k++ {
		fk := float64(k)
		acc += scale / (fk * fk)
		sums[k-1] = acc
	}
	return sums, base + scale*(math.Pi*math.Pi/6.0)
}

func buildAperyZeta3(scale, base float64, count int) ([]float64, float64) {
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

func buildCatalanAlternating(scale, base float64, count int) ([]float64, float64) {
	// Catalan's constant G = sum_{k=0}^inf (-1)^k / (2k+1)^2 = 0.91596559417721901505
	const catalanG = 0.91596559417721901505
	sums := make([]float64, count)
	acc := base
	sign := 1.0
	for k := 0; k < count; k++ {
		odd := float64(2*k + 1)
		acc += scale * sign / (odd * odd)
		sums[k] = acc
		sign = -sign
	}
	return sums, base + scale*catalanG
}

// PresetBrezinShanksSpec returns deterministic Brezinski theta-algorithm FinOps horizon presets.
func PresetBrezinShanksSpec(preset, plannerName string) BrezinShanksSpec {
	name := strings.TrimSpace(plannerName)
	if name == "" {
		name = "brezinshanks-552"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "theta_lozenge_equilibrium"
	}

	s1, lim1 := buildBaselZeta2(240.0, 320.0, 19)
	s2, lim2 := buildAperyZeta3(250.0, 290.0, 19)
	s3, lim3 := buildCatalanAlternating(220.0, 310.0, 19)

	// Exact total ~ (320 + 240*1.644934) + (290 + 250*1.202057) + (310 + 220*0.915966)
	// = 714.784 + 590.514 + 511.512 = 1816.81
	capUSD := 2200.0
	switch p {
	case "warn_theta_cap_margin":
		capUSD = 1950.0 // 1816.81 / 1950 = 93.2% (>= 88% warning margin)
	case "overcap_theta_breach":
		capUSD = 1400.0 // 1816.81 / 1400 = 129.8% (> 100% breach)
	}

	return BrezinShanksSpec{
		PlannerName:        name,
		Preset:             p,
		WindowBudgetCapUSD: capUSD,
		Series: []SeriesSpec{
			{SeriesName: "basel-zeta2-log-monotone", ConvergenceKind: "logarithmic_monotone", PartialSums: s1, ExactLimitUSD: lim1},
			{SeriesName: "apery-zeta3-log-monotone", ConvergenceKind: "logarithmic_monotone", PartialSums: s2, ExactLimitUSD: lim2},
			{SeriesName: "catalan-odd-square-oscillatory", ConvergenceKind: "alternating", PartialSums: s3, ExactLimitUSD: lim3},
		},
	}
}

// SolveBrezinShanks executes Brezinski's theta-algorithm across all FinOps series and emits a SHA-256 certificate.
func SolveBrezinShanks(spec BrezinShanksSpec) (*BrezinShanksReport, error) {
	if len(spec.Series) == 0 {
		return nil, errors.New("brezinshanks: at least one series required")
	}
	capUSD := spec.WindowBudgetCapUSD
	if capUSD <= 0 {
		capUSD = 2200.0
	}

	geomOK := verifyGeometricExactness()
	audits := make([]BrezinShanksSeriesAudit, 0, len(spec.Series))
	totTerms := 0
	totRaw := 0.0
	totTheta := 0.0
	maxRawErr, maxShanksErr, maxThetaErr := 0.0, 0.0, 0.0
	minGainShanks := math.Inf(1)
	allOutperform := true

	for _, s := range spec.Series {
		est, selCol, err := AccelerateTheta(s.PartialSums)
		if err != nil {
			return nil, err
		}
		rawLast := s.PartialSums[len(s.PartialSums)-1]
		shanks := shanksE1Last(s.PartialSums)
		rawErr := math.Abs(rawLast - s.ExactLimitUSD)
		shanksErr := math.Abs(shanks - s.ExactLimitUSD)
		thetaErr := math.Abs(est - s.ExactLimitUSD)

		denom := math.Max(thetaErr, 1e-15)
		gainRaw := rawErr / denom
		gainShanks := shanksErr / denom
		if gainShanks < minGainShanks {
			minGainShanks = gainShanks
		}
		if rawErr > maxRawErr {
			maxRawErr = rawErr
		}
		if shanksErr > maxShanksErr {
			maxShanksErr = shanksErr
		}
		if thetaErr > maxThetaErr {
			maxThetaErr = thetaErr
		}
		outOK := thetaErr < rawErr && thetaErr < shanksErr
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
		totTheta += est

		audits = append(audits, BrezinShanksSeriesAudit{
			SeriesName:                s.SeriesName,
			ConvergenceKind:           s.ConvergenceKind,
			TermsCountN:               len(s.PartialSums),
			SelectedEvenColumn2K:      selCol,
			RawLastPartialSumUSD:      math.Round(rawLast*10000) / 10000,
			ShanksAitkenE1USD:         math.Round(shanks*10000) / 10000,
			BrezinskiThetaUSD:         math.Round(est*10000) / 10000,
			ExactLimitUSD:             math.Round(s.ExactLimitUSD*10000) / 10000,
			RawTailAbsErr:             rawErr,
			ShanksAitkenAbsErr:        shanksErr,
			BrezinskiThetaAbsErr:      thetaErr,
			GainOverRawRatio:          math.Round(gainRaw*100) / 100,
			GainOverShanksRatio:       math.Round(gainShanks*100) / 100,
			ClampedSpendSharePct:      share,
			OutperformsShanksAndRawOK: outOK,
		})
	}

	utilPct := math.Round((totTheta/capUSD)*1000) / 10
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
	diag := fmt.Sprintf("Brezinski theta-lozenge extrapolated $%.2f / $%.2f cap (maxErr=%.2e, minGainOverShanks=%.1fx).",
		totTheta, capUSD, maxThetaErr, minGainShanks)

	if !geomOK || !allOutperform || totTheta > capUSD {
		verdict = "BLOCK_BREZINSHANKS_CAP_BREACH"
		gate = false
		assurance = 25
		diag = fmt.Sprintf("Brezinski theta extrapolated spend $%.2f exceeds $%.2f budget cap (%.1f%%).", totTheta, capUSD, utilPct)
	} else if utilPct >= 88.0 {
		verdict = "WARN_BREZINSHANKS_BUDGET_MARGIN"
		gate = false
		assurance = 68
		diag = fmt.Sprintf("Brezinski theta extrapolated spend $%.2f within warning margin of $%.2f cap (%.1f%%).", totTheta, capUSD, utilPct)
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf(
		"brezinshanks:552:%s:%s:%.4f:%.4f:%d:%s",
		spec.PlannerName, spec.Preset, totTheta, capUSD, totTerms, verdict,
	)))
	digest := hex.EncodeToString(sum[:])

	return &BrezinShanksReport{
		PlanID:                    "bzs_" + digest[:12],
		PrimitiveOrdinal:          PrimitiveOrdinal,
		PlannerName:               spec.PlannerName,
		Preset:                    spec.Preset,
		SeriesCount:               len(audits),
		TotalPartialSumsEvaluated: totTerms,
		TotalRawLastPartialUSD:    math.Round(totRaw*100) / 100,
		TotalBrezinskiThetaUSD:    math.Round(totTheta*100) / 100,
		WindowBudgetCapUSD:        capUSD,
		MaxRawTailAbsErr:          maxRawErr,
		MaxShanksAitkenAbsErr:     maxShanksErr,
		MaxBrezinskiThetaAbsErr:   maxThetaErr,
		MinGainOverShanksRatio:    math.Round(minGainShanks*100) / 100,
		SpendUtilizationPct:       utilPct,
		ClampedSpendRingPct:       ringPct,
		GeometricExactAnnihilOK:   geomOK,
		ThetaOutperformsShanksOK:  allOutperform,
		AssuranceScorePct:         assurance,
		Diagnostic:                diag,
		SeriesAudits:              audits,
		Verdict:                   verdict,
		GateBrezinShanksSafe:      gate,
		ProofDigestSHA256:         digest,
	}, nil
}
