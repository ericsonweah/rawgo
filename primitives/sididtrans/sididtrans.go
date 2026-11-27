// Package sididtrans implements Avram Sidi's Generalized Nonlinear Rational
// d^(m)-Transformation for Oscillatory, Alternating & Power-Series Sequence
// Acceleration (568th standalone RawGo primitive, zero external/sibling
// dependencies), grounded in:
//   - A. Sidi (Mathematics of Computation 33(145):315-326, 1979 — "Convergence
//     Properties of Some Nonlinear Sequence Transformations")
//   - A. Sidi (Practical Extrapolation Methods: Theory and Applications,
//     Cambridge University Press, 2003, Chapter 6 — The d^(m)-Transformation).
//
// Solves the exact multi-channel asymptotic collocation system for S = lim S_n:
//   - d^(1): 1-channel logarithmic power-series basis omega_1(n) = (n+1)*Delta S_{n-1}
//     (recovers monotone zeta(2), zeta(3) tails to high precision)
//   - d^(2): 2-channel oscillatory / complex-conjugate difference basis
//     (omega_1(n) = a_n, omega_2(n) = a_{n+1}) spanning sin/cos Fourier &
//     mixed-phase Dirichlet tails sum_{j>=1} cos(j*theta)/j^2 where scalar
//     Aitken Delta^2 and monotone 1-channel transforms stagnate!
package sididtrans

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for sididtrans.
const PrimitiveOrdinal = 568

// AccelerationResult captures Sidi's d^(m) limit estimate and stability invariants.
type AccelerationResult struct {
	SelectedOrderM        int     `json:"selected_order_m"`
	SelectedDegreeP       int     `json:"selected_degree_p"`
	BestEstimate          float64 `json:"best_estimate"`
	D1Estimate            float64 `json:"d1_estimate"`
	D2Estimate            float64 `json:"d2_estimate"`
	RawLastPartial        float64 `json:"raw_last_partial"`
	AitkenEstimate        float64 `json:"aitken_estimate"`
	CollocationDimension  int     `json:"collocation_dimension"`
	CauchyStepResidual    float64 `json:"cauchy_step_residual"`
	PartitionOfUnityValid bool    `json:"partition_of_unity_valid"`
}

// SeriesSpec configures an asymptotic or oscillatory partial-sum sequence.
type SeriesSpec struct {
	SeriesName      string    `json:"series_name"`
	ConvergenceKind string    `json:"convergence_kind"`
	OrderM          int       `json:"order_m,omitempty"` // 0 = auto, 1 = d^(1), 2 = d^(2)
	PartialSums     []float64 `json:"partial_sums"`
	ExactLimitUSD   float64   `json:"exact_limit_usd"`
}

// SidiDTransSpec configures a multi-series Sidi d^(m) FinOps horizon plan.
type SidiDTransSpec struct {
	PlannerName        string       `json:"planner_name"`
	Preset             string       `json:"preset"`
	WindowBudgetCapUSD float64      `json:"window_budget_cap_usd"`
	Series             []SeriesSpec `json:"series"`
}

// SidiDTransSeriesAudit stores per-series Sidi d^(m) vs Aitken Delta^2 telemetry.
type SidiDTransSeriesAudit struct {
	SeriesName                string  `json:"series_name"`
	ConvergenceKind           string  `json:"convergence_kind"`
	SelectedOrderM            int     `json:"selected_order_m"`
	SelectedDegreeP           int     `json:"selected_degree_p"`
	TermsCountN               int     `json:"terms_count_n"`
	CollocationDim            int     `json:"collocation_dim"`
	RawLastPartialSumUSD      float64 `json:"raw_last_partial_sum_usd"`
	AitkenDelta2USD           float64 `json:"aitken_delta2_usd"`
	SidiD1USD                 float64 `json:"sidi_d1_usd"`
	SidiD2USD                 float64 `json:"sidi_d2_usd"`
	SidiBestUSD               float64 `json:"sidi_best_usd"`
	ExactLimitUSD             float64 `json:"exact_limit_usd"`
	RawTailAbsErr             float64 `json:"raw_tail_abs_err"`
	AitkenAbsErr              float64 `json:"aitken_abs_err"`
	SidiBestAbsErr            float64 `json:"sidi_best_abs_err"`
	GainOverRawRatio          float64 `json:"gain_over_raw_ratio"`
	GainOverAitkenRatio       float64 `json:"gain_over_aitken_ratio"`
	ClampedSpendSharePct      int     `json:"clamped_spend_share_pct"`
	PartitionOfUnityValidOK   bool    `json:"partition_of_unity_valid_ok"`
	OutperformsAitkenAndRawOK bool    `json:"outperforms_aitken_and_raw_ok"`
}

// SidiDTransReport is the immutable SHA-256 certificate returned by SolveSidiDTrans.
type SidiDTransReport struct {
	PlanID                    string                  `json:"plan_id"`
	PrimitiveOrdinal          int                     `json:"primitive_ordinal"`
	PlannerName               string                  `json:"planner_name"`
	Preset                    string                  `json:"preset"`
	SeriesCount               int                     `json:"series_count"`
	TotalPartialSumsEvaluated int                     `json:"total_partial_sums_evaluated"`
	TotalCollocationNodes     int                     `json:"total_collocation_nodes"`
	TotalRawLastPartialUSD    float64                 `json:"total_raw_last_partial_usd"`
	TotalSidiBestUSD          float64                 `json:"total_sidi_best_usd"`
	WindowBudgetCapUSD        float64                 `json:"window_budget_cap_usd"`
	MaxRawTailAbsErr          float64                 `json:"max_raw_tail_abs_err"`
	MaxAitkenAbsErr           float64                 `json:"max_aitken_abs_err"`
	MaxSidiBestAbsErr         float64                 `json:"max_sidi_best_abs_err"`
	MinGainOverAitkenRatio    float64                 `json:"min_gain_over_aitken_ratio"`
	SpendUtilizationPct       float64                 `json:"spend_utilization_pct"`
	ClampedSpendRingPct       int                     `json:"clamped_spend_ring_pct"`
	PartitionOfUnityAllOK     bool                    `json:"partition_of_unity_all_ok"`
	SidiOutperformsAitkenOK   bool                    `json:"sidi_outperforms_aitken_ok"`
	AssuranceScorePct         int                     `json:"assurance_score_pct"`
	Diagnostic                string                  `json:"diagnostic"`
	SeriesAudits              []SidiDTransSeriesAudit `json:"series_audits"`
	Verdict                   string                  `json:"verdict"`
	GateSidiDTransSafe        bool                    `json:"gate_sididtrans_safe"`
	ProofDigestSHA256         string                  `json:"proof_digest_sha256"`
}

// solveLinearSystem solves A * x = b via Gaussian elimination with scaled partial pivoting.
func solveLinearSystem(a [][]float64, b []float64) ([]float64, bool) {
	n := len(b)
	aug := make([][]float64, n)
	for i := 0; i < n; i++ {
		aug[i] = make([]float64, n+1)
		copy(aug[i], a[i])
		aug[i][n] = b[i]
	}

	for col := 0; col < n; col++ {
		piv := col
		maxVal := math.Abs(aug[col][col])
		for row := col + 1; row < n; row++ {
			if v := math.Abs(aug[row][col]); v > maxVal {
				maxVal = v
				piv = row
			}
		}
		if maxVal < 1e-26 || math.IsNaN(maxVal) || math.IsInf(maxVal, 0) {
			return nil, false
		}
		if piv != col {
			aug[col], aug[piv] = aug[piv], aug[col]
		}
		diag := aug[col][col]
		for row := col + 1; row < n; row++ {
			factor := aug[row][col] / diag
			aug[row][col] = 0
			for k := col + 1; k <= n; k++ {
				aug[row][k] -= factor * aug[col][k]
			}
		}
	}

	x := make([]float64, n)
	for row := n - 1; row >= 0; row-- {
		sum := aug[row][n]
		for k := row + 1; k < n; k++ {
			sum -= aug[row][k] * x[k]
		}
		x[row] = sum / aug[row][row]
		if math.IsNaN(x[row]) || math.IsInf(x[row], 0) {
			return nil, false
		}
	}
	return x, true
}

func evalSidiDM(partials []float64, mOrder int) (bestEst float64, bestP int, residual float64, maxDim int, unityOK bool) {
	n := len(partials)
	rawLast := partials[n-1]
	terms := make([]float64, n)
	terms[0] = partials[0]
	for i := 1; i < n; i++ {
		terms[i] = partials[i] - partials[i-1]
	}

	// Usable indices: skip index 0 (initial baseline), and for m=2 need terms[idx+1] so idx <= n-2
	startIdx := 1
	endIdx := n - 1
	if mOrder == 2 {
		endIdx = n - 2
	}
	avail := endIdx - startIdx + 1
	if avail < mOrder+1 {
		return rawLast, 0, 0, 0, true
	}

	maxP := (avail - 1) / mOrder
	if maxP > 6 {
		maxP = 6
	}

	bestEst = rawLast
	bestP = 0
	bestStep := math.Inf(1)
	unityOK = true
	var prevEst float64
	hasPrev := false

	for p := 1; p <= maxP; p++ {
		dim := mOrder*p + 1
		// Sample the trailing `dim` usable indices [endIdx-dim+1 .. endIdx]
		firstN := endIdx - dim + 1
		if firstN < startIdx {
			break
		}
		mat := make([][]float64, dim)
		rhs := make([]float64, dim)
		unitRHS := make([]float64, dim)
		maxR := float64(endIdx + 1)

		for row := 0; row < dim; row++ {
			idx := firstN + row
			mat[row] = make([]float64, dim)
			mat[row][0] = 1.0 // coefficient of unknown limit S
			rhs[row] = partials[idx]
			unitRHS[row] = 1.0

			// Rescaled inverse variable z = maxR / (idx + 1) near 1.0 for numerical conditioning
			invX := maxR / float64(idx+1)
			col := 1
			if mOrder == 1 {
				w1 := float64(idx+1) * terms[idx]
				pow := 1.0
				for deg := 0; deg < p; deg++ {
					mat[row][col] = w1 * pow
					col++
					pow *= invX
				}
			} else {
				w1 := terms[idx]
				w2 := terms[idx+1]
				pow := 1.0
				for deg := 0; deg < p; deg++ {
					mat[row][col] = w1 * pow
					mat[row][col+1] = w2 * pow
					col += 2
					pow *= invX
				}
			}
		}

		sol, ok := solveLinearSystem(mat, rhs)
		if !ok {
			continue
		}
		uSol, uOK := solveLinearSystem(mat, unitRHS)
		if uOK && math.Abs(uSol[0]-1.0) > 1e-6 {
			unityOK = false
		}
		est := sol[0]
		maxDim = dim
		if hasPrev {
			step := math.Abs(est - prevEst)
			if step <= bestStep {
				bestStep = step
				bestEst = est
				bestP = p
			}
		} else {
			bestEst = est
			bestP = p
		}
		prevEst = est
		hasPrev = true
	}

	if math.IsInf(bestStep, 1) {
		bestStep = 0
	}
	return bestEst, bestP, bestStep, maxDim, unityOK
}

func aitkenLast(partials []float64) float64 {
	n := len(partials)
	if n < 3 {
		return partials[n-1]
	}
	s0, s1, s2 := partials[n-3], partials[n-2], partials[n-1]
	d0 := s1 - s0
	d1 := s2 - s1
	dd := d1 - d0
	if math.Abs(dd) < 1e-30 {
		return s2
	}
	return s0 - (d0*d0)/dd
}

// Accelerate evaluates Sidi's d^(1) and d^(2) nonlinear rational transformations
// and selects the optimal asymptotic order m in {1, 2}.
func Accelerate(partials []float64) (*AccelerationResult, error) {
	return AccelerateWithOrder(partials, 0)
}

// AccelerateWithOrder evaluates Sidi's d^(m)-transformation with explicit orderM (0 = auto, 1 = d^(1), 2 = d^(2)).
func AccelerateWithOrder(partials []float64, orderM int) (*AccelerationResult, error) {
	if len(partials) < 6 {
		return nil, errors.New("sididtrans: at least 6 partial sums required")
	}

	d1Est, d1P, d1Res, d1Dim, d1Unity := evalSidiDM(partials, 1)
	d2Est, d2P, d2Res, d2Dim, d2Unity := evalSidiDM(partials, 2)

	// Detect sign changes / oscillations in terms -> select m=2; strictly positive monotone -> select m=1
	monotoneSameSign := true
	for i := 2; i < len(partials); i++ {
		aPrev := partials[i-1] - partials[i-2]
		aCur := partials[i] - partials[i-1]
		if aPrev*aCur <= 0 {
			monotoneSameSign = false
			break
		}
	}

	selM := orderM
	if selM != 1 && selM != 2 {
		if monotoneSameSign {
			selM = 1
		} else {
			selM = 2
		}
	}

	bestEst, bestP, bestRes, bestDim := d1Est, d1P, d1Res, d1Dim
	if selM == 2 {
		bestEst, bestP, bestRes, bestDim = d2Est, d2P, d2Res, d2Dim
	}

	return &AccelerationResult{
		SelectedOrderM:        selM,
		SelectedDegreeP:       bestP,
		BestEstimate:          bestEst,
		D1Estimate:            d1Est,
		D2Estimate:            d2Est,
		RawLastPartial:        partials[len(partials)-1],
		AitkenEstimate:        aitkenLast(partials),
		CollocationDimension:  bestDim,
		CauchyStepResidual:    bestRes,
		PartitionOfUnityValid: d1Unity && d2Unity,
	}, nil
}

func buildSeries(scale float64, kind string, n int) ([]float64, float64) {
	partials := make([]float64, n)
	sum := 0.0
	switch kind {
	case "fourier_cos":
		// Exact identity for 0 < theta < 2*pi: sum_{j=1}^infty cos(j*theta)/j^2 = pi^2/6 - pi*theta/2 + theta^2/4
		const theta = 2.0 * math.Pi / 3.0 // period-3 oscillatory wave!
		for j := 1; j <= n; j++ {
			sum += scale * math.Cos(float64(j)*theta) / float64(j*j)
			partials[j-1] = sum
		}
		exact := scale * (math.Pi*math.Pi/6.0 - math.Pi*theta/2.0 + theta*theta/4.0)
		return partials, exact
	case "zeta2":
		for j := 1; j <= n; j++ {
			sum += scale / float64(j*j)
			partials[j-1] = sum
		}
		return partials, scale * (math.Pi * math.Pi / 6.0)
	default: // alternating eta(2) = pi^2 / 12
		sign := 1.0
		for j := 1; j <= n; j++ {
			sum += sign * scale / float64(j*j)
			partials[j-1] = sum
			sign = -sign
		}
		return partials, scale * (math.Pi * math.Pi / 12.0)
	}
}

// PresetSidiDTransSpec returns canonical Sidi d^(m) FinOps presets for RawXForge /billing.
func PresetSidiDTransSpec(preset, plannerName string) SidiDTransSpec {
	name := strings.TrimSpace(plannerName)
	if name == "" {
		name = "sididtrans-horizon-v90"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "sidi_dm_oscillatory_equilibrium"
	}

	scale := 1000.0
	capUSD := 2800.0
	switch p {
	case "warn_sidi_dm_budget_margin":
		scale = 1220.0
		capUSD = 2360.0
	case "overcap_sidi_dm_breach":
		scale = 1650.0
		capUSD = 2400.0
	default:
		p = "sidi_dm_oscillatory_equilibrium"
	}

	// Note: for fourier_cos at theta=2*pi/3, add positive baseline offset 900*scale/1000 so USD spend is positive!
	oscPartials, oscExact := buildSeries(scale, "fourier_cos", 18)
	baseShift := 0.9 * scale
	for i := range oscPartials {
		oscPartials[i] += baseShift
	}
	oscExact += baseShift

	z2Partials, z2Exact := buildSeries(scale*0.65, "zeta2", 16)
	eta2Partials, eta2Exact := buildSeries(scale*0.45, "eta2", 16)

	return SidiDTransSpec{
		PlannerName:        name,
		Preset:             p,
		WindowBudgetCapUSD: capUSD,
		Series: []SeriesSpec{
			{SeriesName: "diurnal_fourier_egress_oscillation", ConvergenceKind: "oscillatory_fourier_d2", OrderM: 2, PartialSums: oscPartials, ExactLimitUSD: oscExact},
			{SeriesName: "monotone_nvme_snapshot_zeta2", ConvergenceKind: "logarithmic_zeta2_d1", OrderM: 1, PartialSums: z2Partials, ExactLimitUSD: z2Exact},
			{SeriesName: "spot_rebate_alternating_eta2", ConvergenceKind: "alternating_eta2_d2", OrderM: 2, PartialSums: eta2Partials, ExactLimitUSD: eta2Exact},
		},
	}
}

// SolveSidiDTrans executes Sidi's d^(m)-transformation across all series in spec
// and emits a deterministic SHA-256 FinOps horizon certificate.
func SolveSidiDTrans(spec SidiDTransSpec) (*SidiDTransReport, error) {
	if len(spec.Series) == 0 {
		return nil, errors.New("sididtrans: at least one series is required")
	}
	name := strings.TrimSpace(spec.PlannerName)
	if name == "" {
		name = "sididtrans-horizon-v90"
	}
	capUSD := spec.WindowBudgetCapUSD
	if capUSD <= 0 {
		capUSD = 2800.0
	}

	audits := make([]SidiDTransSeriesAudit, 0, len(spec.Series))
	totalPartials := 0
	totalDim := 0
	totalRawUSD := 0.0
	totalSidiUSD := 0.0
	maxRawErr := 0.0
	maxAitkenErr := 0.0
	maxSidiErr := 0.0
	minGainAitken := math.Inf(1)
	unityAllOK := true
	beatsAllOK := true

	for _, sr := range spec.Series {
		res, err := AccelerateWithOrder(sr.PartialSums, sr.OrderM)
		if err != nil {
			return nil, fmt.Errorf("series %s: %w", sr.SeriesName, err)
		}
		totalPartials += len(sr.PartialSums)
		totalDim += res.CollocationDimension
		totalRawUSD += res.RawLastPartial
		totalSidiUSD += res.BestEstimate

		rawErr := math.Abs(res.RawLastPartial - sr.ExactLimitUSD)
		aitErr := math.Abs(res.AitkenEstimate - sr.ExactLimitUSD)
		sidiErr := math.Abs(res.BestEstimate - sr.ExactLimitUSD)

		if rawErr > maxRawErr {
			maxRawErr = rawErr
		}
		if aitErr > maxAitkenErr {
			maxAitkenErr = aitErr
		}
		if sidiErr > maxSidiErr {
			maxSidiErr = sidiErr
		}

		denom := sidiErr
		if denom < 1e-15 {
			denom = 1e-15
		}
		gainRaw := rawErr / denom
		gainAit := aitErr / denom
		if gainAit < minGainAitken {
			minGainAitken = gainAit
		}

		if !res.PartitionOfUnityValid {
			unityAllOK = false
		}
		beats := sidiErr < rawErr && sidiErr < aitErr
		if !beats {
			beatsAllOK = false
		}

		share := int(math.Round((res.BestEstimate / capUSD) * 100))
		if share < 0 {
			share = 0
		} else if share > 100 {
			share = 100
		}

		audits = append(audits, SidiDTransSeriesAudit{
			SeriesName:                sr.SeriesName,
			ConvergenceKind:           sr.ConvergenceKind,
			SelectedOrderM:            res.SelectedOrderM,
			SelectedDegreeP:           res.SelectedDegreeP,
			TermsCountN:               len(sr.PartialSums),
			CollocationDim:            res.CollocationDimension,
			RawLastPartialSumUSD:      math.Round(res.RawLastPartial*10000) / 10000,
			AitkenDelta2USD:           math.Round(res.AitkenEstimate*10000) / 10000,
			SidiD1USD:                 math.Round(res.D1Estimate*10000) / 10000,
			SidiD2USD:                 math.Round(res.D2Estimate*10000) / 10000,
			SidiBestUSD:               math.Round(res.BestEstimate*10000) / 10000,
			ExactLimitUSD:             math.Round(sr.ExactLimitUSD*10000) / 10000,
			RawTailAbsErr:             rawErr,
			AitkenAbsErr:              aitErr,
			SidiBestAbsErr:            sidiErr,
			GainOverRawRatio:          math.Round(gainRaw*10) / 10,
			GainOverAitkenRatio:       math.Round(gainAit*10) / 10,
			ClampedSpendSharePct:      share,
			PartitionOfUnityValidOK:   res.PartitionOfUnityValid,
			OutperformsAitkenAndRawOK: beats,
		})
	}

	if math.IsInf(minGainAitken, 1) {
		minGainAitken = 1.0
	}
	utilPct := math.Round((totalSidiUSD/capUSD)*10000) / 100
	clampedRing := int(math.Round(utilPct))
	if clampedRing < 0 {
		clampedRing = 0
	} else if clampedRing > 100 {
		clampedRing = 100
	}

	verdict := "PASS"
	gateSafe := true
	assurance := 99
	switch {
	case !unityAllOK || !beatsAllOK:
		verdict = "BLOCK_SIDIDTRANS_STABILITY_FAULT"
		gateSafe = false
		assurance = 16
	case totalSidiUSD > capUSD:
		verdict = "BLOCK_SIDIDTRANS_CAP_BREACH"
		gateSafe = false
		assurance = 25
	case utilPct >= 88.0:
		verdict = "WARN_SIDIDTRANS_BUDGET_MARGIN"
		gateSafe = true
		assurance = 83
	}

	diag := fmt.Sprintf("SidiDTrans(568th) series=%d sidi=$%.2f/$%.2f (raw=$%.2f) maxErr=%.2e minGainVsAitken=%.1fx verdict=%s",
		len(audits), totalSidiUSD, capUSD, totalRawUSD, maxSidiErr, minGainAitken, verdict)

	digestInput := fmt.Sprintf("sididtrans:568:%s:%s:%d:%.4f:%.4f:%v:%v:%s",
		name, spec.Preset, totalPartials, totalSidiUSD, capUSD, unityAllOK, beatsAllOK, verdict)
	sum := sha256.Sum256([]byte(digestInput))
	digestHex := hex.EncodeToString(sum[:])

	return &SidiDTransReport{
		PlanID:                    "sdd_" + digestHex[:16],
		PrimitiveOrdinal:          PrimitiveOrdinal,
		PlannerName:               name,
		Preset:                    spec.Preset,
		SeriesCount:               len(audits),
		TotalPartialSumsEvaluated: totalPartials,
		TotalCollocationNodes:     totalDim,
		TotalRawLastPartialUSD:    math.Round(totalRawUSD*100) / 100,
		TotalSidiBestUSD:          math.Round(totalSidiUSD*100) / 100,
		WindowBudgetCapUSD:        capUSD,
		MaxRawTailAbsErr:          maxRawErr,
		MaxAitkenAbsErr:           maxAitkenErr,
		MaxSidiBestAbsErr:         maxSidiErr,
		MinGainOverAitkenRatio:    math.Round(minGainAitken*10) / 10,
		SpendUtilizationPct:       utilPct,
		ClampedSpendRingPct:       clampedRing,
		PartitionOfUnityAllOK:     unityAllOK,
		SidiOutperformsAitkenOK:   beatsAllOK,
		AssuranceScorePct:         assurance,
		Diagnostic:                diag,
		SeriesAudits:              audits,
		Verdict:                   verdict,
		GateSidiDTransSafe:        gateSafe,
		ProofDigestSHA256:         digestHex,
	}, nil
}
