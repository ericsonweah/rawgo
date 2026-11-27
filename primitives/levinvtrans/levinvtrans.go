// Package levinvtrans implements David Levin's (Int. J. Comput. Math. Section B 3:371-380,
// 1973, "Development of non-linear transformations for improving convergence of sequences")
// Nonlinear v-Transformation (`omega_n^(v) = Delta S_n * Delta S_{n+1} / (Delta S_n - Delta S_{n+1})`)
// Rational Sequence & Cloud FinOps Equilibrium Accelerator.
//
// PrimitiveOrdinal = 608 (Wave 96 · SQLite Schema v100 Milestone!). Zero external or sibling RawGo dependencies.
package levinvtrans

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
)

const (
	PrimitiveOrdinal = 608
	AlgorithmName    = "levin-nonlinear-v-transformation-1973"
)

var (
	ErrInsufficientTerms = errors.New("levinvtrans: at least 4 partial sums required for Levin v-transformation")
)

// LevinVSpec configures a Levin (1973) v-transformation FinOps series acceleration.
type LevinVSpec struct {
	PlannerName string    `json:"planner_name"`
	Beta        float64   `json:"beta"`
	PartialSums []float64 `json:"partial_sums"`
	ExactTarget float64   `json:"exact_target,omitempty"`
	WarnCapUSD  float64   `json:"warn_cap_usd"`
	HardCapUSD  float64   `json:"hard_cap_usd"`
}

// LevinVReport summarizes convergence acceleration, geometric kernel annihilation, and budget gate status.
type LevinVReport struct {
	PlanID                   string  `json:"plan_id"`
	PlannerName              string  `json:"planner_name"`
	PrimitiveOrdinal         int     `json:"primitive_ordinal"`
	SchemaV100Milestone      bool    `json:"schema_v100_milestone"`
	Algorithm                string  `json:"algorithm"`
	TermCount                int     `json:"term_count"`
	TransformationOrder      int     `json:"transformation_order"`
	BetaShift                float64 `json:"beta_shift"`
	RawLastPartialSumUSD     float64 `json:"raw_last_partial_sum_usd"`
	AitkenDelta2EstimateUSD  float64 `json:"aitken_delta2_estimate_usd"`
	LevinVEstimateUSD        float64 `json:"levin_v_estimate_usd"`
	EstimatedRemainderUSD    float64 `json:"estimated_remainder_usd"`
	AbsoluteErrorUSD         float64 `json:"absolute_error_usd"`
	PrecisionGainOverRaw     float64 `json:"precision_gain_over_raw"`
	GeometricKernelExactOK   bool    `json:"geometric_kernel_exact_ok"`
	WarnCapUSD               float64 `json:"warn_cap_usd"`
	HardCapUSD               float64 `json:"hard_cap_usd"`
	GateLevinVSafe           bool    `json:"gate_levin_v_safe"`
	Verdict                  string  `json:"verdict"`
	PlanDigestSHA256         string  `json:"plan_digest_sha256"`
}

func isFinite(x float64) bool {
	return !math.IsNaN(x) && !math.IsInf(x, 0)
}

// AccelerateLevinV evaluates Levin's (1973) v-transformation table across partialSums
// with shift parameter beta > 0, returning the highest stable rational approximant v_k^(n)
// and estimated truncation error |v_k^(n) - v_{k-1}^(n+1)|.
func AccelerateLevinV(partialSums []float64, beta float64) (bestEst float64, bestOrder int, estErr float64, err error) {
	m := len(partialSums)
	if m < 4 {
		return 0, 0, 0, ErrInsufficientTerms
	}
	if beta <= 0 {
		beta = 1.0
	}

	// Compute omega_n^(v) = (Delta S_n * Delta S_{n+1}) / (Delta S_n - Delta S_{n+1}) for n = 0 .. m-3,
	// paired with S_{n+1}.
	wLen := m - 2
	omega := make([]float64, wLen)
	sBase := make([]float64, wLen)
	validPrefix := 0
	for n := 0; n < wLen; n++ {
		ds0 := partialSums[n+1] - partialSums[n]
		ds1 := partialSums[n+2] - partialSums[n+1]
		if math.Abs(ds0) < 1e-300 || math.Abs(ds1) < 1e-300 {
			return partialSums[m-1], 0, 0, nil
		}
		denom := ds0 - ds1
		if math.Abs(denom) < 1e-300 {
			break
		}
		w := (ds0 * ds1) / denom
		if !isFinite(w) || math.Abs(w) < 1e-300 {
			break
		}
		omega[n] = w
		sBase[n] = partialSums[n+1]
		validPrefix++
	}
	if validPrefix < 2 {
		return partialSums[m-1], 0, math.Abs(partialSums[m-1] - partialSums[m-2]), nil
	}

	// Evaluate Levin binomial ratios v_k^(n) using normalized weights so binomial * power ratios stay O(1).
	maxK := validPrefix - 1
	if maxK > 14 {
		maxK = 14
	}

	evalOrderAt := func(n, k int) (float64, bool) {
		// Normalize 1/omega_{n+j} by max_{0<=j<=k} |omega_{n+j}| to prevent overflow/underflow.
		maxW := 0.0
		for j := 0; j <= k; j++ {
			if aw := math.Abs(omega[n+j]); aw > maxW {
				maxW = aw
			}
		}
		if maxW == 0 {
			return 0, false
		}
		var num, den float64
		binom := 1.0
		denomBase := float64(n) + beta + float64(k)
		for j := 0; j <= k; j++ {
			if j > 0 {
				binom = binom * float64(k-j+1) / float64(j)
			}
			sign := 1.0
			if j%2 == 1 {
				sign = -1.0
			}
			scale := 1.0
			if k > 1 {
				scale = math.Pow((float64(n)+beta+float64(j))/denomBase, float64(k-1))
			}
			invW := maxW / omega[n+j]
			coeff := sign * binom * scale * invW
			num += coeff * sBase[n+j]
			den += coeff
		}
		if !isFinite(num) || !isFinite(den) || math.Abs(den) < 1e-280 {
			return 0, false
		}
		val := num / den
		if !isFinite(val) {
			return 0, false
		}
		return val, true
	}

	bestEst = partialSums[m-1]
	bestOrder = 0
	estErr = math.Abs(partialSums[m-1] - partialSums[m-2])

	var prevOrderVal float64
	hasPrev := false
	for k := 1; k <= maxK; k++ {
		n := validPrefix - 1 - k
		val, ok := evalOrderAt(n, k)
		if !ok {
			break
		}
		if !hasPrev {
			bestEst = val
			bestOrder = k
			estErr = math.Abs(val - partialSums[m-1])
			prevOrderVal = val
			hasPrev = true
			continue
		}
		stepDiff := math.Abs(val - prevOrderVal)
		if stepDiff <= estErr || k <= 4 {
			estErr = stepDiff
			bestEst = val
			bestOrder = k
		}
		prevOrderVal = val
	}
	return bestEst, bestOrder, estErr, nil
}

func aitkenLast(s []float64) float64 {
	m := len(s)
	if m < 3 {
		return s[m-1]
	}
	s0, s1, s2 := s[m-3], s[m-2], s[m-1]
	d0 := s1 - s0
	d1 := s2 - s1
	dd := d1 - d0
	if math.Abs(dd) < 1e-30 {
		return s2
	}
	return s0 - (d0*d0)/dd
}

func verifyGeometricExactOneStep() bool {
	// Pure geometric series S_m = 1000 * sum_{j=0}^m (0.65)^j -> L = 1000 / 0.35
	const r = 0.65
	exact := 1000.0 / (1.0 - r)
	sums := make([]float64, 6)
	acc := 0.0
	term := 1000.0
	for i := range sums {
		acc += term
		sums[i] = acc
		term *= r
	}
	est, _, _, err := AccelerateLevinV(sums[:4], 1.0)
	return err == nil && math.Abs(est-exact) < 1e-10
}

// PresetLevinVSpec returns canonical cloud FinOps commitment presets for Wave 96 (Schema v100!).
func PresetLevinVSpec(preset, plannerName string) LevinVSpec {
	if plannerName == "" {
		plannerName = "finops-levinv-608th"
	}
	// Slowly converging alternating multi-year reservation rebate series:
	// S_N = 900 + 600 * sum_{n=1}^N (-1)^{n-1} / n  ->  900 + 600 * ln(2) = 1315.8883083359672 USD!
	exact := 900.0 + 600.0*math.Ln2
	sums := make([]float64, 14)
	acc := 900.0
	for n := 1; n <= len(sums); n++ {
		sign := 1.0
		if n%2 == 0 {
			sign = -1.0
		}
		acc += 600.0 * sign / float64(n)
		sums[n-1] = acc
	}
	warnCap := 1500.0
	hardCap := 1750.0
	switch preset {
	case "margin_levinv_drift_warn":
		warnCap = 1280.0
		hardCap = 1750.0
	case "overcap_levinv_budget_breach":
		warnCap = 1150.0
		hardCap = 1250.0
	}
	return LevinVSpec{
		PlannerName: plannerName,
		Beta:        1.0,
		PartialSums: sums,
		ExactTarget: exact,
		WarnCapUSD:  warnCap,
		HardCapUSD:  hardCap,
	}
}

// SolveLevinV runs Levin's (1973) nonlinear v-transformation and certifies budget compliance.
func SolveLevinV(spec LevinVSpec) (*LevinVReport, error) {
	est, order, remErr, err := AccelerateLevinV(spec.PartialSums, spec.Beta)
	if err != nil {
		return nil, err
	}
	name := spec.PlannerName
	if name == "" {
		name = "finops-levinv-608th"
	}
	beta := spec.Beta
	if beta <= 0 {
		beta = 1.0
	}
	rawLast := spec.PartialSums[len(spec.PartialSums)-1]
	aitken := aitkenLast(spec.PartialSums)
	geomOK := verifyGeometricExactOneStep()

	absErr := remErr
	gain := 1.0
	if spec.ExactTarget != 0 {
		absErr = math.Abs(est - spec.ExactTarget)
		rawErr := math.Abs(rawLast - spec.ExactTarget)
		if absErr > 0 {
			gain = rawErr / absErr
		} else {
			gain = 1e15
		}
	}

	verdict := "LEVIN_V_EQUILIBRIUM"
	safe := geomOK
	if !geomOK || (spec.HardCapUSD > 0 && est > spec.HardCapUSD) {
		verdict = "LEVIN_V_BUDGET_BREACH"
		safe = false
	} else if spec.WarnCapUSD > 0 && est > spec.WarnCapUSD {
		verdict = "LEVIN_V_DRIFT_WARN"
		safe = false
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s|%d|%d|%.12f|%.12f|%t|%s",
		name, PrimitiveOrdinal, order, est, absErr, geomOK, verdict)
	digest := hex.EncodeToString(h.Sum(nil))

	return &LevinVReport{
		PlanID:                  "lvv_" + digest[:16],
		PlannerName:             name,
		PrimitiveOrdinal:        PrimitiveOrdinal,
		SchemaV100Milestone:     true,
		Algorithm:               AlgorithmName,
		TermCount:               len(spec.PartialSums),
		TransformationOrder:     order,
		BetaShift:               beta,
		RawLastPartialSumUSD:    rawLast,
		AitkenDelta2EstimateUSD: aitken,
		LevinVEstimateUSD:       est,
		EstimatedRemainderUSD:   remErr,
		AbsoluteErrorUSD:        absErr,
		PrecisionGainOverRaw:    gain,
		GeometricKernelExactOK:  geomOK,
		WarnCapUSD:              spec.WarnCapUSD,
		HardCapUSD:              spec.HardCapUSD,
		GateLevinVSafe:          safe,
		Verdict:                 verdict,
		PlanDigestSHA256:        digest,
	}, nil
}
