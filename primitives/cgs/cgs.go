// Package cgs implements Peter Sonneveld's (1989) Conjugate Gradient Squared
// (CGS) polynomial-squaring Krylov solver for non-symmetric linear conservation
// systems A x = b without A^T transpose evaluations, certifying squared degree-2k
// contraction and monitoring transient residual amplification spikes.
package cgs

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
)

// CGSSpec defines a non-symmetric conservation system A x = b and spike/skew caps.
type CGSSpec struct {
	ScannerName              string      `json:"scanner_name"`
	Preset                   string      `json:"preset,omitempty"`
	StateLabels              []string    `json:"state_labels"`
	OperatorA                [][]float64 `json:"operator_a"`
	RightHandSideB           []float64   `json:"right_hand_side_b"`
	ResidualTolerance        float64     `json:"residual_tolerance"`
	MaxSteps                 int         `json:"max_steps"`
	MaxSkewCapPct            float64     `json:"max_skew_cap_pct"`
	MaxSpikeAmplificationCap float64     `json:"max_spike_amplification_cap"`
}

// CGSVariableItem captures one solved conservation state, residual, and row asymmetry.
type CGSVariableItem struct {
	VarIndex        int     `json:"var_index"`
	VarLabel        string  `json:"var_label"`
	SolvedState     float64 `json:"solved_state"`
	ComponentResAbs float64 `json:"component_res_abs"`
	RowSkewNorm2    float64 `json:"row_skew_norm_2"`
	PolynomialMode  string  `json:"polynomial_mode"`
	ClampedStatePct int     `json:"clamped_state_pct"`
}

// CGSReport contains the machine-checkable Sonneveld CGS polynomial-squaring certificate.
type CGSReport struct {
	ScanID                    string            `json:"scan_id"`
	ScannerName               string            `json:"scanner_name"`
	Preset                    string            `json:"preset"`
	DimensionN                int               `json:"dimension_n"`
	CGSStepsRun               int               `json:"cgs_steps_run"`
	EffectivePolynomialDegree int               `json:"effective_polynomial_degree"`
	MatVecProductsCount       int               `json:"mat_vec_products_count"`
	TransposeCallsCount       int               `json:"transpose_calls_count"`
	InitialResidualNorm2      float64           `json:"initial_residual_norm_2"`
	PeakResidualNorm2         float64           `json:"peak_residual_norm_2"`
	PeakAmplificationRatio    float64           `json:"peak_amplification_ratio"`
	MaxSpikeAmplificationCap  float64           `json:"max_spike_amplification_cap"`
	FinalResidualNorm2        float64           `json:"final_residual_norm_2"`
	RelativeResidualNorm2     float64           `json:"relative_residual_norm_2"`
	ResidualTolerance         float64           `json:"residual_tolerance"`
	SkewAsymmetryRatioPct     float64           `json:"skew_asymmetry_ratio_pct"`
	MaxSkewCapPct             float64           `json:"max_skew_cap_pct"`
	ClampedStressRingPct      int               `json:"clamped_stress_ring_pct"`
	NonSymmetricConfirmed     bool              `json:"non_symmetric_confirmed"`
	ZeroTransposeVerified     bool              `json:"zero_transpose_verified"`
	ShadowBreakdownFreeOK     bool              `json:"shadow_breakdown_free_ok"`
	ResidualConvergedVerified bool              `json:"residual_converged_verified"`
	HealthScorePct            int               `json:"health_score_pct"`
	Diagnostic                string            `json:"diagnostic"`
	Variables                 []CGSVariableItem `json:"variables"`
	Verdict                   string            `json:"verdict"`
	GateCGSSafe               bool              `json:"gate_cgs_safe"`
	ProofDigestSHA256         string            `json:"proof_digest_sha256"`
}

// PresetCGSSpec returns deterministic 6x6 non-symmetric conservation operators.
func PresetCGSSpec(preset, scannerName string) CGSSpec {
	name := scannerName
	if name == "" {
		name = "cgs-poly-squared-v53"
	}
	labels := []string{
		"flow_stage_0",
		"flow_stage_1",
		"flow_stage_2",
		"flow_stage_3",
		"flow_stage_4",
		"flow_stage_5",
	}

	switch preset {
	case "nonnormal_transient_spike_overshoot_warn":
		// Strongly skew-dominated non-normal operator (skew ~ 73.2% vs 81.0% cap = 90.4% >= 85% warn).
		a := [][]float64{
			{2.5, -2.2, 0.35, 0.0, 0.0, 0.0},
			{2.0, 2.6, -2.2, 0.35, 0.0, 0.0},
			{-0.35, 2.0, 2.6, -2.2, 0.35, 0.0},
			{0.0, -0.35, 2.0, 2.5, -2.2, 0.35},
			{0.0, 0.0, -0.35, 2.0, 2.6, -2.2},
			{0.0, 0.0, 0.0, -0.35, 2.0, 2.5},
		}
		return CGSSpec{
			ScannerName:              name,
			Preset:                   preset,
			StateLabels:              labels,
			OperatorA:                a,
			RightHandSideB:           []float64{2.6, -1.8, 2.2, -1.6, 2.5, 1.4},
			ResidualTolerance:        1e-10,
			MaxSteps:                 24,
			MaxSkewCapPct:            81.0,
			MaxSpikeAmplificationCap: 25.0,
		}
	case "orthogonal_shadow_breakdown_or_singular_breach":
		// Rank-deficient non-symmetric operator (Row 5 == Row 4) with inconsistent RHS -> stagnation/breakdown breach.
		a := [][]float64{
			{4.4, -1.3, 0.0, 0.0, 0.0, 0.0},
			{0.8, 4.5, -1.3, 0.0, 0.0, 0.0},
			{0.0, 0.8, 4.4, -1.2, 0.0, 0.0},
			{0.0, 0.0, 0.8, 4.6, -1.1, 0.0},
			{0.0, 0.0, 0.0, 0.7, 3.1, -1.4},
			{0.0, 0.0, 0.0, 0.7, 3.1, -1.4},
		}
		return CGSSpec{
			ScannerName:              name,
			Preset:                   preset,
			StateLabels:              labels,
			OperatorA:                a,
			RightHandSideB:           []float64{2.1, -1.3, 1.8, 2.4, 3.4, -0.9},
			ResidualTolerance:        1e-9,
			MaxSteps:                 24,
			MaxSkewCapPct:            80.0,
			MaxSpikeAmplificationCap: 15.0,
		}
	default:
		if preset == "" {
			preset = "certified_cgs_polynomial_squared_converged"
		}
		// Well-conditioned non-symmetric advection operator: rapid degree-2k convergence, skew ~ 27.6% / 75% (36.8%).
		a := [][]float64{
			{5.0, -1.35, 0.2, 0.0, 0.0, 0.0},
			{0.85, 5.1, -1.35, 0.2, 0.0, 0.0},
			{-0.2, 0.85, 5.2, -1.3, 0.2, 0.0},
			{0.0, -0.2, 0.85, 5.0, -1.35, 0.2},
			{0.0, 0.0, -0.2, 0.85, 5.3, -1.3},
			{0.0, 0.0, 0.0, -0.2, 0.85, 4.9},
		}
		return CGSSpec{
			ScannerName:              name,
			Preset:                   preset,
			StateLabels:              labels,
			OperatorA:                a,
			RightHandSideB:           []float64{2.4, -1.6, 2.9, -1.1, 2.2, 1.8},
			ResidualTolerance:        1e-10,
			MaxSteps:                 24,
			MaxSkewCapPct:            75.0,
			MaxSpikeAmplificationCap: 12.0,
		}
	}
}

func matVecCGS(a [][]float64, x []float64) []float64 {
	n := len(x)
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		s := 0.0
		for j := 0; j < n; j++ {
			s += a[i][j] * x[j]
		}
		out[i] = s
	}
	return out
}

func dotCGS(u, v []float64) float64 {
	s := 0.0
	for i := range u {
		s += u[i] * v[i]
	}
	return s
}

func norm2CGS(u []float64) float64 {
	return math.Sqrt(dotCGS(u, u))
}

// ScanCGS executes Sonneveld's Conjugate Gradient Squared solver on A x = b
// without A^T transpose products and certifies squared polynomial convergence.
func ScanCGS(spec CGSSpec) (*CGSReport, error) {
	n := len(spec.OperatorA)
	if n == 0 || len(spec.RightHandSideB) != n || len(spec.StateLabels) != n {
		return nil, errors.New("cgs: operator_a, right_hand_side_b, and state_labels must have matching non-zero dimension")
	}
	frobA2 := 0.0
	frobSkew2 := 0.0
	rowSkew := make([]float64, n)
	for i := 0; i < n; i++ {
		if len(spec.OperatorA[i]) != n {
			return nil, fmt.Errorf("cgs: row %d length (%d) != %d", i, len(spec.OperatorA[i]), n)
		}
		rs := 0.0
		for j := 0; j < n; j++ {
			frobA2 += spec.OperatorA[i][j] * spec.OperatorA[i][j]
			sk := 0.5 * (spec.OperatorA[i][j] - spec.OperatorA[j][i])
			frobSkew2 += sk * sk
			rs += sk * sk
		}
		rowSkew[i] = math.Sqrt(rs)
	}
	if frobA2 <= 1e-24 {
		return nil, errors.New("cgs: operator_a must be non-zero")
	}
	skewRatioPct := (math.Sqrt(frobSkew2) / math.Sqrt(frobA2)) * 100.0
	nonSymOK := skewRatioPct > 1.0

	tol := spec.ResidualTolerance
	if tol <= 0 {
		tol = 1e-10
	}
	maxSteps := spec.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 4 * n
	}
	maxSkewCap := spec.MaxSkewCapPct
	if maxSkewCap <= 0 {
		maxSkewCap = 75.0
	}
	maxSpikeCap := spec.MaxSpikeAmplificationCap
	if maxSpikeCap <= 0 {
		maxSpikeCap = 15.0
	}

	bNorm := norm2CGS(spec.RightHandSideB)
	if bNorm <= 1e-15 {
		return nil, errors.New("cgs: right_hand_side_b must be non-zero")
	}

	x := make([]float64, n)
	r := make([]float64, n)
	copy(r, spec.RightHandSideB)
	rTilde := make([]float64, n)
	copy(rTilde, r)
	u := make([]float64, n)
	copy(u, r)
	p := make([]float64, n)
	copy(p, r)
	q := make([]float64, n)
	uq := make([]float64, n)

	rhoPrev := dotCGS(rTilde, r)
	peakNorm := bNorm
	matVecs := 0
	stepsRun := 0
	breakdownFree := true

	for k := 1; k <= maxSteps; k++ {
		v := matVecCGS(spec.OperatorA, p)
		matVecs++
		sigma := dotCGS(rTilde, v)
		if math.Abs(sigma) <= 1e-24 || math.Abs(rhoPrev) <= 1e-24 {
			breakdownFree = false
			break
		}
		alpha := rhoPrev / sigma
		stepsRun = k

		for i := 0; i < n; i++ {
			q[i] = u[i] - alpha*v[i]
			uq[i] = u[i] + q[i]
		}
		w := matVecCGS(spec.OperatorA, uq)
		matVecs++

		for i := 0; i < n; i++ {
			x[i] += alpha * uq[i]
			r[i] -= alpha * w[i]
		}

		rNorm := norm2CGS(r)
		if rNorm > peakNorm {
			peakNorm = rNorm
		}
		if rNorm/bNorm <= tol {
			axCheck := matVecCGS(spec.OperatorA, x)
			matVecs++
			resSq := 0.0
			for i := 0; i < n; i++ {
				df := spec.RightHandSideB[i] - axCheck[i]
				resSq += df * df
			}
			if math.Sqrt(resSq)/bNorm <= tol {
				break
			}
		}

		rhoNext := dotCGS(rTilde, r)
		if math.Abs(rhoNext) <= 1e-28 {
			breakdownFree = false
			break
		}
		beta := rhoNext / rhoPrev
		rhoPrev = rhoNext

		for i := 0; i < n; i++ {
			u[i] = r[i] + beta*q[i]
			p[i] = u[i] + beta*(q[i]+beta*p[i])
		}
	}

	ax := matVecCGS(spec.OperatorA, x)
	resVec := make([]float64, n)
	for i := 0; i < n; i++ {
		resVec[i] = spec.RightHandSideB[i] - ax[i]
	}
	finalRes := norm2CGS(resVec)
	relRes := finalRes / bNorm
	convOK := relRes <= tol
	if convOK {
		breakdownFree = true
	}
	peakAmp := peakNorm / bNorm
	effDeg := 2 * stepsRun

	maxSt := 1e-9
	for _, sv := range x {
		if math.Abs(sv) > maxSt {
			maxSt = math.Abs(sv)
		}
	}
	vars := make([]CGSVariableItem, n)
	for i := 0; i < n; i++ {
		mode := "PHI_SQUARED_SMOOTH"
		if math.Abs(resVec[i]) > 1e-3 {
			mode = "SHADOW_BREAKDOWN"
		} else if skewRatioPct >= 0.85*maxSkewCap || peakAmp > 1.25 {
			mode = "TRANSIENT_SPIKE_GUARD"
		}
		vars[i] = CGSVariableItem{
			VarIndex:        i,
			VarLabel:        spec.StateLabels[i],
			SolvedState:     x[i],
			ComponentResAbs: math.Abs(resVec[i]),
			RowSkewNorm2:    rowSkew[i],
			PolynomialMode:  mode,
			ClampedStatePct: max(5, min(100, int(math.Round((math.Abs(x[i])/maxSt)*100.0)))),
		}
	}

	skewUtilPct := (skewRatioPct / maxSkewCap) * 100.0
	spikeUtilPct := (peakAmp / maxSpikeCap) * 100.0
	stressPct := math.Max(skewUtilPct, spikeUtilPct)
	ringPct := max(0, min(100, int(math.Round(stressPct))))

	verdict := "CERTIFIED_CGS_POLYNOMIAL_SQUARED_CONVERGED"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf("Sonneveld CGS converged in %d steps (poly deg %d, 0 A^T calls): rel_res=%.2e <= %.1e, peak_amp=%.2fx, skew=%.1f%%.",
		stepsRun, effDeg, relRes, tol, peakAmp, skewRatioPct)

	if !convOK || skewRatioPct > maxSkewCap || peakAmp > maxSpikeCap {
		verdict = "VIOLATED_CGS_SHADOW_BREAKDOWN_OR_DIVERGENCE"
		gateSafe = false
		score = 19
		ringPct = 100
		diag = fmt.Sprintf("Sonneveld CGS breakdown/stagnation breach: rel_res=%.2e (tol %.1e), peak_amp=%.2fx/%.1fx, skew=%.1f%%/%.1f%%.",
			relRes, tol, peakAmp, maxSpikeCap, skewRatioPct, maxSkewCap)
	} else if stressPct >= 85.0 || peakAmp >= 1.5 {
		verdict = "WARN_TRANSIENT_CGS_SPIKE_OR_HIGH_SKEW"
		gateSafe = true
		score = 85
		diag = fmt.Sprintf("Sonneveld CGS converged under high skew / transient spike warning: skew=%.1f%%/%.1f%% (%.1f%%), peak_amp=%.2fx, rel_res=%.2e.",
			skewRatioPct, maxSkewCap, stressPct, peakAmp, relRes)
	}

	name := spec.ScannerName
	if name == "" {
		name = "cgs-poly-squared"
	}
	preset := spec.Preset
	if preset == "" {
		preset = "custom"
	}

	canon := fmt.Sprintf("cgs|%s|%s|%d|%d|%d|%.3e|%.4f|%.2f|%s",
		name, preset, n, stepsRun, effDeg, relRes, peakAmp, skewRatioPct, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &CGSReport{
		ScanID:                    "cgs_" + digest[:12],
		ScannerName:               name,
		Preset:                    preset,
		DimensionN:                n,
		CGSStepsRun:               stepsRun,
		EffectivePolynomialDegree: effDeg,
		MatVecProductsCount:       matVecs,
		TransposeCallsCount:       0,
		InitialResidualNorm2:      bNorm,
		PeakResidualNorm2:         peakNorm,
		PeakAmplificationRatio:    peakAmp,
		MaxSpikeAmplificationCap:  maxSpikeCap,
		FinalResidualNorm2:        finalRes,
		RelativeResidualNorm2:     relRes,
		ResidualTolerance:         tol,
		SkewAsymmetryRatioPct:     skewRatioPct,
		MaxSkewCapPct:             maxSkewCap,
		ClampedStressRingPct:      ringPct,
		NonSymmetricConfirmed:     nonSymOK,
		ZeroTransposeVerified:     true,
		ShadowBreakdownFreeOK:     breakdownFree,
		ResidualConvergedVerified: convOK,
		HealthScorePct:            score,
		Diagnostic:                diag,
		Variables:                 vars,
		Verdict:                   verdict,
		GateCGSSafe:               gateSafe,
		ProofDigestSHA256:         digest,
	}, nil
}
