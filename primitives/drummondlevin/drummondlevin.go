// Package drummondlevin implements J. E. Drummond's ("A Formula for Summing Divergent
// Series", Bulletin of the Australian Mathematical Society 6(1):69-84, 1972) and
// D. Levin / E. J. Weniger's ("Nonlinear Sequence Transformations for the Acceleration of
// Convergence and the Summation of Divergent Series", Comput. Phys. Rep. 10:189-371, 1989,
// Section 8.2-8.3) Pochhammer-weighted rational forward-difference sequence transformation
// (612th standalone RawGo primitive, zero external or sibling dependencies):
//
//  1. Pure Drummond polynomial-remainder operator:
//     D_k^{(n)} = Delta^k ( S_n / Delta S_n )  /  Delta^k ( 1 / Delta S_n )
//
//  2. Pochhammer-weighted Drummond-Levin inverse-factorial operator (beta > 0):
//     DL_k^{(n)} = Delta^k ( (beta + n)_k' * S_n / Delta S_n )
//                  -------------------------------------------
//                  Delta^k ( (beta + n)_k' *  1  / Delta S_n )
//
// where (beta + n + j)_{k-1} = prod_{r=0}^{k-2} (beta + n + j + r) is the Pochhammer
// rising factorial (1 when k == 1). At k == 1 both operators reduce identically to
// Aitken's Delta^2 process, while for k >= 2 DL_k^{(n)} annihilates (k-1)-term inverse-
// factorial asymptotic expansions to sub-picodollar precision.
package drummondlevin

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

const (
	// PrimitiveOrdinal marks drummondlevin as the 612th standalone RawGo primitive.
	PrimitiveOrdinal = 612
)

var (
	ErrInsufficientTerms = errors.New("drummondlevin: at least 4 partial sums are required")
	ErrNonFiniteSeries   = errors.New("drummondlevin: partial sums must be finite numbers")
)

func isFinite(x float64) bool {
	return !math.IsNaN(x) && !math.IsInf(x, 0)
}

func pochhammerRising(x float64, m int) float64 {
	if m <= 0 {
		return 1.0
	}
	prod := 1.0
	for r := 0; r < m; r++ {
		prod *= (x + float64(r))
	}
	return prod
}

// DrummondPolynomialTransform evaluates pure Drummond (1972) D_k^{(n)} without Pochhammer weights,
// annihilating exact polynomial remainders S_n = S + Delta S_n * P_{k-1}(n).
func DrummondPolynomialTransform(partialSums []float64, n, k int) (float64, bool) {
	if k < 0 || n < 0 || n+k+1 >= len(partialSums) {
		return 0, false
	}
	if k == 0 {
		return partialSums[n], isFinite(partialSums[n])
	}
	num := make([]float64, k+1)
	den := make([]float64, k+1)
	for j := 0; j <= k; j++ {
		ds := partialSums[n+j+1] - partialSums[n+j]
		if math.Abs(ds) < 1e-280 || !isFinite(ds) {
			return 0, false
		}
		inv := 1.0 / ds
		num[j] = partialSums[n+j] * inv
		den[j] = inv
	}
	for step := 1; step <= k; step++ {
		for j := 0; j <= k-step; j++ {
			num[j] = num[j+1] - num[j]
			den[j] = den[j+1] - den[j]
		}
	}
	if math.Abs(den[0]) < 1e-280 || !isFinite(num[0]) || !isFinite(den[0]) {
		return 0, false
	}
	est := num[0] / den[0]
	return est, isFinite(est)
}

// DrummondTransform evaluates the Pochhammer-weighted Drummond-Levin transformation DL_k^{(n)}
// (with shift parameter beta = 1.0) on partialSums[n .. n+k+1]. At k = 1, (beta+n+j)_0 = 1,
// reducing identically to Drummond's D_1^{(n)} and Aitken's Delta^2 process.
func DrummondTransform(partialSums []float64, n, k int) (float64, bool) {
	if k < 0 || n < 0 || n+k+1 >= len(partialSums) {
		return 0, false
	}
	if k == 0 {
		return partialSums[n], isFinite(partialSums[n])
	}
	const beta = 1.0
	num := make([]float64, k+1)
	den := make([]float64, k+1)
	// Scale Pochhammer weight by (k+1)^{-(k-1)} to prevent float64 overflow at high order k.
	scale := 1.0 / float64(k+1)
	for j := 0; j <= k; j++ {
		ds := partialSums[n+j+1] - partialSums[n+j]
		if math.Abs(ds) < 1e-280 || !isFinite(ds) {
			return 0, false
		}
		w := 1.0
		base := beta + float64(n+j)
		for r := 0; r < k-1; r++ {
			w *= (base + float64(r)) * scale
		}
		inv := w / ds
		num[j] = partialSums[n+j] * inv
		den[j] = inv
	}
	for step := 1; step <= k; step++ {
		for j := 0; j <= k-step; j++ {
			num[j] = num[j+1] - num[j]
			den[j] = den[j+1] - den[j]
		}
	}
	if math.Abs(den[0]) < 1e-280 || !isFinite(num[0]) || !isFinite(den[0]) {
		return 0, false
	}
	est := num[0] / den[0]
	return est, isFinite(est)
}

// AitkenDelta2 computes classical order-1 Aitken acceleration on the final 3 partial sums.
func AitkenDelta2(partialSums []float64) float64 {
	m := len(partialSums)
	if m < 3 {
		return partialSums[m-1]
	}
	s0, s1, s2 := partialSums[m-3], partialSums[m-2], partialSums[m-1]
	d0 := s1 - s0
	d1 := s2 - s1
	dd := d1 - d0
	if math.Abs(dd) < 1e-280 {
		return s2
	}
	return s0 - (d0*d0)/dd
}

// VerifyPolynomialRemainderKernel verifies BOTH:
//  1. Pure Drummond D_3^{(0)} exact annihilation on S_n = S + dS_n * P_2(n), AND
//  2. Pochhammer Drummond-Levin DL_3^{(0)} exact annihilation on inverse-Pochhammer remainders!
func VerifyPolynomialRemainderKernel() bool {
	const exactLimit = 1500.0
	p2 := func(n int) float64 {
		nf := float64(n)
		return -1.75 - 0.35*nf - 0.12*nf*nf
	}
	sPoly := make([]float64, 8)
	r := 64.0
	for n := 0; n < len(sPoly); n++ {
		sPoly[n] = exactLimit + r
		r = r * (1.0 + 1.0/p2(n))
	}
	estPoly, ok1 := DrummondPolynomialTransform(sPoly, 0, 3)
	if !ok1 || math.Abs(estPoly-exactLimit) >= 1e-9 {
		return false
	}

	// Inverse-Pochhammer kernel: (S_n - S) / dS_n = P_2(n) / pochhammerRising(1.0 + n, 2)
	invPoch := func(n int) float64 {
		return p2(n) / pochhammerRising(1.0+float64(n), 2)
	}
	sInv := make([]float64, 8)
	r2 := 48.0
	for n := 0; n < len(sInv); n++ {
		sInv[n] = exactLimit + r2
		r2 = r2 * (1.0 + 1.0/invPoch(n))
	}
	estInv, ok2 := DrummondTransform(sInv, 0, 3)
	return ok2 && math.Abs(estInv-exactLimit) < 1e-9
}

// DrummondLevinSpec configures a Drummond-Levin (1972) FinOps commitment sequence solve.
type DrummondLevinSpec struct {
	PlannerName    string    `json:"planner_name"`
	Preset         string    `json:"preset"`
	PartialSumsUSD []float64 `json:"partial_sums_usd"`
	ReferenceUSD   float64   `json:"reference_usd"`
	WarnCapUSD     float64   `json:"warn_cap_usd"`
	HardCapUSD     float64   `json:"hard_cap_usd"`
}

// DrummondLevinReport summarizes Drummond-Levin rational sequence acceleration and kernel exactness.
type DrummondLevinReport struct {
	PlanID                    string  `json:"plan_id"`
	PrimitiveOrdinal          int     `json:"primitive_ordinal"`
	PolynomialKernelCertified bool    `json:"polynomial_kernel_certified"`
	PlannerName               string  `json:"planner_name"`
	Preset                  string  `json:"preset"`
	TermCount               int     `json:"term_count"`
	TransformationOrder     int     `json:"transformation_order"`
	RawLastPartialSumUSD    float64 `json:"raw_last_partial_sum_usd"`
	AitkenDelta2EstimateUSD float64 `json:"aitken_delta2_estimate_usd"`
	DrummondEstimateUSD     float64 `json:"drummond_estimate_usd"`
	AbsoluteErrorUSD        float64 `json:"absolute_error_usd"`
	PrecisionGainOverRaw    float64 `json:"precision_gain_over_raw"`
	PolynomialKernelExactOK bool    `json:"polynomial_kernel_exact_ok"`
	WarnCapUSD              float64 `json:"warn_cap_usd"`
	HardCapUSD              float64 `json:"hard_cap_usd"`
	Verdict                 string  `json:"verdict"`
	GateDrummondLevinSafe   bool    `json:"gate_drummond_levin_safe"`
	PlanDigestSHA256        string  `json:"plan_digest_sha256"`
}

// PresetDrummondLevinSpec builds canonical FinOps commitment series for Drummond-Levin acceleration.
func PresetDrummondLevinSpec(preset, plannerName string) DrummondLevinSpec {
	name := strings.TrimSpace(plannerName)
	if name == "" {
		name = "finops-drummond-612th"
	}
	p := strings.TrimSpace(preset)

	const base = 1150.0
	ref := base
	qPow := 1.0
	for m := 0; m < 400; m++ {
		denom := float64((m + 2) * (m + 2))
		ref += 290.0 * qPow / denom
		qPow *= -0.62
	}

	const nTerms = 15
	sums := make([]float64, nTerms)
	acc := base
	qp := 1.0
	for m := 0; m < nTerms; m++ {
		denom := float64((m + 2) * (m + 2))
		acc += 290.0 * qp / denom
		sums[m] = acc
		qp *= -0.62
	}

	warnCap := 1350.0
	hardCap := 1500.0
	switch p {
	case "margin_drummond_drift_warn":
		warnCap = 1180.0
		hardCap = 1350.0
	case "overcap_drummond_budget_breach":
		warnCap = 1150.0
		hardCap = 1190.0
	default:
		if p == "" {
			p = "drummond_levin_equilibrium"
		}
	}

	return DrummondLevinSpec{
		PlannerName:    name,
		Preset:         p,
		PartialSumsUSD: sums,
		ReferenceUSD:   ref,
		WarnCapUSD:     warnCap,
		HardCapUSD:     hardCap,
	}
}

// SolveDrummondLevin evaluates the Pochhammer-weighted Drummond-Levin accelerator and verifies kernel exactness.
func SolveDrummondLevin(spec DrummondLevinSpec) (*DrummondLevinReport, error) {
	m := len(spec.PartialSumsUSD)
	if m < 4 {
		return nil, ErrInsufficientTerms
	}
	for _, v := range spec.PartialSumsUSD {
		if !isFinite(v) {
			return nil, ErrNonFiniteSeries
		}
	}

	rawLast := spec.PartialSumsUSD[m-1]
	aitken := AitkenDelta2(spec.PartialSumsUSD)

	bestOrder := m - 2
	bestEst := aitken
	for k := m - 2; k >= 1; k-- {
		if est, ok := DrummondTransform(spec.PartialSumsUSD, m-k-2, k); ok {
			bestOrder = k
			bestEst = est
			break
		}
	}

	rawErr := math.Abs(rawLast - spec.ReferenceUSD)
	absErr := math.Abs(bestEst - spec.ReferenceUSD)
	gain := 1.0
	if absErr > 0 {
		gain = rawErr / absErr
	} else if rawErr > 0 {
		gain = 1e15
	}
	polyOK := VerifyPolynomialRemainderKernel()

	verdict := "DRUMMOND_LEVIN_EQUILIBRIUM"
	gateSafe := polyOK && bestEst <= spec.WarnCapUSD && bestEst <= spec.HardCapUSD
	if !polyOK || (spec.HardCapUSD > 0 && bestEst > spec.HardCapUSD) {
		verdict = "DRUMMOND_LEVIN_BUDGET_BREACH"
		gateSafe = false
	} else if spec.WarnCapUSD > 0 && bestEst > spec.WarnCapUSD {
		verdict = "DRUMMOND_LEVIN_DRIFT_WARN"
		gateSafe = false
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "drummondlevin-612|%s|%s|%d|%d|%.12f|%.3e|%v|%s",
		spec.PlannerName, spec.Preset, m, bestOrder, bestEst, absErr, polyOK, verdict)
	digest := hex.EncodeToString(h.Sum(nil))

	return &DrummondLevinReport{
		PlanID:                    "drl612-" + digest[:16],
		PrimitiveOrdinal:          PrimitiveOrdinal,
		PolynomialKernelCertified: polyOK,
		PlannerName:               spec.PlannerName,
		Preset:                  spec.Preset,
		TermCount:               m,
		TransformationOrder:     bestOrder,
		RawLastPartialSumUSD:    rawLast,
		AitkenDelta2EstimateUSD: aitken,
		DrummondEstimateUSD:     bestEst,
		AbsoluteErrorUSD:        absErr,
		PrecisionGainOverRaw:    gain,
		PolynomialKernelExactOK: polyOK,
		WarnCapUSD:              spec.WarnCapUSD,
		HardCapUSD:              spec.HardCapUSD,
		Verdict:                 verdict,
		GateDrummondLevinSafe:   gateSafe,
		PlanDigestSHA256:        digest,
	}, nil
}
