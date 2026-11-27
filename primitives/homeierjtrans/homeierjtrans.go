// Package homeierjtrans implements H. H. H. Homeier's
// (J. Comput. Appl. Math. 122(1-2):81-147, 2000) Hierarchical Iterative
// Two-Step Nonlinear J-Transformation Sequence Accelerator
// (616th standalone RawGo primitive, SQLite Schema v102, zero external or sibling dependencies).
//
// Homeier's J-transformation computes nested divided differences on nodes
// x_n = 1 / (beta + n):
//   N_n^(0) = S_n / omega_n,   D_n^(0) = 1 / omega_n
//   N_n^(j) = (N_{n+1}^(j-1) - N_n^(j-1)) / delta_{n, j-1}
//   D_n^(j) = (D_{n+1}^(j-1) - D_n^(j-1)) / delta_{n, j-1}
// with delta_{n, j-1} = x_{n+j} - x_n = 1/(beta + n + j) - 1/(beta + n).
// Because the k-th Newton divided difference [x_n, ..., x_{n+k}] annihilates
// every polynomial of degree <= k-1 in x_n = (beta + n)^(-1), J_k^(n) = N_n^(k)/D_n^(k)
// annihilates asymptotic inverse-power Poincare tails without high-power overflow.
package homeierjtrans

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

const (
	// PrimitiveOrdinal is the ecosystem-wide standalone primitive ordinal (616th).
	PrimitiveOrdinal = 616

	VerdictHomeierJEquilibrium  = "HOMEIER_J_EQUILIBRIUM"
	VerdictHomeierJDriftWarn    = "HOMEIER_J_DRIFT_WARN"
	VerdictHomeierJBudgetBreach = "HOMEIER_J_BUDGET_BREACH"
)

var (
	ErrInsufficientTerms = errors.New("homeierjtrans: partial_sums requires at least k + 3 terms for v-remainder J-transformation")
	ErrInvalidOrder      = errors.New("homeierjtrans: order k must be >= 1 and beta must be > 0")
)

// AitkenDelta2 computes Aitken's (1926) classic Delta^2 estimate on the last three partial sums.
func AitkenDelta2(partialSums []float64) float64 {
	n := len(partialSums)
	if n < 3 {
		if n == 0 {
			return 0
		}
		return partialSums[n-1]
	}
	s0, s1, s2 := partialSums[n-3], partialSums[n-2], partialSums[n-1]
	denom := s2 - 2*s1 + s0
	if math.Abs(denom) < 1e-30 {
		return s2
	}
	d0 := s1 - s0
	return s0 - (d0*d0)/denom
}

// HomeierJTransform evaluates Homeier's (2000) iterative divided-difference J_k^(n)
// transformation using remainder mode ("v_aitken" | "t_delta" | "u_levin") and shift beta > 0.
func HomeierJTransform(partialSums []float64, k int, beta float64, remainderMode string) (float64, error) {
	if k < 1 || beta <= 0 {
		return 0, ErrInvalidOrder
	}
	mode := strings.ToLower(strings.TrimSpace(remainderMode))
	if mode == "" {
		mode = "v_aitken"
	}

	minTerms := k + 2
	if mode == "v_aitken" {
		minTerms = k + 3
	}
	if len(partialSums) < minTerms {
		return 0, ErrInsufficientTerms
	}

	m := len(partialSums) - 1
	if mode == "v_aitken" {
		m = len(partialSums) - 2
	}

	num := make([]float64, m)
	den := make([]float64, m)

	for n := 0; n < m; n++ {
		var omega float64
		switch mode {
		case "t_delta":
			omega = partialSums[n+1] - partialSums[n]
		case "u_levin":
			omega = (beta + float64(n)) * (partialSums[n+1] - partialSums[n])
		default: // "v_aitken"
			d0 := partialSums[n+1] - partialSums[n]
			d1 := partialSums[n+2] - partialSums[n+1]
			diff := d0 - d1
			if math.Abs(diff) < 1e-30 {
				omega = d0
			} else {
				omega = (d0 * d1) / diff
			}
		}
		if math.Abs(omega) < 1e-30 {
			return partialSums[len(partialSums)-1], nil
		}
		num[n] = partialSums[n] / omega
		den[n] = 1.0 / omega
	}

	// Iterative Newton divided-difference recurrence on x_n = 1 / (beta + n)
	for j := 1; j <= k; j++ {
		limit := m - j
		for n := 0; n < limit; n++ {
			xn := 1.0 / (beta + float64(n))
			xnj := 1.0 / (beta + float64(n+j))
			delta := xnj - xn
			num[n] = (num[n+1] - num[n]) / delta
			den[n] = (den[n+1] - den[n]) / delta
		}
	}

	lastIdx := m - k - 1
	if lastIdx < 0 {
		lastIdx = 0
	}
	if math.Abs(den[lastIdx]) < 1e-30 || math.IsNaN(num[lastIdx]/den[lastIdx]) || math.IsInf(num[lastIdx]/den[lastIdx], 0) {
		return AitkenDelta2(partialSums), nil
	}
	return num[lastIdx] / den[lastIdx], nil
}

// VerifyInversePowerKernelExactness verifies that Homeier's J-transformation
// annihilates S_n = S* + omega_n * sum_{m=0}^{k-1} c_m * (beta+n)^(-m) to machine precision
// AND reduces identically to Aitken's Delta^2 at k = 1 under t_delta remainder.
func VerifyInversePowerKernelExactness() bool {
	const target = 1280.50
	const beta = 1.0
	const k = 4
	coeffs := [k]float64{-0.65, 0.15, -0.08, 0.03}

	// Construct partial sums whose exact t_delta differences satisfy
	// S_n - target = Delta S_n * P_{k-1}(1/(beta+n)) via backward recurrence!
	// Specifically: S_n - target = R_n, and S_{n+1} - S_n = R_{n+1} - R_n.
	// With t_delta, N_n^(0) = S_n / omega_n, and if S_n = target + omega_n * P(x_n):
	// Let omega_n = (-0.6)^n and define a synthetic t_delta test directly, OR construct R_n backwards:
	// S_{n+1} - S_n = omega_n, and S_n = target + omega_n * P(x_n) => R_{n+1} - R_n = omega_n,
	// i.e., omega_{n+1} P(x_{n+1}) - omega_n P(x_n) = omega_n => omega_{n+1} = omega_n * (1 + P(x_n)) / P(x_{n+1})!
	pVal := func(n int) float64 {
		x := 1.0 / (beta + float64(n))
		acc := 0.0
		xp := 1.0
		for m := 0; m < k; m++ {
			acc += coeffs[m] * xp
			xp *= x
		}
		return acc
	}
	const terms = 10
	omegas := make([]float64, terms)
	omegas[0] = -12.0
	for n := 0; n < terms-1; n++ {
		omegas[n+1] = omegas[n] * (1.0 + pVal(n)) / pVal(n+1)
	}
	ps := make([]float64, terms)
	for n := 0; n < terms; n++ {
		ps[n] = target + omegas[n]*pVal(n)
	}
	est, err := HomeierJTransform(ps, k, beta, "t_delta")
	if err != nil || math.Abs(est-target) > 1e-9 {
		return false
	}

	// Check k = 1 identity with Aitken Delta^2 on 3 geometric-drift terms
	tri := []float64{100.0, 140.0, 160.0}
	j1, err := HomeierJTransform(tri, 1, 1.0, "t_delta")
	if err != nil || math.Abs(j1-AitkenDelta2(tri)) > 1e-11 {
		return false
	}
	return true
}

// HomeierJSpec configures a Wave 98 (616th · SQLite Schema v102) FinOps reserve solver run.
type HomeierJSpec struct {
	PlannerName         string    `json:"planner_name"`
	Preset              string    `json:"preset"`
	TransformationOrder int       `json:"transformation_order"`
	Beta                float64   `json:"beta"`
	RemainderMode       string    `json:"remainder_mode"`
	ExactReferenceUSD   float64   `json:"exact_reference_usd"`
	WarnCapUSD          float64   `json:"warn_cap_usd"`
	HardCapUSD          float64   `json:"hard_cap_usd"`
	PartialSumsUSD      []float64 `json:"partial_sums_usd"`
}

// HomeierJReport records certified Homeier (2000) J-transformation FinOps results for Schema v102.
type HomeierJReport struct {
	PlanID                  string  `json:"plan_id"`
	PrimitiveOrdinal        int     `json:"primitive_ordinal"`
	SchemaV102Ready         bool    `json:"schema_v102_ready"`
	PlannerName             string  `json:"planner_name"`
	Preset                  string  `json:"preset"`
	TermCount               int     `json:"term_count"`
	TransformationOrder     int     `json:"transformation_order"`
	RawLastPartialSumUSD    float64 `json:"raw_last_partial_sum_usd"`
	AitkenDelta2EstimateUSD float64 `json:"aitken_delta2_estimate_usd"`
	HomeierJEstimateUSD     float64 `json:"homeier_j_estimate_usd"`
	AbsoluteErrorUSD        float64 `json:"absolute_error_usd"`
	PrecisionGainOverRaw    float64 `json:"precision_gain_over_raw"`
	DividedDiffKernelOK     bool    `json:"divided_diff_kernel_ok"`
	WarnCapUSD              float64 `json:"warn_cap_usd"`
	HardCapUSD              float64 `json:"hard_cap_usd"`
	Verdict                 string  `json:"verdict"`
	GateHomeierJSafe        bool    `json:"gate_homeier_j_safe"`
	Diagnostic              string  `json:"diagnostic"`
	ProofDigestSHA256       string  `json:"proof_digest_sha256"`
}

// PresetHomeierJSpec returns deterministic Schema v102 equilibrium, warn, and breach presets (616th).
func PresetHomeierJSpec(preset, plannerName string) HomeierJSpec {
	name := strings.TrimSpace(plannerName)
	if name == "" {
		name = "finops-homeierj-616th"
	}
	p := strings.ToLower(strings.TrimSpace(preset))
	if p == "" {
		p = "homeier_j_schema_v102_equilibrium"
	}

	// FinOps commitment reserve series: Base $980.00 + 360 * sum_{m=1}^n (-1)^(m-1) / m
	// Exact analytic limit = 980.00 + 360.0 * ln(2) = $1,229.53298500158...
	exact := 980.0 + 360.0*math.Ln2
	const terms = 14
	ps := make([]float64, terms)
	acc := 980.0
	sign := 1.0
	for m := 1; m <= terms; m++ {
		acc += 360.0 * sign / float64(m)
		ps[m-1] = acc
		sign = -sign
	}

	warnCap := 1350.0
	hardCap := 1500.0
	switch p {
	case "margin_homeier_j_drift_warn":
		warnCap = 1200.0
		hardCap = 1350.0
	case "overcap_homeier_j_budget_breach":
		warnCap = 1150.0
		hardCap = 1200.0
	default:
		p = "homeier_j_schema_v102_equilibrium"
	}

	return HomeierJSpec{
		PlannerName:         name,
		Preset:              p,
		TransformationOrder: 7,
		Beta:                1.0,
		RemainderMode:       "v_aitken",
		ExactReferenceUSD:   exact,
		WarnCapUSD:          warnCap,
		HardCapUSD:          hardCap,
		PartialSumsUSD:      ps,
	}
}

// SolveHomeierJ evaluates Homeier's (2000) iterative J-transformation and seals a Schema v102 FinOps receipt.
func SolveHomeierJ(spec HomeierJSpec) (*HomeierJReport, error) {
	name := strings.TrimSpace(spec.PlannerName)
	if name == "" {
		name = "finops-homeierj-616th"
	}
	est, err := HomeierJTransform(spec.PartialSumsUSD, spec.TransformationOrder, spec.Beta, spec.RemainderMode)
	if err != nil {
		return nil, err
	}
	rawLast := spec.PartialSumsUSD[len(spec.PartialSumsUSD)-1]
	aitken := AitkenDelta2(spec.PartialSumsUSD)
	kernelOK := VerifyInversePowerKernelExactness()

	absErr := 0.0
	gain := 1.0
	if spec.ExactReferenceUSD != 0 {
		absErr = math.Abs(est - spec.ExactReferenceUSD)
		rawErr := math.Abs(rawLast - spec.ExactReferenceUSD)
		if absErr < 1e-15 {
			gain = rawErr / 1e-15
		} else if rawErr > 0 {
			gain = rawErr / absErr
		}
	}

	verdict := VerdictHomeierJEquilibrium
	gateSafe := kernelOK
	switch {
	case !kernelOK || (spec.HardCapUSD > 0 && est > spec.HardCapUSD):
		verdict = VerdictHomeierJBudgetBreach
		gateSafe = false
	case spec.WarnCapUSD > 0 && est > spec.WarnCapUSD:
		verdict = VerdictHomeierJDriftWarn
		gateSafe = false
	}

	diag := fmt.Sprintf("Homeier (2000) J-transformation (order k=%d, mode=%s) on %s: J_k=$%0.6f USD (raw=$%0.4f, Aitken=$%0.4f, err=%0.2e, gain=%0.2ex, kernel=%v, Schema v102) -> %s",
		spec.TransformationOrder, spec.RemainderMode, name, est, rawLast, aitken, absErr, gain, kernelOK, verdict)

	sum := sha256.Sum256([]byte(fmt.Sprintf("homeierjtrans:616:v102:%s:%s:%d:%0.8f:%0.4f:%0.4f:%v:%s",
		name, spec.Preset, spec.TransformationOrder, est, spec.WarnCapUSD, spec.HardCapUSD, kernelOK, verdict)))
	digest := hex.EncodeToString(sum[:])

	return &HomeierJReport{
		PlanID:                  "hmj_" + digest[:16],
		PrimitiveOrdinal:        PrimitiveOrdinal,
		SchemaV102Ready:         kernelOK,
		PlannerName:             name,
		Preset:                  spec.Preset,
		TermCount:               len(spec.PartialSumsUSD),
		TransformationOrder:     spec.TransformationOrder,
		RawLastPartialSumUSD:    rawLast,
		AitkenDelta2EstimateUSD: aitken,
		HomeierJEstimateUSD:     est,
		AbsoluteErrorUSD:        absErr,
		PrecisionGainOverRaw:    gain,
		DividedDiffKernelOK:     kernelOK,
		WarnCapUSD:              spec.WarnCapUSD,
		HardCapUSD:              spec.HardCapUSD,
		Verdict:                 verdict,
		GateHomeierJSafe:        gateSafe,
		Diagnostic:              diag,
		ProofDigestSHA256:       digest,
	}, nil
}
