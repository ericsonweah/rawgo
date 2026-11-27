// Package wynnepsilon implements Peter Wynn's (1956, MTAC 10(54):91-96,
// "On a Device for Computing the e_m(S_n) Transformation") non-linear lozenge
// epsilon-algorithm for Shanks' rational sequence extrapolation and asymptotic
// SLA spend convergence as RawGo's 524th standalone zero-dependency primitive.
//
// Given partial sums S_0..S_{M-1}, Wynn's lozenge table sets eps_{-1}^{(n)} = 0,
// eps_0^{(n)} = S_n, and advances via:
//   eps_{k+1}^{(n)} = eps_{k-1}^{(n+1)} + 1 / (eps_k^{(n+1)} - eps_k^{(n)})
// Even columns eps_{2m}^{(n)} yield Shanks' e_m(S_n) ([n+m / m] Pade approximants)
// without determinants, accelerating slowly decaying geometric tails, multi-exponential
// transients, and alternating series while checking lozenge cross-invariants and Aitken's Delta^2.
package wynnepsilon

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo ordinal for primitives/wynnepsilon.
const PrimitiveOrdinal = 524

// SpendSeriesSpec defines a partial-sum sequence S_0..S_{M-1} and its exact analytical limit for audit.
type SpendSeriesSpec struct {
	SeriesName         string    `json:"series_name"`
	PartialSumsUSD     []float64 `json:"partial_sums_usd"`
	ExactLimitSpendUSD float64   `json:"exact_limit_spend_usd"`
}

// WynnEpsilonSpec configures a Wynn (1956) lozenge epsilon-extrapolation FinOps plan.
type WynnEpsilonSpec struct {
	PlannerName        string            `json:"planner_name"`
	Preset             string            `json:"preset"`
	Series             []SpendSeriesSpec `json:"series"`
	WindowBudgetCapUSD float64           `json:"window_budget_cap_usd"`
}

// SeriesAudit records per-series Wynn lozenge extrapolation accuracy and invariants.
type SeriesAudit struct {
	SeriesName             string  `json:"series_name"`
	TermsCountM            int     `json:"terms_count_m"`
	EvenOrderSelected2K    int     `json:"even_order_selected_2k"`
	RawLastPartialSumUSD   float64 `json:"raw_last_partial_sum_usd"`
	AitkenCol2SpendUSD     float64 `json:"aitken_col2_spend_usd"`
	WynnExtrapolatedUSD    float64 `json:"wynn_extrapolated_usd"`
	ExactLimitSpendUSD     float64 `json:"exact_limit_spend_usd"`
	RawTailAbsErr          float64 `json:"raw_tail_abs_err"`
	WynnAbsErr             float64 `json:"wynn_abs_err"`
	AccelerationGainRatio  float64 `json:"acceleration_gain_ratio"`
	LozengeCellsEvaluated  int     `json:"lozenge_cells_evaluated"`
	GuardRegularizedCount  int     `json:"guard_regularized_count"`
	ClampedSpendSharePct   int     `json:"clamped_spend_share_pct"`
	LozengeCrossIdentityOK bool    `json:"lozenge_cross_identity_ok"`
	AitkenCol2ExactOK      bool    `json:"aitken_col2_exact_ok"`
}

// WynnEpsilonReport summarizes a complete Wynn (1956) epsilon-extrapolation FinOps settlement.
type WynnEpsilonReport struct {
	PlanID                     string        `json:"plan_id"`
	PrimitiveOrdinal           int           `json:"primitive_ordinal"`
	PlannerName                string        `json:"planner_name"`
	Preset                     string        `json:"preset"`
	SeriesCount                int           `json:"series_count"`
	TotalPartialTermsUsed      int           `json:"total_partial_terms_used"`
	TotalRawLastPartialUSD     float64       `json:"total_raw_last_partial_usd"`
	TotalWynnExtrapolatedUSD   float64       `json:"total_wynn_extrapolated_usd"`
	WindowBudgetCapUSD         float64       `json:"window_budget_cap_usd"`
	MaxRawTailAbsErr           float64       `json:"max_raw_tail_abs_err"`
	MaxWynnAbsErr              float64       `json:"max_wynn_abs_err"`
	MinAccelerationGainRatio   float64       `json:"min_acceleration_gain_ratio"`
	SpendUtilizationPct        float64       `json:"spend_utilization_pct"`
	ClampedSpendRingPct        int           `json:"clamped_spend_ring_pct"`
	LozengeIdentityVerifiedOK  bool          `json:"lozenge_identity_verified_ok"`
	ShanksCol2AitkenExactOK    bool          `json:"shanks_col2_aitken_exact_ok"`
	WynnOutperformsRawPartial  bool          `json:"wynn_outperforms_raw_partial"`
	AssuranceScorePct          float64       `json:"assurance_score_pct"`
	Diagnostic                 string        `json:"diagnostic"`
	SeriesAudits               []SeriesAudit `json:"series_audits"`
	Verdict                    string        `json:"verdict"`
	GateWynnEpsilonSafe        bool          `json:"gate_wynn_epsilon_safe"`
	ProofDigestSHA256          string        `json:"proof_digest_sha256"`
}

// ExtrapolateSeries builds Wynn's 1956 lozenge tableau over S[0..M-1] and selects the optimal even column.
func ExtrapolateSeries(partialSums []float64) (
	bestEst float64,
	bestEvenCol int,
	aitkenCol2Last float64,
	cells int,
	guarded int,
	lozengeOK bool,
	aitkenOK bool,
	err error,
) {
	m := len(partialSums)
	if m < 3 {
		return 0, 0, 0, 0, 0, false, false, errors.New("wynnepsilon: at least 3 partial sums are required")
	}

	// eps[k][n] for k = 0..m-1, n = 0..m-1-k
	eps := make([][]float64, m)
	guardedCell := make([][]bool, m)
	eps[0] = make([]float64, m)
	guardedCell[0] = make([]bool, m)
	copy(eps[0], partialSums)

	lozengeOK = true

	for k := 0; k < m-1; k++ {
		colLen := m - 1 - k
		eps[k+1] = make([]float64, colLen)
		guardedCell[k+1] = make([]bool, colLen)
		for n := 0; n < colLen; n++ {
			cells++
			prevLozengeWest := 0.0
			if k >= 1 {
				prevLozengeWest = eps[k-1][n+1]
			}
			diff := eps[k][n+1] - eps[k][n]
			scale := 1e-14 * (1.0 + math.Abs(eps[k][n+1]) + math.Abs(eps[k][n]))
			if math.Abs(diff) <= scale {
				guarded++
				guardedCell[k+1][n] = true
				sgn := 1.0
				if diff < 0 {
					sgn = -1.0
				}
				eps[k+1][n] = prevLozengeWest + sgn*1e14
				continue
			}
			val := prevLozengeWest + 1.0/diff
			eps[k+1][n] = val

			// Verify Wynn's fundamental cross-difference identity up to IEEE-754 rounding of prevLozengeWest + 1/diff:
			// |(fl(w + 1/d) - w)*d - 1| <= O(eps_mach) * (1 + |w|*|d|)
			prod := (val - prevLozengeWest) * diff
			tol := 1e-8 * (1.0 + math.Abs(prevLozengeWest)*math.Abs(diff))
			if math.Abs(prod-1.0) > tol {
				lozengeOK = false
			}
		}
	}

	// Verify Shanks e_1(S_n) == eps_2^{(n)} == Aitken's Delta^2 formula on all unguarded n = 0..m-3
	aitkenOK = true
	for n := 0; n <= m-3; n++ {
		if guardedCell[1][n] || guardedCell[1][n+1] || guardedCell[2][n] {
			continue
		}
		d1 := partialSums[n+1] - partialSums[n]
		d2 := partialSums[n+2] - 2.0*partialSums[n+1] + partialSums[n]
		if math.Abs(d2) > 1e-12*(1.0+math.Abs(partialSums[n+2])) {
			aitken := partialSums[n] - (d1*d1)/d2
			if math.Abs(eps[2][n]-aitken) > 1e-8*(1.0+math.Abs(aitken)) {
				aitkenOK = false
			}
		}
	}
	aitkenCol2Last = eps[2][m-3]

	// Select optimal non-guarded even column 2k with minimal internal Cauchy discrepancy
	bestEst = partialSums[m-1]
	bestEvenCol = 0
	bestSpread := math.Inf(1)

	for col := 2; col < m; col += 2 {
		lastIdx := len(eps[col]) - 1
		if lastIdx < 0 {
			continue
		}
		// Skip columns tainted by 0/0 stagnation guard after exact convergence
		tainted := false
		for c := 1; c <= col; c++ {
			idx := (m - 1 - c)
			if idx >= 0 && idx < len(guardedCell[c]) && guardedCell[c][idx] {
				tainted = true
				break
			}
		}
		if tainted {
			break
		}

		cand := eps[col][lastIdx]
		if math.IsNaN(cand) || math.IsInf(cand, 0) {
			continue
		}
		prevEven := eps[col-2][lastIdx+2]
		spread := math.Abs(cand - prevEven)
		if lastIdx >= 1 {
			adj := math.Abs(cand - eps[col][lastIdx-1])
			if adj < spread {
				spread = adj
			}
		}
		if spread <= bestSpread {
			bestSpread = spread
			bestEst = cand
			bestEvenCol = col
		}
	}

	return bestEst, bestEvenCol, aitkenCol2Last, cells, guarded, lozengeOK, aitkenOK, nil
}

func buildMultiExpSeries(limit float64, coeffs, bases []float64, terms int) []float64 {
	out := make([]float64, terms)
	for n := 0; n < terms; n++ {
		val := limit
		for j := range coeffs {
			val += coeffs[j] * math.Pow(bases[j], float64(n))
		}
		out[n] = val
	}
	return out
}

// PresetWynnEpsilonSpec returns deterministic FinOps asymptotic spend presets.
func PresetWynnEpsilonSpec(preset, plannerName string) WynnEpsilonSpec {
	p := strings.ToLower(strings.TrimSpace(preset))
	if p == "" {
		p = "convergent_sla_tail_forecast"
	}
	name := strings.TrimSpace(plannerName)
	if name == "" {
		name = "wynn-finops-accelerator"
	}

	switch p {
	case "warn_slow_logarithmic_margin", "margin":
		// Asymptotic total = 340 + 230 + 160 = $730.00 against $800.00 cap (91.25% -> WARN)
		return WynnEpsilonSpec{
			PlannerName:        name,
			Preset:             "warn_slow_logarithmic_margin",
			WindowBudgetCapUSD: 800.0,
			Series: []SpendSeriesSpec{
				{
					SeriesName:         "compute-autoscale-tail",
					ExactLimitSpendUSD: 340.0,
					PartialSumsUSD:     buildMultiExpSeries(340.0, []float64{-120.0, -35.0}, []float64{0.86, 0.55}, 9),
				},
				{
					SeriesName:         "egress-alternating-rebate",
					ExactLimitSpendUSD: 230.0,
					PartialSumsUSD:     buildMultiExpSeries(230.0, []float64{48.0, -18.0}, []float64{-0.78, 0.62}, 9),
				},
				{
					SeriesName:         "nvme-snapshot-amortized",
					ExactLimitSpendUSD: 160.0,
					PartialSumsUSD:     buildMultiExpSeries(160.0, []float64{-65.0}, []float64{0.84}, 7),
				},
			},
		}
	case "overcap_asymptotic_surge", "overcap":
		// Raw partial sums at n=8 sit around ~$855 (< $950 cap!), while Wynn's epsilon algorithm
		// uncovers the true asymptotic horizon limit = 540 + 380 + 220 = $1,140.00 > $950.00 cap!
		return WynnEpsilonSpec{
			PlannerName:        name,
			Preset:             "overcap_asymptotic_surge",
			WindowBudgetCapUSD: 950.0,
			Series: []SpendSeriesSpec{
				{
					SeriesName:         "gpu-burst-slow-tail",
					ExactLimitSpendUSD: 540.0,
					PartialSumsUSD:     buildMultiExpSeries(540.0, []float64{-360.0, -50.0}, []float64{0.88, 0.64}, 9),
				},
				{
					SeriesName:         "cross-region-replication",
					ExactLimitSpendUSD: 380.0,
					PartialSumsUSD:     buildMultiExpSeries(380.0, []float64{-240.0}, []float64{0.87}, 9),
				},
				{
					SeriesName:         "spot-interruption-oscillation",
					ExactLimitSpendUSD: 220.0,
					PartialSumsUSD:     buildMultiExpSeries(220.0, []float64{-130.0, 42.0}, []float64{0.85, -0.72}, 9),
				},
			},
		}
	default:
		// Asymptotic total = 285.0 + 212.5 + 145.0 = $642.50 against $950.00 cap (67.6% -> PASS)
		return WynnEpsilonSpec{
			PlannerName:        name,
			Preset:             "convergent_sla_tail_forecast",
			WindowBudgetCapUSD: 950.0,
			Series: []SpendSeriesSpec{
				{
					SeriesName:         "regional-edge-compute",
					ExactLimitSpendUSD: 285.0,
					PartialSumsUSD:     buildMultiExpSeries(285.0, []float64{-140.0, -32.0}, []float64{0.85, 0.52}, 9),
				},
				{
					SeriesName:         "tiered-egress-rebate-oscillation",
					ExactLimitSpendUSD: 212.5,
					PartialSumsUSD:     buildMultiExpSeries(212.5, []float64{55.0, -22.0}, []float64{-0.76, 0.58}, 9),
				},
				{
					SeriesName:         "wal-archive-compaction",
					ExactLimitSpendUSD: 145.0,
					PartialSumsUSD:     buildMultiExpSeries(145.0, []float64{-70.0}, []float64{0.82}, 7),
				},
			},
		}
	}
}

// SolveWynnEpsilon executes Wynn's (1956) lozenge epsilon-algorithm across all configured FinOps series.
func SolveWynnEpsilon(spec WynnEpsilonSpec) (*WynnEpsilonReport, error) {
	if len(spec.Series) == 0 {
		return nil, errors.New("wynnepsilon: at least one spend series is required")
	}
	name := strings.TrimSpace(spec.PlannerName)
	if name == "" {
		name = "wynn-finops-accelerator"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}
	capUSD := spec.WindowBudgetCapUSD
	if capUSD <= 0 {
		capUSD = 950.0
	}

	allLozengeOK := true
	allAitkenOK := true

	var (
		totalTerms   int
		totalRawUSD  float64
		totalWynnUSD float64
		maxRawErr    float64
		maxWynnErr   float64
		minGain      = math.Inf(1)
	)

	audits := make([]SeriesAudit, 0, len(spec.Series))
	for idx, sr := range spec.Series {
		est, evenCol, aitken2, cells, guarded, lozOK, aitOK, err := ExtrapolateSeries(sr.PartialSumsUSD)
		if err != nil {
			return nil, fmt.Errorf("series[%d] (%s): %w", idx, sr.SeriesName, err)
		}
		if !lozOK {
			allLozengeOK = false
		}
		if !aitOK {
			allAitkenOK = false
		}

		rawLast := sr.PartialSumsUSD[len(sr.PartialSumsUSD)-1]
		rawErr := math.Abs(rawLast - sr.ExactLimitSpendUSD)
		wynnErr := math.Abs(est - sr.ExactLimitSpendUSD)
		denom := wynnErr
		if denom < 1e-12 {
			denom = 1e-12
		}
		gain := rawErr / denom
		if gain > 1e9 {
			gain = 1e9
		}
		gain = math.Round(gain*10) / 10
		if gain < minGain {
			minGain = gain
		}
		if rawErr > maxRawErr {
			maxRawErr = rawErr
		}
		if wynnErr > maxWynnErr {
			maxWynnErr = wynnErr
		}

		totalTerms += len(sr.PartialSumsUSD)
		totalRawUSD += rawLast
		totalWynnUSD += est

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
			SeriesName:             sname,
			TermsCountM:            len(sr.PartialSumsUSD),
			EvenOrderSelected2K:    evenCol,
			RawLastPartialSumUSD:   math.Round(rawLast*100) / 100,
			AitkenCol2SpendUSD:     math.Round(aitken2*100) / 100,
			WynnExtrapolatedUSD:    math.Round(est*100) / 100,
			ExactLimitSpendUSD:     math.Round(sr.ExactLimitSpendUSD*100) / 100,
			RawTailAbsErr:          rawErr,
			WynnAbsErr:             wynnErr,
			AccelerationGainRatio:  gain,
			LozengeCellsEvaluated:  cells,
			GuardRegularizedCount:  guarded,
			ClampedSpendSharePct:   share,
			LozengeCrossIdentityOK: lozOK,
			AitkenCol2ExactOK:      aitOK,
		})
	}

	if math.IsInf(minGain, 1) {
		minGain = 1.0
	}
	totalRawUSD = math.Round(totalRawUSD*100) / 100
	totalWynnUSD = math.Round(totalWynnUSD*100) / 100
	utilPct := math.Round((totalWynnUSD/capUSD)*1000) / 10
	clampedRing := int(math.Round(utilPct))
	if clampedRing < 0 {
		clampedRing = 0
	}
	if clampedRing > 100 {
		clampedRing = 100
	}

	outperforms := maxWynnErr < maxRawErr && minGain >= 10.0
	invariantsOK := allLozengeOK && allAitkenOK && outperforms

	verdict := "PASS"
	gateSafe := true
	diag := fmt.Sprintf("Wynn (1956) lozenge epsilon-algorithm extrapolated $%.2f/$%.2f (raw partial=$%.2f, maxErr=%.2e vs raw %.2f).",
		totalWynnUSD, capUSD, totalRawUSD, maxWynnErr, maxRawErr)

	if !invariantsOK || totalWynnUSD > capUSD {
		verdict = "BLOCK_WYNNEPSILON_CAP_BREACH"
		gateSafe = false
		diag = fmt.Sprintf("Blocked: Wynn asymptotic horizon $%.2f exceeds $%.2f cap (unaccelerated partial sum was $%.2f).",
			totalWynnUSD, capUSD, totalRawUSD)
	} else if utilPct >= 85.0 {
		verdict = "WARN_WYNNEPSILON_BUDGET_MARGIN"
		gateSafe = true
		diag = fmt.Sprintf("Warning: Wynn asymptotic horizon $%.2f consumes %.1f%% of $%.2f window cap.",
			totalWynnUSD, utilPct, capUSD)
	}

	assurance := 100.0
	if !invariantsOK {
		assurance = 0.0
	} else if !gateSafe {
		assurance = 44.0
	} else if verdict != "PASS" {
		assurance = 88.5
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "wynnepsilon:v1|ord=%d|name=%s|preset=%s|series=%d|terms=%d|raw=%.2f|wynn=%.2f|cap=%.2f|verdict=%s",
		PrimitiveOrdinal, name, preset, len(audits), totalTerms, totalRawUSD, totalWynnUSD, capUSD, verdict)
	for _, a := range audits {
		_, _ = fmt.Fprintf(h, "|%s:%d:%.2f:%.2f", a.SeriesName, a.EvenOrderSelected2K, a.WynnExtrapolatedUSD, a.ExactLimitSpendUSD)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	return &WynnEpsilonReport{
		PlanID:                    "wyn_" + digest[:12],
		PrimitiveOrdinal:          PrimitiveOrdinal,
		PlannerName:               name,
		Preset:                    preset,
		SeriesCount:               len(audits),
		TotalPartialTermsUsed:     totalTerms,
		TotalRawLastPartialUSD:    totalRawUSD,
		TotalWynnExtrapolatedUSD:  totalWynnUSD,
		WindowBudgetCapUSD:        capUSD,
		MaxRawTailAbsErr:          maxRawErr,
		MaxWynnAbsErr:             maxWynnErr,
		MinAccelerationGainRatio:  minGain,
		SpendUtilizationPct:       utilPct,
		ClampedSpendRingPct:       clampedRing,
		LozengeIdentityVerifiedOK: allLozengeOK,
		ShanksCol2AitkenExactOK:   allAitkenOK,
		WynnOutperformsRawPartial: outperforms,
		AssuranceScorePct:         assurance,
		Diagnostic:                diag,
		SeriesAudits:              audits,
		Verdict:                   verdict,
		GateWynnEpsilonSafe:       gateSafe,
		ProofDigestSHA256:         digest,
	}, nil
}
