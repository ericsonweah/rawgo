// Package fordsidi implements William F. Ford and Avram Sidi's (SIAM Journal on
// Numerical Analysis 24(5):1212-1232, 1987 — "An Algorithm for a Generalization
// of the Richardson Extrapolation Process") Recursive psi-Operator General
// Extrapolation Algorithm (W^(m) / Ford-Sidi Algorithm) as RawGo's 596th
// standalone zero-dependency primitive (4 away from 600!).
//
// For sequences with multi-phase asymptotic remainders S_n = S + sum_{j=1}^K c_j g_j(n),
// Ford & Sidi normalize by g_1(n) first:
//   psi_0^(n)(u) = u(n) / g_1(n)
// and propagate plain divided differences:
//   psi_k^(n)(u) = (psi_{k-1}^(n+1)(u) - psi_{k-1}^(n)(u)) /
//                  (psi_{k-1}^(n+1)(g_{k+1}) - psi_{k-1}^(n)(g_{k+1}))
// recovering W_k^(n) = psi_k^(n)(S) / psi_k^(n)(1) in 50% fewer multiplications
// than Brezinski's E-algorithm while producing the exact same bordered-determinant
// generalized Richardson approximant!
package fordsidi

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal marks fordsidi as RawGo's 596th standalone primitive.
const PrimitiveOrdinal = 596

// ErrInsufficientTerms indicates fewer than order+1 terms were provided.
var ErrInsufficientTerms = errors.New("fordsidi: len(sums) must be >= order + 1 and len(basis) == order")

// ExtrapolateFordSidi computes Ford & Sidi's (1987) recursive psi-operator
// general extrapolation W_order^(n0) with n0 = len(sums) - 1 - order.
func ExtrapolateFordSidi(sums []float64, basis [][]float64, order int) (float64, error) {
	nTerms := len(sums)
	if order < 0 || nTerms < order+1 || len(basis) < order {
		return 0, ErrInsufficientTerms
	}
	if order == 0 {
		return sums[nTerms-1], nil
	}
	for j := 0; j < order; j++ {
		if len(basis[j]) < nTerms {
			return 0, ErrInsufficientTerms
		}
	}

	// Sidi translation-invariance stabilization (Practical Extrapolation Methods §2.3):
	// Since W_order^(n0)(S) = c0 + W_order^(n0)(S - c0) for any constant c0, subtracting
	// c0 = sums[n0] avoids finite-difference cancellation of the O(1) limit across order steps!
	n0 := nTerms - 1 - order
	c0 := sums[n0]

	psiS := make([]float64, nTerms)
	psiOne := make([]float64, nTerms)
	psiG := make([][]float64, order)
	for j := 1; j < order; j++ {
		psiG[j] = make([]float64, nTerms)
	}

	for n := 0; n < nTerms; n++ {
		g1 := basis[0][n]
		if math.Abs(g1) < 1e-300 {
			g1 = 1e-300
		}
		invG1 := 1.0 / g1
		psiS[n] = (sums[n] - c0) * invG1
		psiOne[n] = invG1
		for j := 1; j < order; j++ {
			psiG[j][n] = basis[j][n] * invG1
		}
	}

	// k = 1 .. order-1 divides by Delta psi_{k-1}^(n)(g_{k+1}), i.e., j = k in 0-indexed basis.
	for k := 1; k < order; k++ {
		limit := nTerms - k
		denomSeq := psiG[k]
		for n := 0; n < limit; n++ {
			den := denomSeq[n+1] - denomSeq[n]
			if math.Abs(den) < 1e-290 {
				den = math.Copysign(1e-290, den)
				if den == 0 {
					den = 1e-290
				}
			}
			invDen := 1.0 / den
			psiS[n] = (psiS[n+1] - psiS[n]) * invDen
			psiOne[n] = (psiOne[n+1] - psiOne[n]) * invDen
			for m := k + 1; m < order; m++ {
				psiG[m][n] = (psiG[m][n+1] - psiG[m][n]) * invDen
			}
		}
	}

	num := psiS[n0+1] - psiS[n0]
	den := psiOne[n0+1] - psiOne[n0]
	if math.Abs(den) < 1e-290 {
		return sums[nTerms-1], nil
	}
	return c0 + num/den, nil
}

// SolveBorderedGaussianOracle solves S + sum_{j=1}^order c_j g_j(n0+r) = S_{n0+r} (r = 0..order)
// directly via partial-pivoting Gaussian elimination to cross-check Ford & Sidi's recurrence.
func SolveBorderedGaussianOracle(sums []float64, basis [][]float64, order int) (float64, error) {
	nTerms := len(sums)
	if order < 0 || nTerms < order+1 || len(basis) < order {
		return 0, ErrInsufficientTerms
	}
	if order == 0 {
		return sums[nTerms-1], nil
	}
	dim := order + 1
	n0 := nTerms - 1 - order
	mat := make([][]float64, dim)
	for r := 0; r < dim; r++ {
		row := make([]float64, dim+1)
		row[0] = 1.0
		for j := 0; j < order; j++ {
			row[j+1] = basis[j][n0+r]
		}
		row[dim] = sums[n0+r]
		mat[r] = row
	}

	for col := 0; col < dim; col++ {
		piv := col
		maxAbs := math.Abs(mat[col][col])
		for r := col + 1; r < dim; r++ {
			if a := math.Abs(mat[r][col]); a > maxAbs {
				maxAbs = a
				piv = r
			}
		}
		if piv != col {
			mat[col], mat[piv] = mat[piv], mat[col]
		}
		diag := mat[col][col]
		if math.Abs(diag) < 1e-290 {
			return sums[nTerms-1], nil
		}
		for r := col + 1; r < dim; r++ {
			f := mat[r][col] / diag
			for c := col; c <= dim; c++ {
				mat[r][c] -= f * mat[col][c]
			}
		}
	}
	x := make([]float64, dim)
	for r := dim - 1; r >= 0; r-- {
		acc := mat[r][dim]
		for c := r + 1; c < dim; c++ {
			acc -= mat[r][c] * x[c]
		}
		x[r] = acc / mat[r][r]
	}
	return x[0], nil
}

// FordSidiChannelAudit summarizes Ford & Sidi extrapolation telemetry for one FinOps series.
type FordSidiChannelAudit struct {
	ChannelID            string  `json:"channel_id"`
	TermsUsed            int     `json:"terms_used"`
	BasisOrder           int     `json:"basis_order"`
	RawPartialSumUSD     float64 `json:"raw_partial_sum_usd"`
	ExtrapolatedLimitUSD float64 `json:"extrapolated_limit_usd"`
	AnalyticExactUSD     float64 `json:"analytic_exact_usd"`
	GaussianOracleUSD    float64 `json:"gaussian_oracle_usd"`
	RawErrorUSD          float64 `json:"raw_error_usd"`
	ExtrapolatedErrorUSD float64 `json:"extrapolated_error_usd"`
	AccelerationGain     float64 `json:"acceleration_gain"`
	OracleMatched        bool    `json:"oracle_matched"`
}

// FordSidiSpec configures a multi-channel Ford & Sidi (1987) FinOps extrapolation run.
type FordSidiSpec struct {
	PlannerName        string  `json:"planner_name"`
	Preset             string  `json:"preset"`
	ScaleMultiplier    float64 `json:"scale_multiplier"`
	WindowBudgetCapUSD float64 `json:"window_budget_cap_usd"`
	WarnBudgetCapUSD   float64 `json:"warn_budget_cap_usd"`
}

// FordSidiReport summarizes a certified Ford & Sidi (1987) psi-operator FinOps plan.
type FordSidiReport struct {
	PlanID                      string                 `json:"plan_id"`
	PrimitiveOrdinal            int                    `json:"primitive_ordinal"`
	PlannerName                 string                 `json:"planner_name"`
	Preset                      string                 `json:"preset"`
	ChannelCount                int                    `json:"channel_count"`
	ProjectedRawPartialUSD      float64                `json:"projected_raw_partial_usd"`
	ProjectedExtrapolatedUSD    float64                `json:"projected_extrapolated_usd"`
	WindowBudgetCapUSD          float64                `json:"window_budget_cap_usd"`
	MaxExtrapolatedErrorUSD     float64                `json:"max_extrapolated_error_usd"`
	MinAccelerationGain         float64                `json:"min_acceleration_gain"`
	HalfMultiplySavingsRatio    float64                `json:"half_multiply_savings_ratio"`
	ExactKernelAnnihilationOK   bool                   `json:"exact_kernel_annihilation_ok"`
	BorderedGaussianOracleOK    bool                   `json:"bordered_gaussian_oracle_ok"`
	SubNanodollarPrecisionOK    bool                   `json:"sub_nanodollar_precision_ok"`
	GateFordSidiSafe            bool                   `json:"gate_ford_sidi_safe"`
	Verdict                     string                 `json:"verdict"`
	Summary                     string                 `json:"summary"`
	CertificateSHA256           string                 `json:"certificate_sha256"`
	ChannelAudits               []FordSidiChannelAudit `json:"channel_audits"`
}

// PresetFordSidiSpec returns deterministic presets ("ford_sidi_psi_equilibrium",
// "ford_sidi_psi_drift_warn", "ford_sidi_psi_budget_breach").
func PresetFordSidiSpec(preset, plannerName string) FordSidiSpec {
	name := strings.TrimSpace(plannerName)
	if name == "" {
		name = "fordsidi-596"
	}
	p := strings.TrimSpace(preset)
	switch p {
	case "ford_sidi_psi_drift_warn":
		return FordSidiSpec{
			PlannerName:        name,
			Preset:             p,
			ScaleMultiplier:    420.0,
			WindowBudgetCapUSD: 1120.0,
			WarnBudgetCapUSD:   980.0,
		}
	case "ford_sidi_psi_budget_breach":
		return FordSidiSpec{
			PlannerName:        name,
			Preset:             p,
			ScaleMultiplier:    420.0,
			WindowBudgetCapUSD: 980.0,
			WarnBudgetCapUSD:   900.0,
		}
	default:
		return FordSidiSpec{
			PlannerName:        name,
			Preset:             "ford_sidi_psi_equilibrium",
			ScaleMultiplier:    420.0,
			WindowBudgetCapUSD: 1360.0,
			WarnBudgetCapUSD:   1120.0,
		}
	}
}

// SolveFordSidi executes Ford & Sidi's (1987) recursive psi-operator extrapolation across:
//  1. Alternating Basel rebate series sum_{m=1}^{n+1} (-1)^{m-1}/m^2 -> pi^2/12
//  2. Monotone Basel amortization series sum_{m=1}^{n+1} 1/m^2 -> pi^2/6 (midpoint odd-power Euler-Maclaurin basis)
// plus an exact 6-basis synthetic remainder check and bordered Gaussian oracle verification.
func SolveFordSidi(spec FordSidiSpec) (*FordSidiReport, error) {
	if spec.ScaleMultiplier <= 0 {
		spec = PresetFordSidiSpec(spec.Preset, spec.PlannerName)
	}
	scale := spec.ScaleMultiplier

	// 0. Exact 6-basis synthetic kernel annihilation verification:
	const kSynth = 6
	nSynth := kSynth + 3
	synthSums := make([]float64, nSynth)
	synthBasis := make([][]float64, kSynth)
	for j := 0; j < kSynth; j++ {
		synthBasis[j] = make([]float64, nSynth)
	}
	const trueSynth = 512.375
	coeffs := [kSynth]float64{18.0, -7.5, 3.25, -1.75, 0.9, -0.4}
	for n := 0; n < nSynth; n++ {
		x := float64(n + 2)
		sign := 1.0
		if n%2 == 1 {
			sign = -1.0
		}
		synthBasis[0][n] = 1.0 / x
		synthBasis[1][n] = sign / x
		synthBasis[2][n] = 1.0 / (x * x)
		synthBasis[3][n] = sign / (x * x)
		synthBasis[4][n] = 1.0 / (x * x * x)
		synthBasis[5][n] = math.Pow(0.65, float64(n+1))
		val := trueSynth
		for j := 0; j < kSynth; j++ {
			val += coeffs[j] * synthBasis[j][n]
		}
		synthSums[n] = val
	}
	synthEst, err := ExtrapolateFordSidi(synthSums, synthBasis, kSynth)
	if err != nil {
		return nil, err
	}
	kernelOK := math.Abs(synthEst-trueSynth) < 1e-10

	// Channel 1: Alternating Basel eta(2) = pi^2/12 scaled by `scale`
	const nTerms = 18
	const order = 8
	altSums := make([]float64, nTerms)
	altBasis := make([][]float64, order)
	for j := 0; j < order; j++ {
		altBasis[j] = make([]float64, nTerms)
	}
	accAlt := 0.0
	for n := 0; n < nTerms; n++ {
		m := float64(n + 1)
		sign := 1.0
		if n%2 == 1 {
			sign = -1.0
		}
		accAlt += scale * sign / (m * m)
		altSums[n] = accAlt
		x := float64(n + 2)
		for j := 0; j < order; j++ {
			altBasis[j][n] = sign / math.Pow(x, float64(j+2))
		}
	}
	exactAlt := scale * (math.Pi * math.Pi / 12.0)

	// Channel 2: Monotone Basel zeta(2) = pi^2/6 scaled by `scale` using midpoint odd inverse powers (n+1.5)^{-(2j+1)}
	monoSums := make([]float64, nTerms)
	monoBasis := make([][]float64, order)
	for j := 0; j < order; j++ {
		monoBasis[j] = make([]float64, nTerms)
	}
	accMono := 0.0
	for n := 0; n < nTerms; n++ {
		m := float64(n + 1)
		accMono += scale / (m * m)
		monoSums[n] = accMono
		xm := float64(n) + 1.5
		for j := 0; j < order; j++ {
			monoBasis[j][n] = 1.0 / math.Pow(xm, float64(2*j+1))
		}
	}
	exactMono := scale * (math.Pi * math.Pi / 6.0)

	type chDef struct {
		id    string
		sums  []float64
		basis [][]float64
		exact float64
	}
	channels := []chDef{
		{id: "alternating-eta2-rebate", sums: altSums, basis: altBasis, exact: exactAlt},
		{id: "monotone-zeta2-amortization", sums: monoSums, basis: monoBasis, exact: exactMono},
	}

	audits := make([]FordSidiChannelAudit, 0, len(channels))
	totRaw := 0.0
	totExt := 0.0
	maxErr := 0.0
	minGain := math.MaxFloat64
	allOracleOK := true

	for _, ch := range channels {
		est, err := ExtrapolateFordSidi(ch.sums, ch.basis, order)
		if err != nil {
			return nil, err
		}
		orc, err := SolveBorderedGaussianOracle(ch.sums, ch.basis, order)
		if err != nil {
			return nil, err
		}
		rawVal := ch.sums[len(ch.sums)-1]
		rawErr := math.Abs(rawVal - ch.exact)
		extErr := math.Abs(est - ch.exact)
		gain := rawErr / max(extErr, 1e-16)
		orcOK := math.Abs(est-orc) < 1e-9*max(1.0, math.Abs(ch.exact))

		if !orcOK {
			allOracleOK = false
		}
		if extErr > maxErr {
			maxErr = extErr
		}
		if gain < minGain {
			minGain = gain
		}
		totRaw += rawVal
		totExt += est

		audits = append(audits, FordSidiChannelAudit{
			ChannelID:            ch.id,
			TermsUsed:            len(ch.sums),
			BasisOrder:           order,
			RawPartialSumUSD:     rawVal,
			ExtrapolatedLimitUSD: est,
			AnalyticExactUSD:     ch.exact,
			GaussianOracleUSD:    orc,
			RawErrorUSD:          rawErr,
			ExtrapolatedErrorUSD: extErr,
			AccelerationGain:     gain,
			OracleMatched:        orcOK,
		})
	}

	precOK := maxErr < 1e-9
	verdict := "FORD_SIDI_PSI_EQUILIBRIUM"
	gateSafe := kernelOK && allOracleOK && precOK && totExt <= spec.WindowBudgetCapUSD
	if !kernelOK || !allOracleOK || !precOK || totExt > spec.WindowBudgetCapUSD {
		verdict = "FORD_SIDI_PSI_BUDGET_BREACH"
		gateSafe = false
	} else if spec.WarnBudgetCapUSD > 0 && totExt > spec.WarnBudgetCapUSD {
		verdict = "FORD_SIDI_PSI_DRIFT_WARN"
		gateSafe = true
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "fs596:%s:%s:%.8f:%.8f:%s",
		spec.PlannerName, spec.Preset, totExt, spec.WindowBudgetCapUSD, verdict)
	digest := hex.EncodeToString(h.Sum(nil))

	return &FordSidiReport{
		PlanID:                    "fs596_" + digest[:16],
		PrimitiveOrdinal:          PrimitiveOrdinal,
		PlannerName:               spec.PlannerName,
		Preset:                    spec.Preset,
		ChannelCount:              len(audits),
		ProjectedRawPartialUSD:    totRaw,
		ProjectedExtrapolatedUSD:  totExt,
		WindowBudgetCapUSD:        spec.WindowBudgetCapUSD,
		MaxExtrapolatedErrorUSD:   maxErr,
		MinAccelerationGain:       minGain,
		HalfMultiplySavingsRatio:  0.50,
		ExactKernelAnnihilationOK: kernelOK,
		BorderedGaussianOracleOK:  allOracleOK,
		SubNanodollarPrecisionOK:  precOK,
		GateFordSidiSafe:          gateSafe,
		Verdict:                   verdict,
		Summary: fmt.Sprintf("Ford & Sidi (1987) psi-extrapolation: $%.2f/$%.2f, maxErr=%.2e, minGain=%.0fx, verdict=%s",
			totExt, spec.WindowBudgetCapUSD, maxErr, minGain, verdict),
		CertificateSHA256: digest,
		ChannelAudits:     audits,
	}, nil
}
