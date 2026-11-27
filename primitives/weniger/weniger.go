// Package weniger implements Ernst Joachim Weniger's (1989, Computer Physics Reports
// 10(5-6):189-371, Section 8.4 Eq. 8.4-4, "Nonlinear Sequence Transformations for the
// Acceleration of Convergence and the Summation of Divergent Series") factorial-remainder
// delta-transformation sequence accelerator and divergent-series resummer as RawGo's
// 532nd standalone zero-dependency primitive.
//
// Replacing Levin's power weights (beta+n+j)^{k-1} with rising Pochhammer factorials
// (beta+n+j)_{k-1} = prod_{m=0}^{k-2} (beta+n+j+m) over remainder estimates omega_n = Delta S_n,
// Weniger's delta-transformation resums factorially divergent Eulerian burst series
// sum (-1)^m m! z^{m+1} and accelerates alternating SLA tails to near machine precision.
package weniger

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo ordinal for primitives/weniger.
const PrimitiveOrdinal = 532

// BurstSeriesSpec defines a partial-sum spend sequence S_0..S_{M-1} and its exact analytical/Borel limit.
type BurstSeriesSpec struct {
	SeriesName         string    `json:"series_name"`
	PartialSumsUSD     []float64 `json:"partial_sums_usd"`
	ExactBorelLimitUSD float64   `json:"exact_borel_limit_usd"`
}

// WenigerSpec configures a Weniger (1989) Pochhammer delta-transformation FinOps run.
type WenigerSpec struct {
	PlannerName        string            `json:"planner_name"`
	Preset             string            `json:"preset"`
	BetaShift          float64           `json:"beta_shift"`
	Series             []BurstSeriesSpec `json:"series"`
	WindowBudgetCapUSD float64           `json:"window_budget_cap_usd"`
}

// WenigerSeriesAudit records per-series Weniger-delta extrapolation vs raw partial sum and Aitken Delta^2.
type WenigerSeriesAudit struct {
	SeriesName                 string  `json:"series_name"`
	TermsCountM                int     `json:"terms_count_m"`
	SelectedOrderK             int     `json:"selected_order_k"`
	RawLastPartialSumUSD       float64 `json:"raw_last_partial_sum_usd"`
	AitkenDelta2SpendUSD       float64 `json:"aitken_delta2_spend_usd"`
	WenigerDeltaResummedUSD    float64 `json:"weniger_delta_resummed_usd"`
	ExactBorelLimitUSD         float64 `json:"exact_borel_limit_usd"`
	RawTailAbsErr              float64 `json:"raw_tail_abs_err"`
	AitkenAbsErr               float64 `json:"aitken_abs_err"`
	WenigerDeltaAbsErr         float64 `json:"weniger_delta_abs_err"`
	GainOverRawRatio           float64 `json:"gain_over_raw_ratio"`
	GainOverAitkenRatio        float64 `json:"gain_over_aitken_ratio"`
	ClampedSpendSharePct       int     `json:"clamped_spend_share_pct"`
	PochhammerUnityWeightsOK   bool    `json:"pochhammer_unity_weights_ok"`
	OutperformsAitkenAndRawOK  bool    `json:"outperforms_aitken_and_raw_ok"`
}

// WenigerReport summarizes a complete Weniger (1989) delta-transformation FinOps settlement.
type WenigerReport struct {
	PlanID                      string               `json:"plan_id"`
	PrimitiveOrdinal            int                  `json:"primitive_ordinal"`
	PlannerName                 string               `json:"planner_name"`
	Preset                      string               `json:"preset"`
	BetaShift                   float64              `json:"beta_shift"`
	SeriesCount                 int                  `json:"series_count"`
	TotalPartialTermsUsed       int                  `json:"total_partial_terms_used"`
	TotalRawLastPartialUSD      float64              `json:"total_raw_last_partial_usd"`
	TotalWenigerResummedUSD     float64              `json:"total_weniger_resummed_usd"`
	WindowBudgetCapUSD          float64              `json:"window_budget_cap_usd"`
	MaxRawTailAbsErr            float64              `json:"max_raw_tail_abs_err"`
	MaxAitkenAbsErr             float64              `json:"max_aitken_abs_err"`
	MaxWenigerDeltaAbsErr       float64              `json:"max_weniger_delta_abs_err"`
	MinGainOverAitkenRatio      float64              `json:"min_gain_over_aitken_ratio"`
	SpendUtilizationPct         float64              `json:"spend_utilization_pct"`
	ClampedSpendRingPct         int                  `json:"clamped_spend_ring_pct"`
	PochhammerUnityVerifiedOK   bool                 `json:"pochhammer_unity_verified_ok"`
	WenigerOutperformsAitkenOK  bool                 `json:"weniger_outperforms_aitken_ok"`
	AssuranceScorePct           float64              `json:"assurance_score_pct"`
	Diagnostic                  string               `json:"diagnostic"`
	SeriesAudits                []WenigerSeriesAudit `json:"series_audits"`
	Verdict                     string               `json:"verdict"`
	GateWenigerSafe             bool                 `json:"gate_weniger_safe"`
	ProofDigestSHA256           string               `json:"proof_digest_sha256"`
}

// risingPochhammerRatio computes (a)_{m} / (b)_{m} = prod_{r=0}^{m-1} ((a + r) / (b + r)) without overflow!
func risingPochhammerRatio(a, b float64, m int) float64 {
	if m <= 0 {
		return 1.0
	}
	prod := 1.0
	for r := 0; r < m; r++ {
		prod *= (a + float64(r)) / (b + float64(r))
	}
	return prod
}

// ExtrapolateWenigerDelta computes Weniger's (1989, Eq. 8.4-4) delta-transformation
// using rising Pochhammer factorial weights and omega_n = Delta S_n = S_{n+1} - S_n.
func ExtrapolateWenigerDelta(partialSums []float64, beta float64) (bestEst float64, bestOrderK int, aitkenLast float64, unityOK bool, err error) {
	m := len(partialSums)
	if m < 4 {
		return 0, 0, 0, false, errors.New("weniger: at least 4 partial sums are required")
	}
	if beta <= 0 {
		beta = 1.0
	}

	s0, s1, s2 := partialSums[m-3], partialSums[m-2], partialSums[m-1]
	d1 := s1 - s0
	d2 := s2 - 2*s1 + s0
	aitkenLast = s2
	if math.Abs(d2) > 1e-14*(1.0+math.Abs(s2)) {
		aitkenLast = s0 - (d1*d1)/d2
	}

	// omega_n = Delta S_n = S_{n+1} - S_n for n = 0 .. m-2
	invOmega := make([]float64, m-1)
	for n := 0; n < m-1; n++ {
		dn := partialSums[n+1] - partialSums[n]
		if math.Abs(dn) < 1e-15*(1.0+math.Abs(partialSums[n+1])) {
			return partialSums[n+1], 0, aitkenLast, true, nil
		}
		invOmega[n] = 1.0 / dn
	}

	maxK := m - 2
	if maxK > 12 {
		maxK = 12
	}

	binom := make([][]float64, maxK+1)
	for k := 0; k <= maxK; k++ {
		binom[k] = make([]float64, k+1)
		binom[k][0] = 1.0
		binom[k][k] = 1.0
		for j := 1; j < k; j++ {
			binom[k][j] = binom[k-1][j-1] + binom[k-1][j]
		}
	}

	unityOK = true
	table := make([][]float64, maxK+1)
	table[0] = make([]float64, m-1)
	copy(table[0], partialSums[:m-1])

	for k := 1; k <= maxK; k++ {
		rowLen := (m - 1) - k
		table[k] = make([]float64, rowLen)
		for n := 0; n < rowLen; n++ {
			var sumNum, sumDen float64
			weights := make([]float64, k+1)
			denomBase := beta + float64(n+k)
			for j := 0; j <= k; j++ {
				sgn := 1.0
				if j%2 == 1 {
					sgn = -1.0
				}
				pochRatio := risingPochhammerRatio(beta+float64(n+j), denomBase, k-1)
				w := sgn * binom[k][j] * pochRatio * invOmega[n+j]
				weights[j] = w
				sumNum += w * partialSums[n+j]
				sumDen += w
			}
			if math.Abs(sumDen) <= 1e-30 {
				table[k][n] = table[k-1][n+1]
				continue
			}
			val := sumNum / sumDen
			table[k][n] = val

			var unitySum float64
			for j := 0; j <= k; j++ {
				unitySum += weights[j] / sumDen
			}
			if math.IsNaN(unitySum) || math.Abs(unitySum-1.0) > 1e-9 {
				unityOK = false
			}
		}
	}

	bestEst = partialSums[m-1]
	bestOrderK = 0
	bestSpread := math.Inf(1)
	for k := 2; k <= maxK; k++ {
		lastIdx := len(table[k]) - 1
		if lastIdx < 0 {
			continue
		}
		cand := table[k][lastIdx]
		if math.IsNaN(cand) || math.IsInf(cand, 0) {
			continue
		}
		prevOrder := table[k-1][lastIdx+1]
		spread := math.Abs(cand - prevOrder)
		if spread <= bestSpread {
			bestSpread = spread
			bestEst = cand
			bestOrderK = k
		}
	}
	return bestEst, bestOrderK, aitkenLast, unityOK, nil
}

// buildEulerDivergentSeries constructs partial sums of Euler's factorially divergent asymptotic series
// S_n = baseFixed + scale * sum_{m=0}^n (-1)^m * m! * z^{m+1}, whose exact Borel sum at z=0.2 is
// E_borel(0.2) = e^5 * E_1(5) = 0.1704221762846642304!
func buildEulerDivergentSeries(baseFixed, scale float64, terms int) ([]float64, float64) {
	const z = 0.2
	const borelAt02 = 0.1704221762846642304 // exact int_0^infty e^{-t}/(1 + 0.2*t) dt
	partials := make([]float64, terms)
	acc := 0.0
	fact := 1.0
	zPow := z
	for m := 0; m < terms; m++ {
		if m > 0 {
			fact *= float64(m)
			zPow *= z
		}
		term := fact * zPow
		if m%2 == 1 {
			acc -= term
		} else {
			acc += term
		}
		partials[m] = baseFixed + scale*acc
	}
	return partials, baseFixed + scale*borelAt02
}

// buildAlternatingEta2Series constructs sum_{k=1}^n (-1)^{k-1}/k^2 -> pi^2/12.
func buildAlternatingEta2Series(baseFixed, scale float64, terms int) ([]float64, float64) {
	exactEta2 := (math.Pi * math.Pi) / 12.0
	partials := make([]float64, terms)
	acc := 0.0
	for k := 1; k <= terms; k++ {
		term := 1.0 / float64(k*k)
		if k%2 == 1 {
			acc += term
		} else {
			acc -= term
		}
		partials[k-1] = baseFixed + scale*acc
	}
	return partials, baseFixed + scale*exactEta2
}

func buildMercatorLogSeries(baseFixed, scale, x float64, terms int) ([]float64, float64) {
	exact := math.Log(1.0 + x)
	partials := make([]float64, terms)
	acc := 0.0
	xPow := 1.0
	for k := 1; k <= terms; k++ {
		xPow *= x
		term := xPow / float64(k)
		if k%2 == 1 {
			acc += term
		} else {
			acc -= term
		}
		partials[k-1] = baseFixed + scale*acc
	}
	return partials, baseFixed + scale*exact
}

// PresetWenigerSpec returns deterministic Weniger (1989) Pochhammer delta-transformation presets.
func PresetWenigerSpec(preset, plannerName string) WenigerSpec {
	p := strings.ToLower(strings.TrimSpace(preset))
	if p == "" {
		p = "resummed_euler_burst_sla"
	}
	name := strings.TrimSpace(plannerName)
	if name == "" {
		name = "weniger-delta-finops"
	}

	switch p {
	case "warn_pochhammer_burst_margin", "margin":
		s1, lim1 := buildEulerDivergentSeries(180.0, 600.0, 11) // 180 + 102.25 = $282.25
		s2, lim2 := buildAlternatingEta2Series(150.0, 180.0, 10) // 150 + 148.04 = $298.04
		s3, lim3 := buildMercatorLogSeries(90.0, 130.0, 1.0, 10) // 90 + 90.11 = $180.11 -> total $760.40 / $840 (90.5%)
		return WenigerSpec{
			PlannerName:        name,
			Preset:             "warn_pochhammer_burst_margin",
			BetaShift:          1.0,
			WindowBudgetCapUSD: 840.0,
			Series: []BurstSeriesSpec{
				{SeriesName: "euler-factorial-gpu-burst", PartialSumsUSD: s1, ExactBorelLimitUSD: lim1},
				{SeriesName: "eta2-dirichlet-egress", PartialSumsUSD: s2, ExactBorelLimitUSD: lim2},
				{SeriesName: "mercator-ln2-spot-tail", PartialSumsUSD: s3, ExactBorelLimitUSD: lim3},
			},
		}
	case "overcap_divergent_burst_breach", "overcap":
		// Note: at 10 terms (even index m=9 is negative!), raw partial sum under-estimates Borel limit!
		// Let's verify: at terms=10 (last m=9 -> negative term -9!*0.2^10 = -0.3716), Euler partial sum dips BELOW Borel sum!
		s1, lim1 := buildEulerDivergentSeries(240.0, 1800.0, 10)
		s2, lim2 := buildMercatorLogSeries(140.0, 420.0, 1.0, 10) // 10th partial of ln2 = 0.6456 < 0.6931!
		return WenigerSpec{
			PlannerName:        name,
			Preset:             "overcap_divergent_burst_breach",
			BetaShift:          1.0,
			WindowBudgetCapUSD: 955.0, // Raw partial ~$901 < $955 cap, while Weniger resums exact ~$977.88 > $955 cap!
			Series: []BurstSeriesSpec{
				{SeriesName: "euler-borel-surge-pool", PartialSumsUSD: s1, ExactBorelLimitUSD: lim1},
				{SeriesName: "mercator-nat-spillover", PartialSumsUSD: s2, ExactBorelLimitUSD: lim2},
			},
		}
	default:
		s1, lim1 := buildEulerDivergentSeries(140.0, 500.0, 11) // 140 + 85.21 = $225.21
		s2, lim2 := buildAlternatingEta2Series(120.0, 150.0, 10) // 120 + 123.37 = $243.37
		s3, lim3 := buildMercatorLogSeries(80.0, 120.0, 1.0, 10) // 80 + 83.18 = $163.18 -> total $631.76 / $960
		return WenigerSpec{
			PlannerName:        name,
			Preset:             "resummed_euler_burst_sla",
			BetaShift:          1.0,
			WindowBudgetCapUSD: 960.0,
			Series: []BurstSeriesSpec{
				{SeriesName: "euler-borel-spot-burst", PartialSumsUSD: s1, ExactBorelLimitUSD: lim1},
				{SeriesName: "eta2-cross-region-tail", PartialSumsUSD: s2, ExactBorelLimitUSD: lim2},
				{SeriesName: "mercator-ln2-rebate", PartialSumsUSD: s3, ExactBorelLimitUSD: lim3},
			},
		}
	}
}

// SolveWeniger executes Weniger's (1989) Pochhammer delta-transformation across all series.
func SolveWeniger(spec WenigerSpec) (*WenigerReport, error) {
	if len(spec.Series) == 0 {
		return nil, errors.New("weniger: at least one burst series is required")
	}
	name := strings.TrimSpace(spec.PlannerName)
	if name == "" {
		name = "weniger-delta-finops"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}
	beta := spec.BetaShift
	if beta <= 0 {
		beta = 1.0
	}
	capUSD := spec.WindowBudgetCapUSD
	if capUSD <= 0 {
		capUSD = 960.0
	}

	allUnityOK := true
	allOutperformsOK := true

	var (
		totTerms      int
		totRawUSD     float64
		totWenigerUSD float64
		maxRawErr     float64
		maxAitErr     float64
		maxWenErr     float64
		minGainAit    = math.Inf(1)
	)

	audits := make([]WenigerSeriesAudit, 0, len(spec.Series))
	for idx, sr := range spec.Series {
		est, ordK, aitken, unityOK, err := ExtrapolateWenigerDelta(sr.PartialSumsUSD, beta)
		if err != nil {
			return nil, fmt.Errorf("series[%d] (%s): %w", idx, sr.SeriesName, err)
		}
		if !unityOK {
			allUnityOK = false
		}
		rawLast := sr.PartialSumsUSD[len(sr.PartialSumsUSD)-1]
		rawErr := math.Abs(rawLast - sr.ExactBorelLimitUSD)
		aitErr := math.Abs(aitken - sr.ExactBorelLimitUSD)
		wenErr := math.Abs(est - sr.ExactBorelLimitUSD)

		denomWen := wenErr
		if denomWen < 1e-12 {
			denomWen = 1e-12
		}
		gainRaw := math.Min(1e9, math.Round((rawErr/denomWen)*10)/10)
		gainAit := math.Min(1e9, math.Round((aitErr/denomWen)*10)/10)
		if gainAit < minGainAit {
			minGainAit = gainAit
		}
		if rawErr > maxRawErr {
			maxRawErr = rawErr
		}
		if aitErr > maxAitErr {
			maxAitErr = aitErr
		}
		if wenErr > maxWenErr {
			maxWenErr = wenErr
		}

		outOK := wenErr < rawErr && wenErr < aitErr
		if !outOK {
			allOutperformsOK = false
		}

		totTerms += len(sr.PartialSumsUSD)
		totRawUSD += rawLast
		totWenigerUSD += est

		share := int(math.Round((est / capUSD) * 100.0))
		if share < 0 {
			share = 0
		}
		if share > 100 {
			share = 100
		}
		sname := strings.TrimSpace(sr.SeriesName)
		if sname == "" {
			sname = fmt.Sprintf("weniger-series-%02d", idx+1)
		}
		audits = append(audits, WenigerSeriesAudit{
			SeriesName:                sname,
			TermsCountM:               len(sr.PartialSumsUSD),
			SelectedOrderK:            ordK,
			RawLastPartialSumUSD:      math.Round(rawLast*100) / 100,
			AitkenDelta2SpendUSD:      math.Round(aitken*100) / 100,
			WenigerDeltaResummedUSD:   math.Round(est*100) / 100,
			ExactBorelLimitUSD:        math.Round(sr.ExactBorelLimitUSD*100) / 100,
			RawTailAbsErr:             rawErr,
			AitkenAbsErr:              aitErr,
			WenigerDeltaAbsErr:        wenErr,
			GainOverRawRatio:          gainRaw,
			GainOverAitkenRatio:       gainAit,
			ClampedSpendSharePct:      share,
			PochhammerUnityWeightsOK:  unityOK,
			OutperformsAitkenAndRawOK: outOK,
		})
	}

	if math.IsInf(minGainAit, 1) {
		minGainAit = 1.0
	}
	totRawUSD = math.Round(totRawUSD*100) / 100
	totWenigerUSD = math.Round(totWenigerUSD*100) / 100
	utilPct := math.Round((totWenigerUSD/capUSD)*1000) / 10
	clampedRing := int(math.Round(utilPct))
	if clampedRing < 0 {
		clampedRing = 0
	}
	if clampedRing > 100 {
		clampedRing = 100
	}

	invariantsOK := allUnityOK && allOutperformsOK
	verdict := "PASS"
	gateSafe := true
	diag := fmt.Sprintf("Weniger (1989) Pochhammer delta-transform resummed $%.2f/$%.2f (raw=$%.2f, maxErr=%.2e vs Aitken %.2e).",
		totWenigerUSD, capUSD, totRawUSD, maxWenErr, maxAitErr)

	if !invariantsOK || totWenigerUSD > capUSD {
		verdict = "BLOCK_WENIGER_CAP_BREACH"
		gateSafe = false
		diag := fmt.Sprintf("Blocked: Weniger Borel-resummed horizon $%.2f exceeds $%.2f cap (raw partial was $%.2f).",
			totWenigerUSD, capUSD, totRawUSD)
		_ = diag
		diag = fmt.Sprintf("Blocked: Weniger Borel-resummed horizon $%.2f exceeds $%.2f cap (raw partial was $%.2f).",
			totWenigerUSD, capUSD, totRawUSD)
	} else if utilPct >= 85.0 {
		verdict = "WARN_WENIGER_BUDGET_MARGIN"
		gateSafe = true
		diag = fmt.Sprintf("Warning: Weniger Borel-resummed horizon $%.2f consumes %.1f%% of $%.2f window cap.",
			totWenigerUSD, utilPct, capUSD)
	}

	assurance := 100.0
	if !invariantsOK {
		assurance = 0.0
	} else if !gateSafe {
		assurance = 41.0
	} else if verdict != "PASS" {
		assurance = 87.5
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "weniger:v1|ord=%d|name=%s|preset=%s|beta=%.2f|series=%d|raw=%.2f|wen=%.2f|cap=%.2f|verdict=%s",
		PrimitiveOrdinal, name, preset, beta, len(audits), totRawUSD, totWenigerUSD, capUSD, verdict)
	for _, a := range audits {
		_, _ = fmt.Fprintf(h, "|%s:%d:%.2f:%.2f", a.SeriesName, a.SelectedOrderK, a.WenigerDeltaResummedUSD, a.ExactBorelLimitUSD)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	return &WenigerReport{
		PlanID:                     "wen_" + digest[:12],
		PrimitiveOrdinal:           PrimitiveOrdinal,
		PlannerName:                name,
		Preset:                     preset,
		BetaShift:                  beta,
		SeriesCount:                len(audits),
		TotalPartialTermsUsed:      totTerms,
		TotalRawLastPartialUSD:     totRawUSD,
		TotalWenigerResummedUSD:    totWenigerUSD,
		WindowBudgetCapUSD:         capUSD,
		MaxRawTailAbsErr:           maxRawErr,
		MaxAitkenAbsErr:            maxAitErr,
		MaxWenigerDeltaAbsErr:      maxWenErr,
		MinGainOverAitkenRatio:     minGainAit,
		SpendUtilizationPct:        utilPct,
		ClampedSpendRingPct:        clampedRing,
		PochhammerUnityVerifiedOK:  allUnityOK,
		WenigerOutperformsAitkenOK: allOutperformsOK,
		AssuranceScorePct:          assurance,
		Diagnostic:                 diag,
		SeriesAudits:               audits,
		Verdict:                    verdict,
		GateWenigerSafe:            gateSafe,
		ProofDigestSHA256:          digest,
	}, nil
}
