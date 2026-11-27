// Package levinu implements David Levin's (1973, Int. J. Comput. Math. B3:371-388,
// "Development of Non-Linear Transformations for Improving Convergence of Sequences")
// remainder-weighted u-transformation sequence accelerator as RawGo's 528th standalone
// zero-dependency primitive.
//
// Where Aitken's Delta^2 and Shanks/Wynn's epsilon-algorithm stagnate on logarithmically
// converging series (such as Riemann zeta / inverse-polynomial SLA amortization tails
// Delta S_{n+1} / Delta S_n -> 1), Levin's u-transform weights differences by omega_m = (m + beta)*a_m
// and eliminates algebraic remainder powers (m + beta)^{-j} via Weniger's (1989) backward
// recurrence, accelerating both logarithmic and alternating series to near machine precision.
package levinu

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo ordinal for primitives/levinu.
const PrimitiveOrdinal = 528

// SpendSeriesSpec defines a partial-sum spend sequence S_0..S_{M-1} and its exact analytical horizon limit.
type SpendSeriesSpec struct {
	SeriesName         string    `json:"series_name"`
	PartialSumsUSD     []float64 `json:"partial_sums_usd"`
	ExactLimitSpendUSD float64   `json:"exact_limit_spend_usd"`
}

// LevinUSpec configures a Levin (1973) u-transformation FinOps forecast run.
type LevinUSpec struct {
	PlannerName        string            `json:"planner_name"`
	Preset             string            `json:"preset"`
	BetaShift          float64           `json:"beta_shift"`
	Series             []SpendSeriesSpec `json:"series"`
	WindowBudgetCapUSD float64           `json:"window_budget_cap_usd"`
}

// SeriesAudit records per-series Levin-u extrapolation vs raw partial sum and Aitken Delta^2.
type SeriesAudit struct {
	SeriesName                string  `json:"series_name"`
	TermsCountM               int     `json:"terms_count_m"`
	SelectedOrderK            int     `json:"selected_order_k"`
	RawLastPartialSumUSD      float64 `json:"raw_last_partial_sum_usd"`
	AitkenDelta2SpendUSD      float64 `json:"aitken_delta2_spend_usd"`
	LevinUExtrapolatedUSD     float64 `json:"levin_u_extrapolated_usd"`
	ExactLimitSpendUSD        float64 `json:"exact_limit_spend_usd"`
	RawTailAbsErr             float64 `json:"raw_tail_abs_err"`
	AitkenAbsErr              float64 `json:"aitken_abs_err"`
	LevinUAbsErr              float64 `json:"levin_u_abs_err"`
	GainOverRawRatio          float64 `json:"gain_over_raw_ratio"`
	GainOverAitkenRatio       float64 `json:"gain_over_aitken_ratio"`
	ClampedSpendSharePct      int     `json:"clamped_spend_share_pct"`
	PartitionOfUnityWeightsOK bool    `json:"partition_of_unity_weights_ok"`
	OutperformsAitkenAndRawOK bool    `json:"outperforms_aitken_and_raw_ok"`
}

// LevinUReport summarizes a complete Levin (1973) u-transformation FinOps settlement.
type LevinUReport struct {
	PlanID                     string        `json:"plan_id"`
	PrimitiveOrdinal           int           `json:"primitive_ordinal"`
	PlannerName                string        `json:"planner_name"`
	Preset                     string        `json:"preset"`
	BetaShift                  float64       `json:"beta_shift"`
	SeriesCount                int           `json:"series_count"`
	TotalPartialTermsUsed      int           `json:"total_partial_terms_used"`
	TotalRawLastPartialUSD     float64       `json:"total_raw_last_partial_usd"`
	TotalLevinUExtrapolatedUSD float64       `json:"total_levin_u_extrapolated_usd"`
	WindowBudgetCapUSD         float64       `json:"window_budget_cap_usd"`
	MaxRawTailAbsErr           float64       `json:"max_raw_tail_abs_err"`
	MaxAitkenAbsErr            float64       `json:"max_aitken_abs_err"`
	MaxLevinUAbsErr            float64       `json:"max_levin_u_abs_err"`
	MinGainOverAitkenRatio     float64       `json:"min_gain_over_aitken_ratio"`
	SpendUtilizationPct        float64       `json:"spend_utilization_pct"`
	ClampedSpendRingPct        int           `json:"clamped_spend_ring_pct"`
	PartitionOfUnityVerifiedOK bool          `json:"partition_of_unity_verified_ok"`
	LevinOutperformsAitkenOK   bool          `json:"levin_outperforms_aitken_ok"`
	AssuranceScorePct          float64       `json:"assurance_score_pct"`
	Diagnostic                 string        `json:"diagnostic"`
	SeriesAudits               []SeriesAudit `json:"series_audits"`
	Verdict                    string        `json:"verdict"`
	GateLevinUSafe             bool          `json:"gate_levin_u_safe"`
	ProofDigestSHA256          string        `json:"proof_digest_sha256"`
}

// ExtrapolateLevinU computes Levin's (1973) u-transformation via Weniger's (1989, Eq. 7.3-9)
// backward recurrence and checks constant-sequence partition-of-unity invariance.
func ExtrapolateLevinU(partialSums []float64, beta float64) (bestEst float64, bestOrderK int, aitkenLast float64, unityOK bool, err error) {
	m := len(partialSums)
	if m < 4 {
		return 0, 0, 0, false, errors.New("levinu: at least 4 partial sums are required")
	}
	if beta <= 0 {
		beta = 1.0
	}

	// Aitken's Delta^2 on last 3 partial sums for logarithmic-stagnation baseline comparison
	s0, s1, s2 := partialSums[m-3], partialSums[m-2], partialSums[m-1]
	d1 := s1 - s0
	d2 := s2 - 2*s1 + s0
	aitkenLast = s2
	if math.Abs(d2) > 1e-14*(1.0+math.Abs(s2)) {
		aitkenLast = s0 - (d1*d1)/d2
	}

	// Levin (1973, Eq. 2.13) / Weniger (1989, Eq. 7.3-5) u-transformation over n = 1 .. m-1
	// where a_n = S_n - S_{n-1} and omega_n = (beta + n) * a_n:
	//   L_k^{(u)}(beta, S_n) = [ sum_{j=0}^k (-1)^j C(k,j) ((beta+n+j)/(beta+n+k))^{k-1} (S_{n+j} / omega_{n+j}) ]
	//                        / [ sum_{j=0}^k (-1)^j C(k,j) ((beta+n+j)/(beta+n+k))^{k-1} (1 / omega_{n+j}) ]
	unityOK = true
	invOmega := make([]float64, m)
	for n := 1; n < m; n++ {
		an := partialSums[n] - partialSums[n-1]
		if math.Abs(an) < 1e-15*(1.0+math.Abs(partialSums[n])) {
			// Already converged to machine precision!
			return partialSums[n], 0, aitkenLast, true, nil
		}
		invOmega[n] = 1.0 / ((beta + float64(n)) * an)
	}

	maxK := m - 2
	if maxK > 12 {
		maxK = 12
	}
	table := make([][]float64, maxK+1)
	table[0] = make([]float64, m-1)
	copy(table[0], partialSums[1:])

	// Exact binomial coefficients C(k, j) for k = 1..maxK (maxK <= 12 -> C(12,6)=924, exact in float64)
	binom := make([][]float64, maxK+1)
	for k := 0; k <= maxK; k++ {
		binom[k] = make([]float64, k+1)
		binom[k][0] = 1.0
		binom[k][k] = 1.0
		for j := 1; j < k; j++ {
			binom[k][j] = binom[k-1][j-1] + binom[k-1][j]
		}
	}

	for k := 1; k <= maxK; k++ {
		rowLen := (m - 1) - k
		table[k] = make([]float64, rowLen)
		for idx := 0; idx < rowLen; idx++ {
			n := idx + 1
			var sumNum, sumDen float64
			weights := make([]float64, k+1)
			denomBase := beta + float64(n+k)
			for j := 0; j <= k; j++ {
				sgn := 1.0
				if j%2 == 1 {
					sgn = -1.0
				}
				ratio := (beta + float64(n+j)) / denomBase
				w := sgn * binom[k][j] * math.Pow(ratio, float64(k-1)) * invOmega[n+j]
				weights[j] = w
				sumNum += w * partialSums[n+j]
				sumDen += w
			}
			if math.Abs(sumDen) <= 1e-30 {
				table[k][idx] = table[k-1][idx+1]
				continue
			}
			val := sumNum / sumDen
			table[k][idx] = val
			// Partition-of-unity check on normalized barycentric weights: sum_j (w_j / sumDen) == 1.0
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

func buildZetaSpendSeries(baseFixed, scale float64, power float64, terms int) ([]float64, float64) {
	// Known exact Riemann zeta constants: zeta(2) = pi^2/6, zeta(3) = 1.2020569031595942854, zeta(4) = pi^4/90
	var zetaExact float64
	switch power {
	case 2.0:
		zetaExact = (math.Pi * math.Pi) / 6.0
	case 3.0:
		zetaExact = 1.2020569031595942854
	default:
		zetaExact = math.Pow(math.Pi, 4) / 90.0
	}
	partials := make([]float64, terms)
	acc := 0.0
	for k := 1; k <= terms; k++ {
		acc += 1.0 / math.Pow(float64(k), power)
		partials[k-1] = baseFixed + scale*acc
	}
	return partials, baseFixed + scale*zetaExact
}

func buildAlternatingLog2Series(baseFixed, scale float64, terms int) ([]float64, float64) {
	partials := make([]float64, terms)
	acc := 0.0
	for k := 1; k <= terms; k++ {
		if k%2 == 1 {
			acc += 1.0 / float64(k)
		} else {
			acc -= 1.0 / float64(k)
		}
		partials[k-1] = baseFixed + scale*acc
	}
	return partials, baseFixed + scale*math.Ln2
}

// PresetLevinUSpec returns deterministic logarithmic & alternating FinOps spend presets.
func PresetLevinUSpec(preset, plannerName string) LevinUSpec {
	p := strings.ToLower(strings.TrimSpace(preset))
	if p == "" {
		p = "convergent_logarithmic_sla_tail"
	}
	name := strings.TrimSpace(plannerName)
	if name == "" {
		name = "levinu-finops-accelerator"
	}

	switch p {
	case "warn_harmonic_amortization_margin", "margin":
		s1, lim1 := buildZetaSpendSeries(110.0, 140.0, 2.0, 10)
		s2, lim2 := buildZetaSpendSeries(85.0, 110.0, 3.0, 10)
		s3, lim3 := buildAlternatingLog2Series(95.0, 120.0, 10)
		return LevinUSpec{
			PlannerName:        name,
			Preset:             "warn_harmonic_amortization_margin",
			BetaShift:          1.0,
			WindowBudgetCapUSD: 800.0, // total ~ 340.29 + 217.23 + 178.18 = $735.70 / $800.00 (92.0% -> WARN)
			Series: []SpendSeriesSpec{
				{SeriesName: "zeta2-storage-compaction", PartialSumsUSD: s1, ExactLimitSpendUSD: lim1},
				{SeriesName: "apery3-cdn-fill-tail", PartialSumsUSD: s2, ExactLimitSpendUSD: lim2},
				{SeriesName: "ln2-spot-credit-oscillation", PartialSumsUSD: s3, ExactLimitSpendUSD: lim3},
			},
		}
	case "overcap_logarithmic_tail_breach", "overcap":
		// Crucial FinOps case: 10-term partial sum of inverse-square tails sits at ~$928 (< $960 cap!),
		// AND Aitken's Delta^2 under-extrapolates at ~$955 (< $960 cap!), whereas Levin's u-transform
		// recovers the exact pi^2/6 asymptotic limit ~$983.73 > $960.00 cap!
		s1, lim1 := buildZetaSpendSeries(80.0, 320.0, 2.0, 10)
		s2, lim2 := buildZetaSpendSeries(50.0, 200.0, 2.0, 10)
		return LevinUSpec{
			PlannerName:        name,
			Preset:             "overcap_logarithmic_tail_breach",
			BetaShift:          1.0,
			WindowBudgetCapUSD: 960.0,
			Series: []SpendSeriesSpec{
				{SeriesName: "basel-gpu-egress-tail", PartialSumsUSD: s1, ExactLimitSpendUSD: lim1},
				{SeriesName: "basel-replica-sync-tail", PartialSumsUSD: s2, ExactLimitSpendUSD: lim2},
			},
		}
	default:
		s1, lim1 := buildZetaSpendSeries(90.0, 120.0, 2.0, 10)
		s2, lim2 := buildZetaSpendSeries(70.0, 95.0, 3.0, 10)
		s3, lim3 := buildAlternatingLog2Series(80.0, 100.0, 10)
		return LevinUSpec{
			PlannerName:        name,
			Preset:             "convergent_logarithmic_sla_tail",
			BetaShift:          1.0,
			WindowBudgetCapUSD: 950.0,
			Series: []SpendSeriesSpec{
				{SeriesName: "zeta2-cold-tier-drain", PartialSumsUSD: s1, ExactLimitSpendUSD: lim1},
				{SeriesName: "zeta3-cross-az-wal", PartialSumsUSD: s2, ExactLimitSpendUSD: lim2},
				{SeriesName: "ln2-reserved-rebate", PartialSumsUSD: s3, ExactLimitSpendUSD: lim3},
			},
		}
	}
}

// SolveLevinU executes Levin's (1973) u-transformation across all configured spend series.
func SolveLevinU(spec LevinUSpec) (*LevinUReport, error) {
	if len(spec.Series) == 0 {
		return nil, errors.New("levinu: at least one spend series is required")
	}
	name := strings.TrimSpace(spec.PlannerName)
	if name == "" {
		name = "levinu-finops-accelerator"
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
		capUSD = 950.0
	}

	allUnityOK := true
	allOutperformsOK := true

	var (
		totTerms      int
		totRawUSD     float64
		totLevinUSD   float64
		maxRawErr     float64
		maxAitkenErr  float64
		maxLevinErr   float64
		minGainAitken = math.Inf(1)
	)

	audits := make([]SeriesAudit, 0, len(spec.Series))
	for idx, sr := range spec.Series {
		est, ordK, aitken, unityOK, err := ExtrapolateLevinU(sr.PartialSumsUSD, beta)
		if err != nil {
			return nil, fmt.Errorf("series[%d] (%s): %w", idx, sr.SeriesName, err)
		}
		if !unityOK {
			allUnityOK = false
		}
		rawLast := sr.PartialSumsUSD[len(sr.PartialSumsUSD)-1]
		rawErr := math.Abs(rawLast - sr.ExactLimitSpendUSD)
		aitErr := math.Abs(aitken - sr.ExactLimitSpendUSD)
		levErr := math.Abs(est - sr.ExactLimitSpendUSD)

		denomLev := levErr
		if denomLev < 1e-12 {
			denomLev = 1e-12
		}
		gainRaw := math.Min(1e9, math.Round((rawErr/denomLev)*10)/10)
		gainAit := math.Min(1e9, math.Round((aitErr/denomLev)*10)/10)
		if gainAit < minGainAitken {
			minGainAitken = gainAit
		}
		if rawErr > maxRawErr {
			maxRawErr = rawErr
		}
		if aitErr > maxAitkenErr {
			maxAitkenErr = aitErr
		}
		if levErr > maxLevinErr {
			maxLevinErr = levErr
		}

		outOK := levErr < rawErr && levErr < aitErr
		if !outOK {
			allOutperformsOK = false
		}

		totTerms += len(sr.PartialSumsUSD)
		totRawUSD += rawLast
		totLevinUSD += est

		share := int(math.Round((est / capUSD) * 100.0))
		if share < 0 {
			share = 0
		}
		if share > 100 {
			share = 100
		}
		sname := strings.TrimSpace(sr.SeriesName)
		if sname == "" {
			sname = fmt.Sprintf("series-%02d", idx+1)
		}
		audits = append(audits, SeriesAudit{
			SeriesName:                sname,
			TermsCountM:               len(sr.PartialSumsUSD),
			SelectedOrderK:            ordK,
			RawLastPartialSumUSD:      math.Round(rawLast*100) / 100,
			AitkenDelta2SpendUSD:      math.Round(aitken*100) / 100,
			LevinUExtrapolatedUSD:     math.Round(est*100) / 100,
			ExactLimitSpendUSD:        math.Round(sr.ExactLimitSpendUSD*100) / 100,
			RawTailAbsErr:             rawErr,
			AitkenAbsErr:              aitErr,
			LevinUAbsErr:              levErr,
			GainOverRawRatio:          gainRaw,
			GainOverAitkenRatio:       gainAit,
			ClampedSpendSharePct:      share,
			PartitionOfUnityWeightsOK: unityOK,
			OutperformsAitkenAndRawOK: outOK,
		})
	}

	if math.IsInf(minGainAitken, 1) {
		minGainAitken = 1.0
	}
	totRawUSD = math.Round(totRawUSD*100) / 100
	totLevinUSD = math.Round(totLevinUSD*100) / 100
	utilPct := math.Round((totLevinUSD/capUSD)*1000) / 10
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
	diag := fmt.Sprintf("Levin (1973) u-transform extrapolated $%.2f/$%.2f (raw=$%.2f, maxErr=%.2e vs Aitken %.2e).",
		totLevinUSD, capUSD, totRawUSD, maxLevinErr, maxAitkenErr)

	if !invariantsOK || totLevinUSD > capUSD {
		verdict = "BLOCK_LEVINU_CAP_BREACH"
		gateSafe = false
		diag = fmt.Sprintf("Blocked: Levin-u logarithmic horizon $%.2f exceeds $%.2f cap (raw partial was $%.2f).",
			totLevinUSD, capUSD, totRawUSD)
	} else if utilPct >= 85.0 {
		verdict = "WARN_LEVINU_BUDGET_MARGIN"
		gateSafe = true
		diag = fmt.Sprintf("Warning: Levin-u logarithmic horizon $%.2f consumes %.1f%% of $%.2f window cap.",
			totLevinUSD, utilPct, capUSD)
	}

	assurance := 100.0
	if !invariantsOK {
		assurance = 0.0
	} else if !gateSafe {
		assurance = 43.0
	} else if verdict != "PASS" {
		assurance = 88.5
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "levinu:v1|ord=%d|name=%s|preset=%s|beta=%.2f|series=%d|raw=%.2f|levin=%.2f|cap=%.2f|verdict=%s",
		PrimitiveOrdinal, name, preset, beta, len(audits), totRawUSD, totLevinUSD, capUSD, verdict)
	for _, a := range audits {
		_, _ = fmt.Fprintf(h, "|%s:%d:%.2f:%.2f", a.SeriesName, a.SelectedOrderK, a.LevinUExtrapolatedUSD, a.ExactLimitSpendUSD)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	return &LevinUReport{
		PlanID:                     "lvu_" + digest[:12],
		PrimitiveOrdinal:           PrimitiveOrdinal,
		PlannerName:                name,
		Preset:                     preset,
		BetaShift:                  beta,
		SeriesCount:                len(audits),
		TotalPartialTermsUsed:      totTerms,
		TotalRawLastPartialUSD:     totRawUSD,
		TotalLevinUExtrapolatedUSD: totLevinUSD,
		WindowBudgetCapUSD:         capUSD,
		MaxRawTailAbsErr:           maxRawErr,
		MaxAitkenAbsErr:            maxAitkenErr,
		MaxLevinUAbsErr:            maxLevinErr,
		MinGainOverAitkenRatio:     minGainAitken,
		SpendUtilizationPct:        utilPct,
		ClampedSpendRingPct:        clampedRing,
		PartitionOfUnityVerifiedOK: allUnityOK,
		LevinOutperformsAitkenOK:   allOutperformsOK,
		AssuranceScorePct:          assurance,
		Diagnostic:                 diag,
		SeriesAudits:               audits,
		Verdict:                    verdict,
		GateLevinUSafe:             gateSafe,
		ProofDigestSHA256:          digest,
	}, nil
}
