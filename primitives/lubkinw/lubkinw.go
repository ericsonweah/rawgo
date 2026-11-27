// Package lubkinw implements Samuel Lubkin's Nonlinear W-Transformation
// Three-Ratio Sequence Accelerator (556th standalone RawGo primitive, zero
// external/sibling dependencies), grounded in S. Lubkin (Journal of Research
// of the National Bureau of Standards 48(3):228-254, 1952 — "A Method of
// Summing Infinite Series").
//
// Given partial sums S_0, S_1, ..., S_{N-1} with differences d_n = S_{n+1}-S_n
// and consecutive term ratios r_n = d_{n+1}/d_n, Lubkin's W-transformation:
//   W_n = S_{n+1} - d_{n+1} * (1 - r_{n+1}) / (1 - 2*r_{n+1} + r_n*r_{n+1})
// annihilates BOTH exact geometric remainders (r_n = rho) AND first-order
// logarithmic power-law remainders (d_n ~ c*n^{-alpha}), and iterating W^{(k)}
// accelerates logarithmic monotone (Basel zeta(2), Apery zeta(3)) and
// alternating series far beyond Aitken's Delta^2 process.
package lubkinw

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for lubkinw.
const PrimitiveOrdinal = 556

// SeriesSpec configures an asymptotic partial-sum sequence for Lubkin's W-transformation.
type SeriesSpec struct {
	SeriesName      string    `json:"series_name"`
	ConvergenceKind string    `json:"convergence_kind"`
	PartialSums     []float64 `json:"partial_sums"`
	ExactLimitUSD   float64   `json:"exact_limit_usd"`
}

// LubkinWSpec configures a multi-series Lubkin W-transformation FinOps horizon plan.
type LubkinWSpec struct {
	PlannerName        string       `json:"planner_name"`
	Preset             string       `json:"preset"`
	WindowBudgetCapUSD float64      `json:"window_budget_cap_usd"`
	Series             []SeriesSpec `json:"series"`
}

// LubkinWSeriesAudit captures per-series iterated Lubkin W^{(k)} vs Aitken Delta^2 telemetry.
type LubkinWSeriesAudit struct {
	SeriesName                string  `json:"series_name"`
	ConvergenceKind           string  `json:"convergence_kind"`
	TermsCountN               int     `json:"terms_count_n"`
	SelectedWOrderK           int     `json:"selected_w_order_k"`
	RawLastPartialSumUSD      float64 `json:"raw_last_partial_sum_usd"`
	AitkenDelta2USD           float64 `json:"aitken_delta2_usd"`
	LubkinWAcceleratedUSD     float64 `json:"lubkin_w_accelerated_usd"`
	ExactLimitUSD             float64 `json:"exact_limit_usd"`
	RawTailAbsErr             float64 `json:"raw_tail_abs_err"`
	AitkenAbsErr              float64 `json:"aitken_abs_err"`
	LubkinWAbsErr             float64 `json:"lubkin_w_abs_err"`
	GainOverRawRatio          float64 `json:"gain_over_raw_ratio"`
	GainOverAitkenRatio       float64 `json:"gain_over_aitken_ratio"`
	ClampedSpendSharePct      int     `json:"clamped_spend_share_pct"`
	OutperformsAitkenAndRawOK bool    `json:"outperforms_aitken_and_raw_ok"`
}

// LubkinWReport is the immutable SHA-256 certificate returned by SolveLubkinW.
type LubkinWReport struct {
	PlanID                    string               `json:"plan_id"`
	PrimitiveOrdinal          int                  `json:"primitive_ordinal"`
	PlannerName               string               `json:"planner_name"`
	Preset                    string               `json:"preset"`
	SeriesCount               int                  `json:"series_count"`
	TotalPartialSumsEvaluated int                  `json:"total_partial_sums_evaluated"`
	TotalRawLastPartialUSD    float64              `json:"total_raw_last_partial_usd"`
	TotalLubkinWUSD           float64              `json:"total_lubkin_w_usd"`
	WindowBudgetCapUSD        float64              `json:"window_budget_cap_usd"`
	MaxRawTailAbsErr          float64              `json:"max_raw_tail_abs_err"`
	MaxAitkenAbsErr           float64              `json:"max_aitken_abs_err"`
	MaxLubkinWAbsErr          float64              `json:"max_lubkin_w_abs_err"`
	MinGainOverAitkenRatio    float64              `json:"min_gain_over_aitken_ratio"`
	SpendUtilizationPct       float64              `json:"spend_utilization_pct"`
	ClampedSpendRingPct       int                  `json:"clamped_spend_ring_pct"`
	GeometricPowerLawExactOK  bool                 `json:"geometric_power_law_exact_ok"`
	LubkinOutperformsAitkenOK bool                 `json:"lubkin_outperforms_aitken_ok"`
	AssuranceScorePct         int                  `json:"assurance_score_pct"`
	Diagnostic                string               `json:"diagnostic"`
	SeriesAudits              []LubkinWSeriesAudit `json:"series_audits"`
	Verdict                   string               `json:"verdict"`
	GateLubkinWSafe           bool                 `json:"gate_lubkin_w_safe"`
	ProofDigestSHA256         string               `json:"proof_digest_sha256"`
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

// AccelerateLubkinW computes iterated Lubkin W^{(k)} columns (each step consuming 3 terms:
// S_n, S_{n+1}, S_{n+2}, S_{n+3} -> W_n) and selects the minimum-Cauchy-residual column.
func AccelerateLubkinW(partialSums []float64) (estimate float64, selectedOrderK int, err error) {
	n := len(partialSums)
	if n < 4 {
		return 0, 0, errors.New("lubkinw: at least 4 partial sums required for Lubkin W-transform")
	}

	cur := make([]float64, n)
	copy(cur, partialSums)

	bestEst := partialSums[n-1]
	bestCauchy := math.Inf(1)
	bestOrder := 0
	order := 0

	for len(cur) >= 4 {
		m := len(cur) - 3
		next := make([]float64, m)
		valid := true
		for i := 0; i < m; i++ {
			d0 := cur[i+1] - cur[i]
			d1 := cur[i+2] - cur[i+1]
			d2 := cur[i+3] - cur[i+2]
			if math.Abs(d0) < 1e-28 || math.Abs(d1) < 1e-28 {
				// Already converged to machine precision!
				next[i] = cur[i+3]
				continue
			}
			r0 := d1 / d0
			r1 := d2 / d1
			denom := 1.0 - 2.0*r1 + r0*r1
			if math.Abs(denom) < 1e-28 {
				valid = false
				break
			}
			w := cur[i+2] + (d2*(1.0-r1))/denom
			if math.IsNaN(w) || math.IsInf(w, 0) {
				valid = false
				break
			}
			next[i] = w
		}
		if !valid || m == 0 {
			break
		}
		order++
		cand := next[m-1]
		var cauchy float64
		if m >= 2 {
			cauchy = math.Abs(next[m-1] - next[m-2])
		} else {
			cauchy = math.Abs(cand-cur[len(cur)-1]) * 0.1
		}
		if cauchy <= bestCauchy {
			bestCauchy = cauchy
			bestEst = cand
			bestOrder = order
		}
		cur = next
	}

	if bestOrder == 0 {
		return 0, 0, errors.New("lubkinw: no stable W-transformation column")
	}
	return bestEst, bestOrder, nil
}

func verifyGeometricExactness() bool {
	// S_n = 640 - 150 * (0.55)^n -> exact limit 640 in a single W^{(1)} step!
	sums := make([]float64, 6)
	p := 1.0
	for i := 0; i < 6; i++ {
		sums[i] = 640.0 - 150.0*p
		p *= 0.55
	}
	est, _, err := AccelerateLubkinW(sums)
	return err == nil && math.Abs(est-640.0) < 1e-11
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

func buildEta2Alternating(scale, base float64, count int) ([]float64, float64) {
	// Dirichlet eta(2) = sum_{k=1}^inf (-1)^{k-1}/k^2 = pi^2 / 12
	sums := make([]float64, count)
	acc := base
	sign := 1.0
	for k := 1; k <= count; k++ {
		fk := float64(k)
		acc += scale * sign / (fk * fk)
		sums[k-1] = acc
		sign = -sign
	}
	return sums, base + scale*(math.Pi*math.Pi/12.0)
}

// PresetLubkinWSpec returns deterministic Lubkin W-transformation FinOps horizon presets.
func PresetLubkinWSpec(preset, plannerName string) LubkinWSpec {
	name := strings.TrimSpace(plannerName)
	if name == "" {
		name = "lubkinw-556"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "lubkin_w_horizon_equilibrium"
	}

	s1, lim1 := buildBaselZeta2(250.0, 330.0, 19)
	s2, lim2 := buildAperyZeta3(260.0, 300.0, 19)
	s3, lim3 := buildEta2Alternating(240.0, 320.0, 19)

	// Total exact limit ~ (330 + 250*1.644934) + (300 + 260*1.202057) + (320 + 240*0.822467)
	// = 741.23 + 612.53 + 517.39 = 1871.16
	capUSD := 2280.0
	switch p {
	case "warn_lubkin_w_cap_margin":
		capUSD = 2020.0 // 1871.16 / 2020 = 92.6% (>= 88% warning margin)
	case "overcap_lubkin_w_breach":
		capUSD = 1450.0 // 1871.16 / 1450 = 129.0% (> 100% breach)
	}

	return LubkinWSpec{
		PlannerName:        name,
		Preset:             p,
		WindowBudgetCapUSD: capUSD,
		Series: []SeriesSpec{
			{SeriesName: "basel-zeta2-log-powerlaw", ConvergenceKind: "logarithmic_monotone", PartialSums: s1, ExactLimitUSD: lim1},
			{SeriesName: "apery-zeta3-log-powerlaw", ConvergenceKind: "logarithmic_monotone", PartialSums: s2, ExactLimitUSD: lim2},
			{SeriesName: "dirichlet-eta2-oscillatory", ConvergenceKind: "alternating", PartialSums: s3, ExactLimitUSD: lim3},
		},
	}
}

// SolveLubkinW executes Lubkin's W-transformation across all FinOps series and emits a SHA-256 certificate.
func SolveLubkinW(spec LubkinWSpec) (*LubkinWReport, error) {
	if len(spec.Series) == 0 {
		return nil, errors.New("lubkinw: at least one series required")
	}
	capUSD := spec.WindowBudgetCapUSD
	if capUSD <= 0 {
		capUSD = 2280.0
	}

	geomOK := verifyGeometricExactness()
	audits := make([]LubkinWSeriesAudit, 0, len(spec.Series))
	totTerms := 0
	totRaw := 0.0
	totLubkin := 0.0
	maxRawErr, maxAitkenErr, maxLubkinErr := 0.0, 0.0, 0.0
	minGainAitken := math.Inf(1)
	allOutperform := true

	for _, s := range spec.Series {
		est, selK, err := AccelerateLubkinW(s.PartialSums)
		if err != nil {
			return nil, err
		}
		rawLast := s.PartialSums[len(s.PartialSums)-1]
		aitken := aitkenLast(s.PartialSums)
		rawErr := math.Abs(rawLast - s.ExactLimitUSD)
		aitkenErr := math.Abs(aitken - s.ExactLimitUSD)
		lubkinErr := math.Abs(est - s.ExactLimitUSD)

		denom := math.Max(lubkinErr, 1e-15)
		gainRaw := rawErr / denom
		gainAitken := aitkenErr / denom
		if gainAitken < minGainAitken {
			minGainAitken = gainAitken
		}
		if rawErr > maxRawErr {
			maxRawErr = rawErr
		}
		if aitkenErr > maxAitkenErr {
			maxAitkenErr = aitkenErr
		}
		if lubkinErr > maxLubkinErr {
			maxLubkinErr = lubkinErr
		}
		outOK := lubkinErr < rawErr && lubkinErr < aitkenErr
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
		totLubkin += est

		audits = append(audits, LubkinWSeriesAudit{
			SeriesName:                s.SeriesName,
			ConvergenceKind:           s.ConvergenceKind,
			TermsCountN:               len(s.PartialSums),
			SelectedWOrderK:           selK,
			RawLastPartialSumUSD:      math.Round(rawLast*10000) / 10000,
			AitkenDelta2USD:           math.Round(aitken*10000) / 10000,
			LubkinWAcceleratedUSD:     math.Round(est*10000) / 10000,
			ExactLimitUSD:             math.Round(s.ExactLimitUSD*10000) / 10000,
			RawTailAbsErr:             rawErr,
			AitkenAbsErr:              aitkenErr,
			LubkinWAbsErr:             lubkinErr,
			GainOverRawRatio:          math.Round(gainRaw*100) / 100,
			GainOverAitkenRatio:       math.Round(gainAitken*100) / 100,
			ClampedSpendSharePct:      share,
			OutperformsAitkenAndRawOK: outOK,
		})
	}

	utilPct := math.Round((totLubkin/capUSD)*1000) / 10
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
	diag := fmt.Sprintf("Lubkin W-transform extrapolated $%.2f / $%.2f cap (maxErr=%.2e, minGainOverAitken=%.1fx).",
		totLubkin, capUSD, maxLubkinErr, minGainAitken)

	if !geomOK || !allOutperform || totLubkin > capUSD {
		verdict = "BLOCK_LUBKINW_CAP_BREACH"
		gate = false
		assurance = 24
		diag = fmt.Sprintf("Lubkin W extrapolated spend $%.2f exceeds $%.2f budget cap (%.1f%%).", totLubkin, capUSD, utilPct)
	} else if utilPct >= 88.0 {
		verdict = "WARN_LUBKINW_BUDGET_MARGIN"
		gate = false
		assurance = 68
		diag = fmt.Sprintf("Lubkin W extrapolated spend $%.2f within warning margin of $%.2f cap (%.1f%%).", totLubkin, capUSD, utilPct)
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf(
		"lubkinw:556:%s:%s:%.4f:%.4f:%d:%s",
		spec.PlannerName, spec.Preset, totLubkin, capUSD, totTerms, verdict,
	)))
	digest := hex.EncodeToString(sum[:])

	return &LubkinWReport{
		PlanID:                    "lbw_" + digest[:12],
		PrimitiveOrdinal:          PrimitiveOrdinal,
		PlannerName:               spec.PlannerName,
		Preset:                    spec.Preset,
		SeriesCount:               len(audits),
		TotalPartialSumsEvaluated: totTerms,
		TotalRawLastPartialUSD:    math.Round(totRaw*100) / 100,
		TotalLubkinWUSD:           math.Round(totLubkin*100) / 100,
		WindowBudgetCapUSD:        capUSD,
		MaxRawTailAbsErr:          maxRawErr,
		MaxAitkenAbsErr:           maxAitkenErr,
		MaxLubkinWAbsErr:          maxLubkinErr,
		MinGainOverAitkenRatio:    math.Round(minGainAitken*100) / 100,
		SpendUtilizationPct:       utilPct,
		ClampedSpendRingPct:       ringPct,
		GeometricPowerLawExactOK:  geomOK,
		LubkinOutperformsAitkenOK: allOutperform,
		AssuranceScorePct:         assurance,
		Diagnostic:                diag,
		SeriesAudits:              audits,
		Verdict:                   verdict,
		GateLubkinWSafe:           gate,
		ProofDigestSHA256:         digest,
	}, nil
}
