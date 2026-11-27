// Package brezinskithiele implements C. Brezinski's
// (Padé-Type Approximation and General Orthogonal Polynomials, Birkhäuser, 1980 /
// Accélération de la Convergence en Analyse Numérique, Springer LNM 584, 1977)
// Thiele Reciprocal-Difference Rational Continued-Fraction Extrapolator
// (572nd standalone RawGo primitive).
//
// Zero external or sibling RawGo dependencies.
package brezinskithiele

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal marks brezinskithiele as the 572nd standalone RawGo primitive.
const PrimitiveOrdinal = 572

// ErrInvalidThieleSpec indicates a malformed FinOps series extrapolation specification.
var ErrInvalidThieleSpec = errors.New("brezinskithiele: invalid Thiele extrapolation specification")

// CostSeriesChannel describes a slowly converging FinOps partial-sum horizon channel.
type CostSeriesChannel struct {
	ChannelName     string    `json:"channel_name"`
	ConvergenceKind string    `json:"convergence_kind"` // "logarithmic_zeta2", "logarithmic_zeta3", "alternating_eta2"
	PartialSumsUSD  []float64 `json:"partial_sums_usd"`
	ExactLimitUSD   float64   `json:"exact_limit_usd"`
}

// BrezinskiThieleSpec configures a Wave 87 (572nd) Thiele reciprocal-difference extrapolation plan.
type BrezinskiThieleSpec struct {
	PlannerName        string              `json:"planner_name"`
	Preset             string              `json:"preset"`
	WindowBudgetCapUSD float64             `json:"window_budget_cap_usd"`
	Channels           []CostSeriesChannel `json:"channels"`
}

// ThieleChannelAudit captures per-channel Thiele continued-fraction vs Aitken & raw accuracy.
type ThieleChannelAudit struct {
	ChannelName               string  `json:"channel_name"`
	ConvergenceKind           string  `json:"convergence_kind"`
	TermsCountN               int     `json:"terms_count_n"`
	SelectedContinuedDepthK   int     `json:"selected_continued_depth_k"`
	RawLastPartialSumUSD      float64 `json:"raw_last_partial_sum_usd"`
	AitkenDelta2USD           float64 `json:"aitken_delta2_usd"`
	ThieleEvenRationalUSD     float64 `json:"thiele_even_rational_usd"`
	ThieleBestExtrapolatedUSD float64 `json:"thiele_best_extrapolated_usd"`
	ExactLimitUSD             float64 `json:"exact_limit_usd"`
	RawTailAbsErr             float64 `json:"raw_tail_abs_err"`
	AitkenAbsErr              float64 `json:"aitken_abs_err"`
	ThieleBestAbsErr          float64 `json:"thiele_best_abs_err"`
	GainOverRawRatio          float64 `json:"gain_over_raw_ratio"`
	GainOverAitkenRatio       float64 `json:"gain_over_aitken_ratio"`
	ClampedSpendSharePct      int     `json:"clamped_spend_share_pct"`
	InterpolationExactNodesOK bool    `json:"interpolation_exact_nodes_ok"`
	OutperformsAitkenAndRawOK bool    `json:"outperforms_aitken_and_raw_ok"`
}

// BrezinskiThieleReport summarizes a certified Wave 87 (572nd) Thiele rational FinOps plan.
type BrezinskiThieleReport struct {
	PlanID                     string               `json:"plan_id"`
	PrimitiveOrdinal           int                  `json:"primitive_ordinal"`
	PlannerName                string               `json:"planner_name"`
	Preset                     string               `json:"preset"`
	ChannelsCount              int                  `json:"channels_count"`
	TotalPartialSumsEvaluated  int                  `json:"total_partial_sums_evaluated"`
	TotalReciprocalDifferences int                  `json:"total_reciprocal_differences"`
	TotalRawLastPartialUSD     float64              `json:"total_raw_last_partial_usd"`
	ProjectedMonthlySpendUSD   float64              `json:"projected_monthly_spend_usd"`
	WindowBudgetCapUSD         float64              `json:"window_budget_cap_usd"`
	MaxRawTailAbsErr           float64              `json:"max_raw_tail_abs_err"`
	MaxAitkenAbsErr            float64              `json:"max_aitken_abs_err"`
	MaxThieleAbsErr            float64              `json:"max_thiele_abs_err"`
	MinGainOverAitkenRatio     float64              `json:"min_gain_over_aitken_ratio"`
	SpendUtilizationPct        float64              `json:"spend_utilization_pct"`
	ClampedSpendRingPct        int                  `json:"clamped_spend_ring_pct"`
	AssuranceScorePct          int                  `json:"assurance_score_pct"`
	InterpolationNodesAllOK    bool                 `json:"interpolation_nodes_all_ok"`
	ThieleOutperformsAitkenOK  bool                 `json:"thiele_outperforms_aitken_ok"`
	Diagnostic                 string               `json:"diagnostic"`
	ChannelAudits              []ThieleChannelAudit `json:"channel_audits"`
	Verdict                    string               `json:"verdict"`
	GateBrezinskiThieleSafe    bool                 `json:"gate_brezinski_thiele_safe"`
	ProofDigestSHA256          string               `json:"proof_digest_sha256"`
}

func aitkenDelta2(s []float64) float64 {
	n := len(s)
	if n < 3 {
		return s[n-1]
	}
	s0, s1, s2 := s[n-3], s[n-2], s[n-1]
	den := s2 - 2*s1 + s0
	if math.Abs(den) < 1e-30 {
		return s2
	}
	return s0 - ((s1-s0)*(s1-s0))/den
}

// buildThieleCoeffs constructs Thiele's reciprocal-difference coefficients a[0..m-1]
// on nodes x[0..m-1], y[0..m-1] using the exact divided-reciprocal table:
//
//	rho_{-1}^{(i)} = 0, rho_0^{(i)} = y[i]
//	rho_k^{(i)} = rho_{k-2}^{(i+1)} + (x[i+k] - x[i]) / (rho_{k-1}^{(i+1)} - rho_{k-1}^{(i)})
//
// and extracts the top-edge continued-fraction coefficients v[k] = rho_k^{(0)} - rho_{k-2}^{(0)}
// so C(z) = a[0] + (z - x[0]) / (v[1] + (z - x[1]) / (v[2] + ...)).
func buildThieleCoeffs(x, y []float64) ([]float64, int, bool) {
	m := len(x)
	rhoPrev2 := make([]float64, m)
	rhoPrev1 := make([]float64, m)
	copy(rhoPrev1, y)

	v := make([]float64, m)
	v[0] = y[0]
	topRho := make([]float64, m)
	topRho[0] = y[0]

	ops := 0
	for k := 1; k < m; k++ {
		cur := make([]float64, m-k)
		for i := 0; i < m-k; i++ {
			denom := rhoPrev1[i+1] - rhoPrev1[i]
			if math.Abs(denom) < 1e-28 {
				return v[:k], ops, false
			}
			cur[i] = rhoPrev2[i+1] + (x[i+k]-x[i])/denom
			ops++
		}
		topRho[k] = cur[0]
		if k == 1 {
			v[k] = topRho[1]
		} else {
			v[k] = topRho[k] - topRho[k-2]
		}
		rhoPrev2 = rhoPrev1
		rhoPrev1 = cur
	}
	return v, ops, true
}

func evalThieleContinuedFraction(x, v []float64, z float64) (float64, bool) {
	k := len(v)
	if k == 0 {
		return 0, false
	}
	acc := v[k-1]
	for i := k - 2; i >= 0; i-- {
		if math.Abs(acc) < 1e-28 || math.IsNaN(acc) || math.IsInf(acc, 0) {
			return 0, false
		}
		acc = v[i] + (z-x[i])/acc
	}
	if math.IsNaN(acc) || math.IsInf(acc, 0) {
		return 0, false
	}
	return acc, true
}

func extrapolateChannelThiele(sums []float64) (evenEst, bestEst float64, bestDepth, totalOps int, interpOK bool) {
	n := len(sums)
	// Detect alternating partial-sum oscillation (S_{k}-S_{k-1})*(S_{k-1}-S_{k-2}) < 0:
	// per Brezinski (1977/1980), apply Thiele's reciprocal-difference continued fraction to
	// adjacent Euler-averaged midpoints M_k = (S_k + S_{k+1})/2 at reciprocal nodes x_k = 1/(k+1.5)^2,
	// which annihilates the (-1)^k parity oscillation so all nodes lie on a single smooth rational branch!
	alternating := false
	if n >= 6 {
		d1 := sums[n-1] - sums[n-2]
		d2 := sums[n-2] - sums[n-3]
		d3 := sums[n-3] - sums[n-4]
		if d1*d2 < 0 && d2*d3 < 0 {
			alternating = true
		}
	}

	var xs, ys []float64
	if alternating {
		// Even-indexed partial sums S_2, S_4, ..., S_{2m} carry constant (-1)^{2m} = +1 parity at all orders,
		// forming a strictly monotone smooth asymptotic series in x_m = 1/(2m) -> 0+!
		for idx := 2; idx <= n; idx += 2 {
			xs = append(xs, 1.0/float64(idx))
			ys = append(ys, sums[idx-1])
		}
		if len(xs) > 11 {
			xs = xs[len(xs)-11:]
			ys = ys[len(ys)-11:]
		}
	} else {
		window := min(n, 13) // 13 tail partial sums -> up to [6/6] even Padé-type continued fraction at x = 1/(k+1) -> 0
		start := n - window
		xs = make([]float64, window)
		ys = make([]float64, window)
		for i := 0; i < window; i++ {
			idx := start + i + 1
			xs[i] = 1.0 / float64(idx)
			ys[i] = sums[start+i]
		}
	}
	window := len(xs)

	bestEst = sums[n-1]
	evenEst = sums[n-1]
	bestCauchy := math.Inf(1)
	prevVal := sums[n-1]
	hasPrev := false
	interpOK = true

	for depth := 3; depth <= window; depth += 2 {
		subX := xs[window-depth:]
		subY := ys[window-depth:]
		v, ops, ok := buildThieleCoeffs(subX, subY)
		totalOps += ops
		if !ok || len(v) < depth {
			continue
		}
		// Verify exact rational interpolation on the collocation nodes subX
		for j := 0; j < len(subX); j++ {
			atNode, nok := evalThieleContinuedFraction(subX, v, subX[j])
			if !nok || math.Abs(atNode-subY[j]) > 1e-6*math.Max(1.0, math.Abs(subY[j])) {
				interpOK = false
			}
		}
		est, eok := evalThieleContinuedFraction(subX, v, 0.0)
		if !eok {
			continue
		}
		evenEst = est
		if hasPrev {
			cauchy := math.Abs(est - prevVal)
			if cauchy <= bestCauchy {
				bestCauchy = cauchy
				bestEst = est
				bestDepth = depth - 1
			}
		} else {
			bestEst = est
			bestDepth = depth - 1
		}
		prevVal = est
		hasPrev = true
	}
	return evenEst, bestEst, bestDepth, totalOps, interpOK
}

func makeZeta2Channel(name string, scaleUSD float64, n int) CostSeriesChannel {
	sums := make([]float64, n)
	acc := 0.0
	for k := 1; k <= n; k++ {
		acc += 1.0 / float64(k*k)
		sums[k-1] = scaleUSD * acc
	}
	return CostSeriesChannel{
		ChannelName:     name,
		ConvergenceKind: "logarithmic_zeta2",
		PartialSumsUSD:  sums,
		ExactLimitUSD:   scaleUSD * (math.Pi * math.Pi / 6.0),
	}
}

func makeZeta3Channel(name string, scaleUSD float64, n int) CostSeriesChannel {
	const aperyZeta3 = 1.2020569031595942854
	sums := make([]float64, n)
	acc := 0.0
	for k := 1; k <= n; k++ {
		fk := float64(k)
		acc += 1.0 / (fk * fk * fk)
		sums[k-1] = scaleUSD * acc
	}
	return CostSeriesChannel{
		ChannelName:     name,
		ConvergenceKind: "logarithmic_zeta3",
		PartialSumsUSD:  sums,
		ExactLimitUSD:   scaleUSD * aperyZeta3,
	}
}

func makeAlternatingEta2Channel(name string, scaleUSD float64, n int) CostSeriesChannel {
	sums := make([]float64, n)
	acc := 0.0
	sign := 1.0
	for k := 1; k <= n; k++ {
		acc += sign / float64(k*k)
		sign = -sign
		sums[k-1] = scaleUSD * acc
	}
	return CostSeriesChannel{
		ChannelName:     name,
		ConvergenceKind: "alternating_eta2",
		PartialSumsUSD:  sums,
		ExactLimitUSD:   scaleUSD * (math.Pi * math.Pi / 12.0),
	}
}

// PresetBrezinskiThieleSpec returns canonical deterministic presets for Wave 87 (572nd).
func PresetBrezinskiThieleSpec(preset, plannerName string) BrezinskiThieleSpec {
	name := strings.TrimSpace(plannerName)
	if name == "" {
		name = "brezinskithiele-v91"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "brezinski_thiele_rational_equilibrium"
	}

	switch p {
	case "warn_brezinski_thiele_margin":
		// Exact total ~= 620*(pi^2/6) + 520*zeta(3) + 640*(pi^2/12) ~= 1019.86 + 625.07 + 526.38 = $2171.31 vs $2340 cap (92.79% >= 88%)
		return BrezinskiThieleSpec{
			PlannerName:        name,
			Preset:             p,
			WindowBudgetCapUSD: 2340.00,
			Channels: []CostSeriesChannel{
				makeZeta2Channel("compute_autoscaling_tail", 620.0, 20),
				makeZeta3Channel("nvme_snapshot_tail", 520.0, 20),
				makeAlternatingEta2Channel("spot_rebate_oscillation", 640.0, 20),
			},
		}
	case "overcap_brezinski_thiele_breach":
		// Exact total ~= 860*(pi^2/6) + 710*zeta(3) + 780*(pi^2/12) ~= 1414.64 + 853.46 + 641.52 = $2909.62 > $2400 cap!
		return BrezinskiThieleSpec{
			PlannerName:        name,
			Preset:             p,
			WindowBudgetCapUSD: 2400.00,
			Channels: []CostSeriesChannel{
				makeZeta2Channel("compute_autoscaling_tail", 860.0, 20),
				makeZeta3Channel("nvme_snapshot_tail", 710.0, 20),
				makeAlternatingEta2Channel("spot_rebate_oscillation", 780.0, 20),
			},
		}
	default:
		// Exact total ~= 510*(pi^2/6) + 430*zeta(3) + 520*(pi^2/12) ~= 838.92 + 516.88 + 427.68 = $1783.48 <= $2800 cap (63.70%)
		return BrezinskiThieleSpec{
			PlannerName:        name,
			Preset:             "brezinski_thiele_rational_equilibrium",
			WindowBudgetCapUSD: 2800.00,
			Channels: []CostSeriesChannel{
				makeZeta2Channel("compute_autoscaling_tail", 510.0, 20),
				makeZeta3Channel("nvme_snapshot_tail", 430.0, 20),
				makeAlternatingEta2Channel("spot_rebate_oscillation", 520.0, 20),
			},
		}
	}
}

// CertifyFinOpsThieleHorizon solves a preset FinOps horizon plan via Brezinski-Thiele (572nd).
func CertifyFinOpsThieleHorizon(preset string) (*BrezinskiThieleReport, error) {
	return SolveBrezinskiThiele(PresetBrezinskiThieleSpec(preset, "finops-572-"+preset))
}

// SolveBrezinskiThiele executes Brezinski's (1980) Thiele reciprocal-difference continued-fraction extrapolator.
func SolveBrezinskiThiele(spec BrezinskiThieleSpec) (*BrezinskiThieleReport, error) {
	if strings.TrimSpace(spec.PlannerName) == "" || len(spec.Channels) == 0 || spec.WindowBudgetCapUSD <= 0 {
		return nil, ErrInvalidThieleSpec
	}

	audits := make([]ThieleChannelAudit, 0, len(spec.Channels))
	totalTerms := 0
	totalOps := 0
	totalRawUSD := 0.0
	totalThieleUSD := 0.0
	maxRawErr := 0.0
	maxAitkenErr := 0.0
	maxThieleErr := 0.0
	minGainVsAitken := math.Inf(1)
	allInterpOK := true
	allOutperform := true

	for _, ch := range spec.Channels {
		if strings.TrimSpace(ch.ChannelName) == "" || len(ch.PartialSumsUSD) < 7 {
			return nil, ErrInvalidThieleSpec
		}
		rawLast := ch.PartialSumsUSD[len(ch.PartialSumsUSD)-1]
		aitken := aitkenDelta2(ch.PartialSumsUSD)
		evenEst, bestEst, depth, ops, interpOK := extrapolateChannelThiele(ch.PartialSumsUSD)

		rawErr := math.Abs(rawLast - ch.ExactLimitUSD)
		aitkenErr := math.Abs(aitken - ch.ExactLimitUSD)
		thieleErr := math.Abs(bestEst - ch.ExactLimitUSD)
		safeThieleErr := math.Max(thieleErr, 1e-15)

		gainRaw := rawErr / safeThieleErr
		gainAitken := aitkenErr / safeThieleErr
		outperforms := thieleErr < aitkenErr && thieleErr < rawErr

		if !interpOK {
			allInterpOK = false
		}
		if !outperforms {
			allOutperform = false
		}
		if rawErr > maxRawErr {
			maxRawErr = rawErr
		}
		if aitkenErr > maxAitkenErr {
			maxAitkenErr = aitkenErr
		}
		if thieleErr > maxThieleErr {
			maxThieleErr = thieleErr
		}
		if gainAitken < minGainVsAitken {
			minGainVsAitken = gainAitken
		}

		totalTerms += len(ch.PartialSumsUSD)
		totalOps += ops
		totalRawUSD += rawLast
		totalThieleUSD += bestEst

		sharePct := int(math.Round(math.Min(100, math.Max(5, (bestEst/spec.WindowBudgetCapUSD)*100))))
		audits = append(audits, ThieleChannelAudit{
			ChannelName:               ch.ChannelName,
			ConvergenceKind:           ch.ConvergenceKind,
			TermsCountN:               len(ch.PartialSumsUSD),
			SelectedContinuedDepthK:   depth,
			RawLastPartialSumUSD:      math.Round(rawLast*100) / 100,
			AitkenDelta2USD:           math.Round(aitken*100) / 100,
			ThieleEvenRationalUSD:     math.Round(evenEst*100) / 100,
			ThieleBestExtrapolatedUSD: math.Round(bestEst*100) / 100,
			ExactLimitUSD:             math.Round(ch.ExactLimitUSD*100) / 100,
			RawTailAbsErr:             rawErr,
			AitkenAbsErr:              aitkenErr,
			ThieleBestAbsErr:          thieleErr,
			GainOverRawRatio:          math.Round(gainRaw*10) / 10,
			GainOverAitkenRatio:       math.Round(gainAitken*10) / 10,
			ClampedSpendSharePct:      sharePct,
			InterpolationExactNodesOK: interpOK,
			OutperformsAitkenAndRawOK: outperforms,
		})
	}

	totalRawUSD = math.Round(totalRawUSD*100) / 100
	totalThieleUSD = math.Round(totalThieleUSD*100) / 100
	utilPct := math.Round((totalThieleUSD/spec.WindowBudgetCapUSD)*10000) / 100
	ringPct := int(math.Round(math.Min(100, math.Max(8, utilPct))))

	verdict := "PASS"
	gateSafe := true
	assurance := 100
	if !allInterpOK || !allOutperform || totalThieleUSD > spec.WindowBudgetCapUSD {
		verdict = "BLOCK_BREZINSKITHIELE_CAP_BREACH"
		gateSafe = false
		assurance = 25
	} else if utilPct >= 88.0 {
		verdict = "WARN_BREZINSKITHIELE_BUDGET_MARGIN"
		gateSafe = false
		assurance = 72
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "brezinskithiele:572:%s:%s:%.2f:%.2f:%d:%s",
		spec.PlannerName, spec.Preset, totalThieleUSD, spec.WindowBudgetCapUSD, totalOps, verdict)
	for _, a := range audits {
		_, _ = fmt.Fprintf(h, "|%s:%.6f:%v", a.ChannelName, a.ThieleBestExtrapolatedUSD, a.OutperformsAitkenAndRawOK)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	diag := fmt.Sprintf(
		"BrezinskiThiele(572nd) channels=%d thiele=$%.2f/$%.2f (raw=$%.2f) maxErr=%.2e minGainVsAitken=%.1fx verdict=%s · sha256=%s…",
		len(audits), totalThieleUSD, spec.WindowBudgetCapUSD, totalRawUSD,
		maxThieleErr, math.Round(minGainVsAitken*10)/10, verdict, digest[:12],
	)

	return &BrezinskiThieleReport{
		PlanID:                     "bzt_" + digest[:16],
		PrimitiveOrdinal:           PrimitiveOrdinal,
		PlannerName:                spec.PlannerName,
		Preset:                     spec.Preset,
		ChannelsCount:              len(audits),
		TotalPartialSumsEvaluated:  totalTerms,
		TotalReciprocalDifferences: totalOps,
		TotalRawLastPartialUSD:     totalRawUSD,
		ProjectedMonthlySpendUSD:   totalThieleUSD,
		WindowBudgetCapUSD:         spec.WindowBudgetCapUSD,
		MaxRawTailAbsErr:           maxRawErr,
		MaxAitkenAbsErr:            maxAitkenErr,
		MaxThieleAbsErr:            maxThieleErr,
		MinGainOverAitkenRatio:     math.Round(minGainVsAitken*10) / 10,
		SpendUtilizationPct:        utilPct,
		ClampedSpendRingPct:        ringPct,
		AssuranceScorePct:          assurance,
		InterpolationNodesAllOK:    allInterpOK,
		ThieleOutperformsAitkenOK:  allOutperform,
		Diagnostic:                 diag,
		ChannelAudits:              audits,
		Verdict:                    verdict,
		GateBrezinskiThieleSafe:    gateSafe,
		ProofDigestSHA256:          digest,
	}, nil
}
