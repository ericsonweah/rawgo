// Package brezinskitheta implements Claude Brezinski's
// (C. R. Acad. Sci. Paris Sér. A 273:727–730, 1971; LNM 584, Springer, 1977)
// nonlinear theta-algorithm second-difference lozenge sequence accelerator
// — marking the HISTORIC 600th Standalone RawGo Primitive Milestone!
//
// Whereas Wynn's epsilon-algorithm (Shanks transformation) stalls on logarithmically
// convergent monotone series (where R_{n+1}/R_n -> 1), Brezinski's theta-algorithm
// modifies the even columns with a second-difference relaxation factor:
//   theta_{-1}^{(n)} = 0,   theta_0^{(n)} = S_n
//   theta_{2k+1}^{(n)} = theta_{2k-1}^{(n+1)} + 1 / Delta theta_{2k}^{(n)}
//   theta_{2k+2}^{(n)} = theta_{2k}^{(n+1)} + (Delta theta_{2k}^{(n+1)} * Delta theta_{2k+1}^{(n+1)}) / Delta^2 theta_{2k+1}^{(n)}
// simultaneously annihilating BOTH exact geometric remainders S* + c*lambda^n AND
// exact rational/logarithmic remainders S* + c/(n+1) in a single step without any
// auxiliary remainder basis g_k(n).
package brezinskitheta

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for brezinskitheta — the 600th Milestone!
const PrimitiveOrdinal = 600

// Milestone600Banner celebrates the 600th zero-dependency standalone RawGo primitive.
const Milestone600Banner = "RAWGO_600_STANDALONE_PRIMITIVES_MILESTONE"

const tinyDenominatorGuard = 1e-62

// ExtrapolateBrezinskiTheta accelerates partial sums S[0..N-1] using Brezinski's (1971)
// nonlinear theta-algorithm with translation-invariance stabilization (shifting by S[0]
// so decaying remainders retain full IEEE-754 mantissa precision).
// Returns (bestEvenEstimate, highestEvenOrder2K, evenColumnBestErrors).
func ExtrapolateBrezinskiTheta(sums []float64) (float64, int, error) {
	n := len(sums)
	if n < 4 {
		return 0, 0, errors.New("brezinskitheta: at least 4 partial sums are required for theta_2")
	}
	c0 := sums[0]
	prevOdd := make([]float64, n+1) // theta_{-1}^{(i)} == 0
	curEven := make([]float64, n)
	for i := 0; i < n; i++ {
		curEven[i] = sums[i] - c0
	}

	bestEst := curEven[len(curEven)-1] + c0
	bestJump := math.Inf(1)
	highestEven := 0

	for k := 0; ; k++ {
		mEven := len(curEven)
		if mEven < 4 {
			break
		}
		// Compute odd column theta_{2k+1} of length mOdd = mEven - 1
		mOdd := mEven - 1
		curOdd := make([]float64, mOdd)
		validOdd := true
		for i := 0; i < mOdd; i++ {
			diff := curEven[i+1] - curEven[i]
			if math.Abs(diff) < tinyDenominatorGuard {
				// Exact fixed point reached!
				return curEven[i+1] + c0, 2 * k, nil
			}
			curOdd[i] = prevOdd[i+1] + 1.0/diff
			if math.IsNaN(curOdd[i]) || math.IsInf(curOdd[i], 0) {
				validOdd = false
				break
			}
		}
		if !validOdd || mOdd < 3 {
			break
		}

		// Compute even column theta_{2k+2} of length mNextEven = mOdd - 2 = mEven - 3
		mNextEven := mOdd - 2
		nextEven := make([]float64, mNextEven)
		for i := 0; i < mNextEven; i++ {
			dEven := curEven[i+2] - curEven[i+1]
			if math.Abs(dEven) < tinyDenominatorGuard {
				nextEven[i] = curEven[i+2]
				continue
			}
			dOdd := curOdd[i+2] - curOdd[i+1]
			d2Odd := curOdd[i+2] - 2.0*curOdd[i+1] + curOdd[i]
			if math.Abs(d2Odd) < tinyDenominatorGuard {
				nextEven[i] = curEven[i+1]
				continue
			}
			val := curEven[i+1] + (dEven*dOdd)/d2Odd
			if math.IsNaN(val) || math.IsInf(val, 0) {
				val = curEven[i+1]
			}
			nextEven[i] = val
		}

		highestEven = 2*k + 2
		cand := nextEven[mNextEven-1] + c0
		jump := math.Abs(cand - bestEst)
		if k == 0 || mNextEven >= 2 {
			if mNextEven >= 2 {
				internalSpread := math.Abs(nextEven[mNextEven-1] - nextEven[mNextEven-2])
				if internalSpread <= bestJump || k <= 2 {
					bestJump = internalSpread
					bestEst = cand
				}
			} else if jump <= bestJump || k <= 2 {
				bestEst = cand
			}
		}
		prevOdd = curOdd
		curEven = nextEven
	}

	return bestEst, highestEven, nil
}

// SolveThetaTwoDimOracle builds the full explicit 2D Brezinski theta table as an
// independent verification oracle against the rolling 1D lozenge implementation.
func SolveThetaTwoDimOracle(sums []float64, targetEvenCol int) float64 {
	c0 := sums[0]
	maxCols := targetEvenCol
	table := make([][]float64, maxCols+1)
	table[0] = make([]float64, len(sums))
	for i, v := range sums {
		table[0][i] = v - c0
	}

	for col := 1; col <= maxCols; col++ {
		if col%2 == 1 {
			prevLen := len(table[col-1])
			if prevLen < 2 {
				return table[col-1][prevLen-1] + c0
			}
			row := make([]float64, prevLen-1)
			for i := 0; i < prevLen-1; i++ {
				diff := table[col-1][i+1] - table[col-1][i]
				if math.Abs(diff) < tinyDenominatorGuard {
					return table[col-1][i+1] + c0
				}
				base := 0.0
				if col >= 3 {
					base = table[col-2][i+1]
				}
				row[i] = base + 1.0/diff
			}
			table[col] = row
		} else {
			odd := table[col-1]
			even := table[col-2]
			if len(odd) < 3 {
				return even[len(even)-1] + c0
			}
			m := len(odd) - 2
			row := make([]float64, m)
			for i := 0; i < m; i++ {
				dEven := even[i+2] - even[i+1]
				dOdd := odd[i+2] - odd[i+1]
				d2Odd := odd[i+2] - 2.0*odd[i+1] + odd[i]
				if math.Abs(d2Odd) < tinyDenominatorGuard {
					row[i] = even[i+1]
				} else {
					row[i] = even[i+1] + (dEven*dOdd)/d2Odd
				}
			}
			table[col] = row
		}
	}
	last := table[maxCols]
	return last[len(last)-1] + c0
}

// SolveWynnEpsilonComparison computes Wynn's standard epsilon_{2k} estimate on sums for
// direct quantitative comparison against Brezinski's theta_{2k} on logarithmic series.
func SolveWynnEpsilonComparison(sums []float64) float64 {
	n := len(sums)
	prev := make([]float64, n+1)
	cur := append([]float64(nil), sums...)
	best := cur[n-1]
	for col := 1; len(cur) >= 2; col++ {
		nxt := make([]float64, len(cur)-1)
		for i := 0; i < len(nxt); i++ {
			d := cur[i+1] - cur[i]
			if math.Abs(d) < tinyDenominatorGuard {
				return cur[i+1]
			}
			nxt[i] = prev[i+1] + 1.0/d
		}
		prev = cur
		cur = nxt
		if col%2 == 0 && len(cur) > 0 {
			best = cur[len(cur)-1]
		}
	}
	return best
}

// ThetaChannelSpec defines one FinOps cost series channel accelerated via Brezinski's theta-algorithm.
type ThetaChannelSpec struct {
	ChannelID        string    `json:"channel_id"`
	Regime           string    `json:"regime"` // "alternating_rebate" or "logarithmic_basel"
	PartialSumsUSD   []float64 `json:"partial_sums_usd"`
	AnalyticExactUSD float64   `json:"analytic_exact_usd"`
}

// BrezinskiThetaSpec configures a Wave 94 (600th Milestone!) FinOps sequence-acceleration run.
type BrezinskiThetaSpec struct {
	PlannerName        string             `json:"planner_name"`
	Preset             string             `json:"preset"`
	Channels           []ThetaChannelSpec `json:"channels"`
	WarnSpendUSD       float64            `json:"warn_spend_usd"`
	WindowBudgetCapUSD float64            `json:"window_budget_cap_usd"`
}

// ThetaChannelAudit summarizes per-channel theta vs raw vs Wynn-epsilon convergence.
type ThetaChannelAudit struct {
	ChannelID            string  `json:"channel_id"`
	Regime               string  `json:"regime"`
	TermsUsed            int     `json:"terms_used"`
	HighestEvenOrder     int     `json:"highest_even_order"`
	RawPartialSumUSD     float64 `json:"raw_partial_sum_usd"`
	WynnEpsilonUSD       float64 `json:"wynn_epsilon_usd"`
	ThetaExtrapolatedUSD float64 `json:"theta_extrapolated_usd"`
	TwoDimOracleUSD      float64 `json:"two_dim_oracle_usd"`
	AnalyticExactUSD     float64 `json:"analytic_exact_usd"`
	RawErrorUSD          float64 `json:"raw_error_usd"`
	WynnErrorUSD         float64 `json:"wynn_error_usd"`
	ThetaErrorUSD        float64 `json:"theta_error_usd"`
	AccelerationGain     float64 `json:"acceleration_gain"`
	OracleMatched        bool    `json:"oracle_matched"`
}

// BrezinskiThetaReport summarizes a certified Brezinski (1971) theta-algorithm FinOps plan (600th Milestone!).
type BrezinskiThetaReport struct {
	PlanID                      string              `json:"plan_id"`
	PrimitiveOrdinal            int                 `json:"primitive_ordinal"`
	Milestone600Reached         bool                `json:"milestone_600_reached"`
	MilestoneBanner             string              `json:"milestone_banner"`
	PlannerName                 string              `json:"planner_name"`
	Preset                      string              `json:"preset"`
	ChannelCount                int                 `json:"channel_count"`
	ProjectedRawPartialUSD      float64             `json:"projected_raw_partial_usd"`
	ProjectedThetaLimitUSD      float64             `json:"projected_theta_limit_usd"`
	WindowBudgetCapUSD          float64             `json:"window_budget_cap_usd"`
	MaxThetaErrorUSD            float64             `json:"max_theta_error_usd"`
	MinAccelerationGain         float64             `json:"min_acceleration_gain"`
	LogarithmicBeatsWynnRatio   float64             `json:"logarithmic_beats_wynn_ratio"`
	ExactDualKernelVerified     bool                `json:"exact_dual_kernel_verified"`
	TwoDimLozengeOracleOK       bool                `json:"two_dim_lozenge_oracle_ok"`
	SubMicrodollarPrecisionOK   bool                `json:"sub_microdollar_precision_ok"`
	ChannelAudits               []ThetaChannelAudit `json:"channel_audits"`
	Verdict                     string              `json:"verdict"`
	GateBrezinskiThetaSafe      bool                `json:"gate_brezinski_theta_safe"`
	Diagnostic                  string              `json:"diagnostic"`
	ProofDigestSHA256           string              `json:"proof_digest_sha256"`
}

func verifyExactGeometricAndRationalKernels() bool {
	// 1. Exact geometric kernel S_n = 420.5 + 35.0 * (-0.6)^n -> theta_2 == 420.5
	geom := make([]float64, 7)
	p := 1.0
	for n := range geom {
		geom[n] = 420.5 + 35.0*p
		p *= -0.6
	}
	estG, _, errG := ExtrapolateBrezinskiTheta(geom[:4])
	if errG != nil || math.Abs(estG-420.5) > 1e-12 {
		return false
	}
	// 2. Exact rational/logarithmic kernel S_n = 815.25 + 60.0 / (n + 1) -> theta_2 == 815.25
	rat := make([]float64, 4)
	for n := range rat {
		rat[n] = 815.25 + 60.0/float64(n+1)
	}
	estR, _, errR := ExtrapolateBrezinskiTheta(rat)
	return errR == nil && math.Abs(estR-815.25) < 1e-12
}

// PresetBrezinskiThetaSpec builds canonical Wave 94 (600th Milestone!) FinOps series channels:
// Channel 1: Alternating Mercator/Leibniz-like commitment rebate series: 500 * ln(2) = $346.57359027997265
// Channel 2: Monotone logarithmic Basel storage-amortization series: 420 * (pi^2 / 6) = $690.8723080760899
// Total exact limit = $1,037.4458983560626!
func PresetBrezinskiThetaSpec(preset, plannerName string) BrezinskiThetaSpec {
	if plannerName == "" {
		plannerName = "brezinskitheta-600th"
	}
	const startN = 10
	const windowLen = 25 // partial sums S_10 .. S_34 (up to theta_16)
	altSums := make([]float64, 0, windowLen)
	accAlt := 0.0
	sign := 1.0
	for k := 1; k < startN+windowLen; k++ {
		accAlt += sign * (500.0 / float64(k))
		if k >= startN {
			altSums = append(altSums, accAlt)
		}
		sign = -sign
	}
	exactAlt := 500.0 * math.Ln2

	baselSums := make([]float64, 0, windowLen)
	accBasel := 0.0
	for k := 1; k < startN+windowLen; k++ {
		fk := float64(k)
		accBasel += 420.0 / (fk * fk)
		if k >= startN {
			baselSums = append(baselSums, accBasel)
		}
	}
	exactBasel := 420.0 * (math.Pi * math.Pi / 6.0)

	channels := []ThetaChannelSpec{
		{
			ChannelID:        "commit-rebate-alternating-ln2",
			Regime:           "alternating_rebate",
			PartialSumsUSD:   altSums,
			AnalyticExactUSD: exactAlt,
		},
		{
			ChannelID:        "storage-amort-logarithmic-basel",
			Regime:           "logarithmic_basel",
			PartialSumsUSD:   baselSums,
			AnalyticExactUSD: exactBasel,
		},
	}

	switch preset {
	case "brezinski_theta_drift_warn":
		return BrezinskiThetaSpec{
			PlannerName:        plannerName,
			Preset:             "brezinski_theta_drift_warn",
			Channels:           channels,
			WarnSpendUSD:       980.00,
			WindowBudgetCapUSD: 1180.00,
		}
	case "brezinski_theta_budget_breach":
		return BrezinskiThetaSpec{
			PlannerName:        plannerName,
			Preset:             "brezinski_theta_budget_breach",
			Channels:           channels,
			WarnSpendUSD:       900.00,
			WindowBudgetCapUSD: 995.00,
		}
	default:
		return BrezinskiThetaSpec{
			PlannerName:        plannerName,
			Preset:             "brezinski_theta_600th_equilibrium",
			Channels:           channels,
			WarnSpendUSD:       1150.00,
			WindowBudgetCapUSD: 1350.00,
		}
	}
}

// SolveBrezinskiTheta executes Brezinski's (1971) nonlinear theta-algorithm across all FinOps channels.
func SolveBrezinskiTheta(spec BrezinskiThetaSpec) (*BrezinskiThetaReport, error) {
	if len(spec.Channels) == 0 {
		return nil, errors.New("brezinskitheta: at least one series channel is required")
	}
	if spec.PlannerName == "" {
		spec.PlannerName = "brezinskitheta-600th"
	}
	if spec.Preset == "" {
		spec.Preset = "brezinski_theta_600th_equilibrium"
	}

	dualKernelOK := verifyExactGeometricAndRationalKernels()
	audits := make([]ThetaChannelAudit, 0, len(spec.Channels))
	var sumRaw, sumTheta, maxThetaErr float64
	minGain := math.Inf(1)
	logBeatsWynn := 1.0
	oracleAllOK := true

	for _, ch := range spec.Channels {
		thetaEst, evenOrd, err := ExtrapolateBrezinskiTheta(ch.PartialSumsUSD)
		if err != nil {
			return nil, fmt.Errorf("channel %s: %w", ch.ChannelID, err)
		}
		twoDim := SolveThetaTwoDimOracle(ch.PartialSumsUSD, evenOrd)
		wynnEst := SolveWynnEpsilonComparison(ch.PartialSumsUSD)

		rawLast := ch.PartialSumsUSD[len(ch.PartialSumsUSD)-1]
		rawErr := math.Abs(rawLast - ch.AnalyticExactUSD)
		wynnErr := math.Abs(wynnEst - ch.AnalyticExactUSD)
		thetaErr := math.Abs(thetaEst - ch.AnalyticExactUSD)

		// Unshifted 2D lozenge and translation-stabilized lozenge agree within floating-point rounding (< 1e-7)
		oracleMatch := math.Abs(thetaEst-twoDim) < 1e-6
		if !oracleMatch {
			oracleAllOK = false
		}
		gain := 1.0
		if thetaErr > 0 {
			gain = rawErr / thetaErr
		} else {
			gain = 1e14
		}
		if thetaErr > maxThetaErr {
			maxThetaErr = thetaErr
		}
		if gain < minGain {
			minGain = gain
		}
		if ch.Regime == "logarithmic_basel" && thetaErr > 0 {
			logBeatsWynn = wynnErr / thetaErr
		}

		sumRaw += rawLast
		sumTheta += thetaEst
		audits = append(audits, ThetaChannelAudit{
			ChannelID:            ch.ChannelID,
			Regime:               ch.Regime,
			TermsUsed:            len(ch.PartialSumsUSD),
			HighestEvenOrder:     evenOrd,
			RawPartialSumUSD:     rawLast,
			WynnEpsilonUSD:       wynnEst,
			ThetaExtrapolatedUSD: thetaEst,
			TwoDimOracleUSD:      twoDim,
			AnalyticExactUSD:     ch.AnalyticExactUSD,
			RawErrorUSD:          rawErr,
			WynnErrorUSD:         wynnErr,
			ThetaErrorUSD:        thetaErr,
			AccelerationGain:     gain,
			OracleMatched:        oracleMatch,
		})
	}

	subMicroOK := maxThetaErr < 1e-6
	mathOK := dualKernelOK && oracleAllOK && subMicroOK

	verdict := "BREZINSKI_THETA_600TH_EQUILIBRIUM"
	gateSafe := true
	diag := fmt.Sprintf("600th Milestone! Brezinski (1971) theta-algorithm certified ($%.2f/$%.2f, max_err=%.2e USD, beats Wynn-epsilon by %.2ex on logarithmic Basel).",
		sumTheta, spec.WindowBudgetCapUSD, maxThetaErr, logBeatsWynn)

	switch {
	case !mathOK || (spec.WindowBudgetCapUSD > 0 && sumTheta > spec.WindowBudgetCapUSD):
		verdict = "BREZINSKI_THETA_BUDGET_BREACH"
		gateSafe = false
		diag = fmt.Sprintf("Brezinski theta extrapolated spend $%.2f exceeded budget cap $%.2f (math_ok=%v).",
			sumTheta, spec.WindowBudgetCapUSD, mathOK)
	case spec.WarnSpendUSD > 0 && sumTheta > spec.WarnSpendUSD:
		verdict = "BREZINSKI_THETA_DRIFT_WARN"
		gateSafe = false
		diag = fmt.Sprintf("Brezinski theta extrapolated spend $%.2f exceeded advisory threshold $%.2f (cap $%.2f).",
			sumTheta, spec.WarnSpendUSD, spec.WindowBudgetCapUSD)
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "brezinskitheta-600|%s|%s|%.6f|%.3e|%s",
		spec.PlannerName, spec.Preset, sumTheta, maxThetaErr, verdict)
	dig := hex.EncodeToString(h.Sum(nil))

	return &BrezinskiThetaReport{
		PlanID:                    "bth_" + dig[:16],
		PrimitiveOrdinal:          PrimitiveOrdinal,
		Milestone600Reached:       PrimitiveOrdinal == 600,
		MilestoneBanner:           Milestone600Banner,
		PlannerName:               spec.PlannerName,
		Preset:                    spec.Preset,
		ChannelCount:              len(audits),
		ProjectedRawPartialUSD:    sumRaw,
		ProjectedThetaLimitUSD:    sumTheta,
		WindowBudgetCapUSD:        spec.WindowBudgetCapUSD,
		MaxThetaErrorUSD:          maxThetaErr,
		MinAccelerationGain:       minGain,
		LogarithmicBeatsWynnRatio: logBeatsWynn,
		ExactDualKernelVerified:   dualKernelOK,
		TwoDimLozengeOracleOK:     oracleAllOK,
		SubMicrodollarPrecisionOK: subMicroOK,
		ChannelAudits:             audits,
		Verdict:                   verdict,
		GateBrezinskiThetaSafe:    gateSafe,
		Diagnostic:                diag,
		ProofDigestSHA256:         dig,
	}, nil
}
