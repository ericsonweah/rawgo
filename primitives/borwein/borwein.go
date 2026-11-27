// Package borwein implements the 536th standalone RawGo primitive:
// P. Borwein (Constructive Approximation 11:1-9, 1995, "An Efficient Algorithm
// for the Riemann Zeta Function") and H. Cohen, F. Rodriguez Villegas & D. Zagier
// (Experimental Mathematics 9(1):3-12, 2000, "Convergence Acceleration of
// Alternating Series", Algorithm 1) Chebyshev-polynomial hyper-exponential
// linear accelerator with error decay (3 + 2*sqrt(2))^-n (~5.8284^-n) and
// strictly positive convex barycentric partial-sum weights (zero subtractive
// denominator singularities) for oscillatory FinOps credit/burn settlement.
//
// Zero third-party dependencies. Zero sibling RawGo primitive imports.
package borwein

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for borwein.
const PrimitiveOrdinal = 536

// BorweinDecayBase is 3 + 2*sqrt(2) ~= 5.8284271247461903.
var BorweinDecayBase = 3.0 + 2.0*math.Sqrt2

// AlternatingLedgerSeries defines an alternating FinOps credit/rebate/burn stream
// BaseOffsetUSD + ScaleUSD * sum_{k=0}^infty (-1)^k * Magnitudes[k].
type AlternatingLedgerSeries struct {
	SeriesName    string    `json:"series_name"`
	BaseOffsetUSD float64   `json:"base_offset_usd"`
	ScaleUSD      float64   `json:"scale_usd"`
	Magnitudes    []float64 `json:"magnitudes"` // non-negative unsigned term magnitudes a_k
	ExactLimitUSD float64   `json:"exact_limit_usd"`
}

// BorweinSpec configures a multi-series Borwein (1995) / Cohen-Villegas-Zagier (2000) settlement plan.
type BorweinSpec struct {
	PlannerName        string                    `json:"planner_name"`
	Preset             string                    `json:"preset"`
	WindowBudgetCapUSD float64                   `json:"window_budget_cap_usd"`
	Series             []AlternatingLedgerSeries `json:"series"`
}

// BorweinSeriesAudit records Chebyshev acceleration accuracy vs Euler binomial and raw partial sums.
type BorweinSeriesAudit struct {
	SeriesName                 string  `json:"series_name"`
	TermsCountN                int     `json:"terms_count_n"`
	RawLastPartialSumUSD       float64 `json:"raw_last_partial_sum_usd"`
	EulerBinomialSumUSD        float64 `json:"euler_binomial_sum_usd"`
	BorweinChebyshevSumUSD     float64 `json:"borwein_chebyshev_sum_usd"`
	ExactLimitUSD              float64 `json:"exact_limit_usd"`
	RawTailAbsErr              float64 `json:"raw_tail_abs_err"`
	EulerAbsErr                float64 `json:"euler_abs_err"`
	BorweinChebyshevAbsErr     float64 `json:"borwein_chebyshev_abs_err"`
	TheoreticalDecayFactor     float64 `json:"theoretical_decay_factor"`
	GainOverRawRatio           float64 `json:"gain_over_raw_ratio"`
	GainOverEulerRatio         float64 `json:"gain_over_euler_ratio"`
	ClampedSpendSharePct       int     `json:"clamped_spend_share_pct"`
	ConvexPositiveWeightsOK    bool    `json:"convex_positive_weights_ok"`
	OutperformsEulerAndRawOK   bool    `json:"outperforms_euler_and_raw_ok"`
}

// BorweinReport is the auditable mathematical proof artifact for the 536th primitive.
type BorweinReport struct {
	PlanID                      string               `json:"plan_id"`
	PrimitiveOrdinal            int                  `json:"primitive_ordinal"`
	PlannerName                 string               `json:"planner_name"`
	Preset                      string               `json:"preset"`
	ChebyshevDecayBase          float64              `json:"chebyshev_decay_base"`
	SeriesCount                 int                  `json:"series_count"`
	TotalTermsEvaluated         int                  `json:"total_terms_evaluated"`
	TotalRawLastPartialUSD      float64              `json:"total_raw_last_partial_usd"`
	TotalEulerBinomialUSD       float64              `json:"total_euler_binomial_usd"`
	TotalBorweinChebyshevUSD    float64              `json:"total_borwein_chebyshev_usd"`
	WindowBudgetCapUSD          float64              `json:"window_budget_cap_usd"`
	MaxRawTailAbsErr            float64              `json:"max_raw_tail_abs_err"`
	MaxEulerAbsErr              float64              `json:"max_euler_abs_err"`
	MaxBorweinChebyshevAbsErr   float64              `json:"max_borwein_chebyshev_abs_err"`
	MinGainOverEulerRatio       float64              `json:"min_gain_over_euler_ratio"`
	SpendUtilizationPct         float64              `json:"spend_utilization_pct"`
	ClampedSpendRingPct         int                  `json:"clamped_spend_ring_pct"`
	AssuranceScorePct           int                  `json:"assurance_score_pct"`
	ConvexBarycentricProvenOK   bool                 `json:"convex_barycentric_proven_ok"`
	BorweinOutperformsEulerOK   bool                 `json:"borwein_outperforms_euler_ok"`
	Diagnostic                  string               `json:"diagnostic"`
	SeriesAudits                []BorweinSeriesAudit `json:"series_audits"`
	Verdict                     string               `json:"verdict"`
	GateBorweinSafe             bool                 `json:"gate_borwein_safe"`
	ProofDigestSHA256           string               `json:"proof_digest_sha256"`
}

// AccelerateAlternating executes Cohen-Villegas-Zagier (2000, Algorithm 1) / Borwein (1995)
// Chebyshev acceleration on sum_{k=0}^infty (-1)^k * a[k] using n = len(a) unsigned magnitudes,
// and simultaneously verifies that the induced partial-sum weights form a strictly positive
// convex partition of unity summing to 1.0!
func AccelerateAlternating(a []float64) (borweinSum, eulerSum, rawSum float64, convexUnityOK bool, err error) {
	n := len(a)
	if n < 3 {
		return 0, 0, 0, false, errors.New("borwein: at least 3 alternating magnitudes are required")
	}
	for i, v := range a {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return 0, 0, 0, false, fmt.Errorf("borwein: term a[%d]=%v must be finite and >= 0", i, v)
		}
	}

	// 1. Raw alternating partial sum S_{n-1}.
	sign := 1.0
	for k := 0; k < n; k++ {
		rawSum += sign * a[k]
		sign = -sign
	}

	// 2. Classic Euler 2^{-(k+1)} binomial transform for baseline comparison:
	// sum_{k=0}^{n-1} (-1)^k a_k ~= sum_{k=0}^{n-1} (Delta^k a)_0 / 2^{k+1}.
	diff := append([]float64(nil), a...)
	pow2 := 0.5
	for k := 0; k < n; k++ {
		eulerSum += diff[0] * pow2
		pow2 *= 0.5
		for j := 0; j < n-1-k; j++ {
			diff[j] = diff[j] - diff[j+1]
		}
	}

	// 3. Cohen-Villegas-Zagier (2000, Algorithm 1) Chebyshev recurrence:
	// d = ((3 + 2*sqrt(2))^n + (3 - 2*sqrt(2))^n) / 2
	d := math.Pow(BorweinDecayBase, float64(n))
	d = 0.5 * (d + 1.0/d)

	b := -1.0
	c := -d
	s := 0.0
	// Track positive combinatorial increments w_k = |b_k| / d to prove strict convexity:
	// Notice b_0 = -1 (|b_0| = 1) and for k >= 0, |b_{k+1}| = (n^2 - k^2)/((k+0.5)*(k+1)) * |b_k| > 0,
	// with sum_{k=0}^n |b_k| == d identically!
	weightSum := 0.0
	allPos := true
	nf := float64(n)

	for k := 0; k < n; k++ {
		absB := math.Abs(b)
		if absB <= 0 {
			allPos = false
		}
		weightSum += absB

		c = b - c
		s += c * a[k]
		kf := float64(k)
		b = ((kf + nf) * (kf - nf)) / ((kf + 0.5) * (kf + 1.0)) * b
	}
	// Include final |b_n| term (k = n -> b became 0 after k=n-1? Check: at k=0, kf-nf = -n;
	// wait: in CVZ Algorithm 1, k runs 0..n-1: for n=2, before k=0: |b|=1; after k=0: |b|=8;
	// after k=1: kf-nf = 1-2 = -1 -> |b| = (3*1)/(1.5*2)*8 = 8! Total 1 + 8 + 8 = 17 == d!).
	absFinalB := math.Abs(b)
	if absFinalB <= 0 {
		allPos = false
	}
	weightSum += absFinalB

	borweinSum = s / d
	unityErr := math.Abs(weightSum/d - 1.0)
	convexUnityOK = allPos && unityErr < 1e-11
	return borweinSum, eulerSum, rawSum, convexUnityOK, nil
}

// PresetBorweinSpec returns deterministic FinOps alternating settlement presets
// ("chebyshev_rebate_equilibrium", "warn_chebyshev_cap_margin", "overcap_chebyshev_burn_breach").
func PresetBorweinSpec(preset, plannerName string) BorweinSpec {
	name := strings.TrimSpace(plannerName)
	if name == "" {
		name = "borwein-chebyshev-finops-536"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "chebyshev_rebate_equilibrium"
	}

	const nTerms = 16
	// Series 1: Leibniz-schedule reserved-spot rebate oscillation: sum (-1)^k / (2k+1) = pi/4
	leibniz := make([]float64, nTerms)
	// Series 2: Logarithmic egress credit oscillation: sum (-1)^k / (k+1) = ln(2)
	ln2 := make([]float64, nTerms)
	// Series 3: Basel-alternating Dirichlet eta(2) storage tier rebate: sum (-1)^k / (k+1)^2 = pi^2 / 12
	eta2 := make([]float64, nTerms)

	for k := 0; k < nTerms; k++ {
		kf := float64(k)
		leibniz[k] = 1.0 / (2.0*kf + 1.0)
		ln2[k] = 1.0 / (kf + 1.0)
		eta2[k] = 1.0 / ((kf + 1.0) * (kf + 1.0))
	}

	scaleFactor := 1.0
	capUSD := 1200.0
	switch p {
	case "warn_chebyshev_cap_margin":
		scaleFactor = 1.24 // pushes total settled spend into ~88-96% warning band of $1,200 cap
	case "overcap_chebyshev_burn_breach":
		scaleFactor = 1.55 // pushes total settled spend above $1,200 cap -> BLOCK
	default:
		p = "chebyshev_rebate_equilibrium"
	}

	s1Base, s1Scale := 180.0*scaleFactor, 240.0*scaleFactor
	s2Base, s2Scale := 150.0*scaleFactor, 210.0*scaleFactor
	s3Base, s3Scale := 120.0*scaleFactor, 180.0*scaleFactor

	return BorweinSpec{
		PlannerName:        name,
		Preset:             p,
		WindowBudgetCapUSD: capUSD,
		Series: []AlternatingLedgerSeries{
			{
				SeriesName:    "spot-rebate-leibniz-tier",
				BaseOffsetUSD: s1Base,
				ScaleUSD:      s1Scale,
				Magnitudes:    leibniz,
				ExactLimitUSD: s1Base + s1Scale*(math.Pi/4.0),
			},
			{
				SeriesName:    "cdn-egress-harmonic-credits",
				BaseOffsetUSD: s2Base,
				ScaleUSD:      s2Scale,
				Magnitudes:    ln2,
				ExactLimitUSD: s2Base + s2Scale*math.Ln2,
			},
			{
				SeriesName:    "nvme-snapshot-dirichlet-eta2",
				BaseOffsetUSD: s3Base,
				ScaleUSD:      s3Scale,
				Magnitudes:    eta2,
				ExactLimitUSD: s3Base + s3Scale*(math.Pi*math.Pi/12.0),
			},
		},
	}
}

// SolveBorwein executes Borwein (1995) / Cohen-Villegas-Zagier (2000) Chebyshev acceleration
// across all configured FinOps alternating series and produces an auditable proof report.
func SolveBorwein(spec BorweinSpec) (*BorweinReport, error) {
	name := strings.TrimSpace(spec.PlannerName)
	if name == "" {
		name = "borwein-chebyshev-finops-536"
	}
	if len(spec.Series) == 0 {
		return nil, errors.New("borwein: at least one alternating series is required")
	}
	capUSD := spec.WindowBudgetCapUSD
	if capUSD <= 0 {
		capUSD = 1200.0
	}

	audits := make([]BorweinSeriesAudit, 0, len(spec.Series))
	totalTerms := 0
	totalRaw := 0.0
	totalEuler := 0.0
	totalBorwein := 0.0
	maxRawErr := 0.0
	maxEulerErr := 0.0
	maxBorweinErr := 0.0
	minGainEuler := math.MaxFloat64

	allConvexOK := true
	allBeatEulerOK := true

	for _, sr := range spec.Series {
		bUnit, eUnit, rUnit, convexOK, err := AccelerateAlternating(sr.Magnitudes)
		if err != nil {
			return nil, fmt.Errorf("series %s: %w", sr.SeriesName, err)
		}
		rawUSD := sr.BaseOffsetUSD + sr.ScaleUSD*rUnit
		eulerUSD := sr.BaseOffsetUSD + sr.ScaleUSD*eUnit
		borweinUSD := sr.BaseOffsetUSD + sr.ScaleUSD*bUnit

		rawErr := math.Abs(rawUSD - sr.ExactLimitUSD)
		eulerErr := math.Abs(eulerUSD - sr.ExactLimitUSD)
		borweinErr := math.Abs(borweinUSD - sr.ExactLimitUSD)

		denom := borweinErr
		if denom < 1e-15 {
			denom = 1e-15
		}
		gainRaw := rawErr / denom
		gainEuler := eulerErr / denom
		if gainEuler < minGainEuler {
			minGainEuler = gainEuler
		}

		beats := borweinErr < eulerErr && eulerErr < rawErr
		if !convexOK {
			allConvexOK = false
		}
		if !beats {
			allBeatEulerOK = false
		}

		totalTerms += len(sr.Magnitudes)
		totalRaw += rawUSD
		totalEuler += eulerUSD
		totalBorwein += borweinUSD
		if rawErr > maxRawErr {
			maxRawErr = rawErr
		}
		if eulerErr > maxEulerErr {
			maxEulerErr = eulerErr
		}
		if borweinErr > maxBorweinErr {
			maxBorweinErr = borweinErr
		}

		audits = append(audits, BorweinSeriesAudit{
			SeriesName:               sr.SeriesName,
			TermsCountN:              len(sr.Magnitudes),
			RawLastPartialSumUSD:     rawUSD,
			EulerBinomialSumUSD:      eulerUSD,
			BorweinChebyshevSumUSD:   borweinUSD,
			ExactLimitUSD:            sr.ExactLimitUSD,
			RawTailAbsErr:            rawErr,
			EulerAbsErr:              eulerErr,
			BorweinChebyshevAbsErr:   borweinErr,
			TheoreticalDecayFactor:   math.Pow(BorweinDecayBase, -float64(len(sr.Magnitudes))),
			GainOverRawRatio:         gainRaw,
			GainOverEulerRatio:       gainEuler,
			ConvexPositiveWeightsOK:  convexOK,
			OutperformsEulerAndRawOK: beats,
		})
	}

	for i := range audits {
		share := 0
		if totalBorwein > 0 {
			share = int((audits[i].BorweinChebyshevSumUSD/totalBorwein)*100.0 + 0.5)
		}
		if share < 0 {
			share = 0
		}
		if share > 100 {
			share = 100
		}
		audits[i].ClampedSpendSharePct = share
	}

	utilPct := (totalBorwein / capUSD) * 100.0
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
	diag := fmt.Sprintf("Borwein Chebyshev (536th) settled $%.2f/$%.2f (maxErr=%.2e vs raw $%.2f, %.0fx sharper than Euler).",
		totalBorwein, capUSD, maxBorweinErr, maxRawErr, minGainEuler)

	if !allConvexOK || !allBeatEulerOK {
		verdict = "BLOCK_BORWEIN_INVARIANT_FAULT"
		gateSafe = false
		assurance = 0
		diag = "Borwein convex barycentric unity or hyper-exponential Euler dominance invariant failed."
	} else if totalBorwein > capUSD {
		verdict = "BLOCK_BORWEIN_CAP_BREACH"
		gateSafe = false
		assurance = 22
		diag = fmt.Sprintf("Borwein Chebyshev settled spend $%.2f exceeds $%.2f budget cap (%.1f%% utilization).",
			totalBorwein, capUSD, utilPct)
	} else if utilPct >= 85.0 {
		verdict = "WARN_BORWEIN_BUDGET_MARGIN"
		gateSafe = true
		assurance = 76
		diag = fmt.Sprintf("Borwein Chebyshev settled spend $%.2f within 15%% margin of $%.2f cap (%.1f%% utilization).",
			totalBorwein, capUSD, utilPct)
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf(
		"borwein:536|%s|%s|%d|%.6f|%.2e|%s",
		name, spec.Preset, totalTerms, totalBorwein, maxBorweinErr, verdict,
	)))
	digest := hex.EncodeToString(sum[:])

	return &BorweinReport{
		PlanID:                    "brw_" + digest[:12],
		PrimitiveOrdinal:          PrimitiveOrdinal,
		PlannerName:               name,
		Preset:                    spec.Preset,
		ChebyshevDecayBase:        BorweinDecayBase,
		SeriesCount:               len(audits),
		TotalTermsEvaluated:       totalTerms,
		TotalRawLastPartialUSD:    totalRaw,
		TotalEulerBinomialUSD:     totalEuler,
		TotalBorweinChebyshevUSD:  totalBorwein,
		WindowBudgetCapUSD:        capUSD,
		MaxRawTailAbsErr:          maxRawErr,
		MaxEulerAbsErr:            maxEulerErr,
		MaxBorweinChebyshevAbsErr: maxBorweinErr,
		MinGainOverEulerRatio:     minGainEuler,
		SpendUtilizationPct:       utilPct,
		ClampedSpendRingPct:       clampedRing,
		AssuranceScorePct:         assurance,
		ConvexBarycentricProvenOK: allConvexOK,
		BorweinOutperformsEulerOK: allBeatEulerOK,
		Diagnostic:                diag,
		SeriesAudits:              audits,
		Verdict:                   verdict,
		GateBorweinSafe:           gateSafe,
		ProofDigestSHA256:         digest,
	}, nil
}
