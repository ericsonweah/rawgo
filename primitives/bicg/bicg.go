package bicg

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// BiCGSpec configures Fletcher's Dual-Tridiagonal Biconjugate Gradient (BiCG) solver.
type BiCGSpec struct {
	ScannerName       string      `json:"scanner_name"`
	Preset            string      `json:"preset"`
	VarLabels         []string    `json:"var_labels"`
	OperatorA         [][]float64 `json:"operator_a"`
	PrimalRHSB        []float64   `json:"primal_rhs_b"`
	AdjointShadowRHSB []float64   `json:"adjoint_shadow_rhs_b"`
	ResidualTol       float64     `json:"residual_tol"`
	MaxSteps          int         `json:"max_steps"`
	MaxSkewCapPct     float64     `json:"max_skew_cap_pct"`
}

// BiCGVariableItem records one coupled primal and adjoint solved state under Fletcher BiCG.
type BiCGVariableItem struct {
	VarIndex         int     `json:"var_index"`
	VarLabel         string  `json:"var_label"`
	PrimalSolvedX    float64 `json:"primal_solved_x"`
	AdjointSolvedXT  float64 `json:"adjoint_solved_xt"`
	RowSkewNorm2     float64 `json:"row_skew_norm_2"`
	BiconjugateMode  string  `json:"biconjugate_mode"`
	ClampedPrimalPct int     `json:"clamped_primal_pct"`
}

// BiCGReport summarizes Fletcher's coupled two-term Biconjugate Gradient solving.
type BiCGReport struct {
	ScanID                    string             `json:"scan_id"`
	ScannerName               string             `json:"scanner_name"`
	Preset                    string             `json:"preset"`
	DimensionN                int                `json:"dimension_n"`
	BiCGStepsRun              int                `json:"bicg_steps_run"`
	ForwardMatVecsA           int                `json:"forward_mat_vecs_a"`
	AdjointMatVecsAT          int                `json:"adjoint_mat_vecs_at"`
	MinDualPivotRhoAbs        float64            `json:"min_dual_pivot_rho_abs"`
	PrimalRelResidualNorm2    float64            `json:"primal_rel_residual_norm_2"`
	AdjointRelResidualNorm2   float64            `json:"adjoint_rel_residual_norm_2"`
	ResidualTolerance         float64            `json:"residual_tolerance"`
	SkewAsymmetryRatioPct     float64            `json:"skew_asymmetry_ratio_pct"`
	MaxSkewCapPct             float64            `json:"max_skew_cap_pct"`
	ClampedSkewRingPct        int                `json:"clamped_skew_ring_pct"`
	BiOrthogonalityVerified   bool               `json:"bi_orthogonality_verified"`
	ABiconjugacyVerified      bool               `json:"a_biconjugacy_verified"`
	DualSystemConvergedOK     bool               `json:"dual_system_converged_ok"`
	HealthScorePct            int                `json:"health_score_pct"`
	Diagnostic                string             `json:"diagnostic"`
	Variables                 []BiCGVariableItem `json:"variables"`
	Verdict                   string             `json:"verdict"`
	GateBiCGSafe              bool               `json:"gate_bicg_safe"`
	ProofDigestSHA256         string             `json:"proof_digest_sha256"`
}

// PresetBiCGSpec returns deterministic 6x6 non-Hermitian conservation operators for Fletcher BiCG solving.
func PresetBiCGSpec(preset, name string) BiCGSpec {
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		cleanName = "bicg-fletcher-dual-v56"
	}
	cleanPreset := strings.TrimSpace(preset)
	if cleanPreset == "" {
		cleanPreset = "certified_bicg_fletcher_dual_converged"
	}

	labels := []string{
		"bicg_primal_0",
		"bicg_primal_1",
		"bicg_primal_2",
		"bicg_primal_3",
		"bicg_primal_4",
		"bicg_primal_5",
	}
	primalB := []float64{2.30, -1.10, 1.75, -0.85, 2.05, 1.40}
	adjointB := []float64{1.90, 0.95, -1.35, 1.60, -0.75, 2.15}

	buildMatrix := func(diag, adv, cross float64) [][]float64 {
		n := 6
		a := make([][]float64, n)
		for i := 0; i < n; i++ {
			a[i] = make([]float64, n)
		}
		for i := 0; i < n; i++ {
			a[i][i] = diag + 0.14*float64(i%3)
			if i+1 < n {
				a[i][i+1] = -1.0 + adv
				a[i+1][i] = -1.0 - adv
			}
			if i+2 < n {
				a[i][i+2] = cross
				a[i+2][i] = -cross
			}
		}
		return a
	}

	switch cleanPreset {
	case "high_skew_biconjugate_near_cap_warn":
		return BiCGSpec{
			ScannerName:       cleanName,
			Preset:            cleanPreset,
			VarLabels:         labels,
			OperatorA:         buildMatrix(4.6, 1.38, 0.52),
			PrimalRHSB:        primalB,
			AdjointShadowRHSB: adjointB,
			ResidualTol:       1e-11,
			MaxSteps:          24,
			MaxSkewCapPct:     80.0,
		}
	case "lanczos_orthogonal_shadow_breakdown_breach":
		// Orthogonal shadow RHS r_tilde_0 perp r_0 triggers immediate Fletcher-Lanczos rho_0 = 0 breakdown!
		orthoAdj := []float64{1.10, 2.30, 0.0, 0.0, 0.0, 0.0}
		return BiCGSpec{
			ScannerName:       cleanName,
			Preset:            cleanPreset,
			VarLabels:         labels,
			OperatorA:         buildMatrix(4.6, 0.68, 0.28),
			PrimalRHSB:        primalB,
			AdjointShadowRHSB: orthoAdj,
			ResidualTol:       1e-11,
			MaxSteps:          24,
			MaxSkewCapPct:     80.0,
		}
	default:
		return BiCGSpec{
			ScannerName:       cleanName,
			Preset:            "certified_bicg_fletcher_dual_converged",
			VarLabels:         labels,
			OperatorA:         buildMatrix(4.7, 0.65, 0.26),
			PrimalRHSB:        primalB,
			AdjointShadowRHSB: adjointB,
			ResidualTol:       1e-11,
			MaxSteps:          24,
			MaxSkewCapPct:     80.0,
		}
	}
}

func bicgDot(a, b []float64) float64 {
	s := 0.0
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func bicgNorm2(a []float64) float64 {
	return math.Sqrt(bicgDot(a, a))
}

func bicgMatVec(a [][]float64, x []float64) []float64 {
	n := len(a)
	y := make([]float64, n)
	for i := 0; i < n; i++ {
		s := 0.0
		for j := 0; j < n; j++ {
			s += a[i][j] * x[j]
		}
		y[i] = s
	}
	return y
}

func bicgMatTransVec(a [][]float64, x []float64) []float64 {
	n := len(a)
	y := make([]float64, n)
	for i := 0; i < n; i++ {
		s := 0.0
		for j := 0; j < n; j++ {
			s += a[j][i] * x[j]
		}
		y[i] = s
	}
	return y
}

// ScanBiCG executes Fletcher's coupled two-term Biconjugate Gradient solver on A x = b and A^T x_tilde = b_tilde.
func ScanBiCG(spec BiCGSpec) (*BiCGReport, error) {
	n := len(spec.OperatorA)
	if n < 2 {
		return nil, errors.New("bicg: operator dimension n >= 2 required")
	}
	if len(spec.PrimalRHSB) != n || len(spec.AdjointShadowRHSB) != n || len(spec.VarLabels) != n {
		return nil, errors.New("bicg: primal_rhs_b, adjoint_shadow_rhs_b, and var_labels must match operator_a dimension")
	}
	for i := 0; i < n; i++ {
		if len(spec.OperatorA[i]) != n {
			return nil, errors.New("bicg: operator_a must be square")
		}
	}

	tol := spec.ResidualTol
	if tol <= 0 {
		tol = 1e-11
	}
	maxSteps := spec.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 3 * n
	}
	skewCap := spec.MaxSkewCapPct
	if skewCap <= 0 {
		skewCap = 80.0
	}

	frobA2 := 0.0
	frobSkew2 := 0.0
	rowSkew := make([]float64, n)
	for i := 0; i < n; i++ {
		rs2 := 0.0
		for j := 0; j < n; j++ {
			frobA2 += spec.OperatorA[i][j] * spec.OperatorA[i][j]
			d := spec.OperatorA[i][j] - spec.OperatorA[j][i]
			frobSkew2 += d * d
			rs2 += d * d
		}
		rowSkew[i] = math.Sqrt(rs2)
	}
	skewRatioPct := 0.0
	if frobA2 > 0 {
		skewRatioPct = 100.0 * math.Sqrt(frobSkew2/frobA2)
	}

	x := make([]float64, n)
	xt := make([]float64, n)
	r := make([]float64, n)
	rt := make([]float64, n)
	copy(r, spec.PrimalRHSB)
	copy(rt, spec.AdjointShadowRHSB)

	bNorm := bicgNorm2(spec.PrimalRHSB)
	if bNorm < 1e-15 {
		bNorm = 1.0
	}
	btNorm := bicgNorm2(spec.AdjointShadowRHSB)
	if btNorm < 1e-15 {
		btNorm = 1.0
	}

	var rHist [][]float64
	var rtHist [][]float64
	var pHist [][]float64
	var ptHist [][]float64
	var apHist [][]float64

	var p, pt []float64
	rhoPrev := 1.0
	minRhoAbs := math.MaxFloat64
	steps := 0
	fwdMV := 0
	adjMV := 0
	breakdown := false

	for k := 0; k < maxSteps; k++ {
		if bicgNorm2(r)/bNorm <= tol && bicgNorm2(rt)/btNorm <= tol {
			break
		}
		rho := bicgDot(rt, r)
		if math.Abs(rho) < minRhoAbs {
			minRhoAbs = math.Abs(rho)
		}
		if math.Abs(rho) < 1e-14 {
			breakdown = true
			break
		}

		rCopy := make([]float64, n)
		rtCopy := make([]float64, n)
		copy(rCopy, r)
		copy(rtCopy, rt)
		rHist = append(rHist, rCopy)
		rtHist = append(rtHist, rtCopy)

		if k == 0 {
			p = make([]float64, n)
			pt = make([]float64, n)
			copy(p, r)
			copy(pt, rt)
		} else {
			beta := rho / rhoPrev
			for i := 0; i < n; i++ {
				p[i] = r[i] + beta*p[i]
				pt[i] = rt[i] + beta*pt[i]
			}
		}

		q := bicgMatVec(spec.OperatorA, p)
		qt := bicgMatTransVec(spec.OperatorA, pt)
		fwdMV++
		adjMV++

		denom := bicgDot(pt, q)
		if math.Abs(denom) < 1e-14 {
			breakdown = true
			break
		}

		pCopy := make([]float64, n)
		ptCopy := make([]float64, n)
		qCopy := make([]float64, n)
		copy(pCopy, p)
		copy(ptCopy, pt)
		copy(qCopy, q)
		pHist = append(pHist, pCopy)
		ptHist = append(ptHist, ptCopy)
		apHist = append(apHist, qCopy)

		alpha := rho / denom
		for i := 0; i < n; i++ {
			x[i] += alpha * p[i]
			xt[i] += alpha * pt[i]
			r[i] -= alpha * q[i]
			rt[i] -= alpha * qt[i]
		}
		rhoPrev = rho
		steps++
	}
	if minRhoAbs == math.MaxFloat64 {
		minRhoAbs = 0
	}

	// Check bi-orthogonality <rt_i, r_j> = 0 and A-biconjugacy <pt_i, A p_j> = 0 for i != j.
	biOrthoOK := !breakdown
	for i := 0; i < len(rHist); i++ {
		n1 := bicgNorm2(rtHist[i])
		for j := 0; j < len(rHist); j++ {
			if i == j {
				continue
			}
			n2 := bicgNorm2(rHist[j])
			if n1 > 1e-12 && n2 > 1e-12 {
				if math.Abs(bicgDot(rtHist[i], rHist[j]))/(n1*n2) > 1e-7 {
					biOrthoOK = false
				}
			}
		}
	}
	biconjugateOK := !breakdown
	for i := 0; i < len(pHist); i++ {
		n1 := bicgNorm2(ptHist[i])
		for j := 0; j < len(pHist); j++ {
			if i == j {
				continue
			}
			n2 := bicgNorm2(apHist[j])
			if n1 > 1e-12 && n2 > 1e-12 {
				if math.Abs(bicgDot(ptHist[i], apHist[j]))/(n1*n2) > 1e-7 {
					biconjugateOK = false
				}
			}
		}
	}

	ax := bicgMatVec(spec.OperatorA, x)
	atxt := bicgMatTransVec(spec.OperatorA, xt)
	pRes := make([]float64, n)
	aRes := make([]float64, n)
	for i := 0; i < n; i++ {
		pRes[i] = spec.PrimalRHSB[i] - ax[i]
		aRes[i] = spec.AdjointShadowRHSB[i] - atxt[i]
	}
	primalRel := bicgNorm2(pRes) / bNorm
	adjointRel := bicgNorm2(aRes) / btNorm
	dualConverged := !breakdown && primalRel <= tol*10.0 && adjointRel <= tol*10.0

	maxAbsX := 1e-9
	for _, xi := range x {
		if math.Abs(xi) > maxAbsX {
			maxAbsX = math.Abs(xi)
		}
	}

	skewUtilPct := 100.0 * skewRatioPct / skewCap
	ringPct := bicgClampInt(int(math.Round(skewUtilPct)), 0, 100)

	verdict := "CERTIFIED_BICG_FLETCHER_DUAL_CONVERGED"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf(
		"Fletcher BiCG dual solver converged in %d steps (A=%d, A^T=%d, primal_rel=%.2e, adjoint_rel=%.2e, skew=%.1f%%).",
		steps, fwdMV, adjMV, primalRel, adjointRel, skewRatioPct,
	)

	if !dualConverged || !biOrthoOK || !biconjugateOK || skewRatioPct > skewCap {
		verdict = "VIOLATED_BICG_LANCZOS_BREAKDOWN_OR_STAGNATION"
		gateSafe = false
		score = 30
		diag = fmt.Sprintf(
			"Fletcher BiCG Lanczos breakdown or stagnation: min_|rho|=%.2e, primal_rel=%.2e, adjoint_rel=%.2e, breakdown=%v.",
			minRhoAbs, primalRel, adjointRel, breakdown,
		)
	} else if skewUtilPct >= 85.0 {
		verdict = "WARN_BICG_PIVOT_NEAR_BREAKDOWN_OR_SKEW"
		gateSafe = true
		score = 84
		diag = fmt.Sprintf(
			"Fletcher BiCG high non-normal skew warning: skew %.1f%% / %.1f%% cap (%.1f%% >= 85%%), dual primal+adjoint converged cleanly.",
			skewRatioPct, skewCap, skewUtilPct,
		)
	}

	vars := make([]BiCGVariableItem, n)
	for i := 0; i < n; i++ {
		mode := "DUAL_BICONJUGATE_CLEAN"
		if !gateSafe {
			mode = "LANCZOS_RHO_BREAKDOWN"
		} else if verdict == "WARN_BICG_PIVOT_NEAR_BREAKDOWN_OR_SKEW" && rowSkew[i] > 2.2 {
			mode = "HIGH_SKEW_COUPLED_PAIR"
		}
		vars[i] = BiCGVariableItem{
			VarIndex:         i,
			VarLabel:         spec.VarLabels[i],
			PrimalSolvedX:    x[i],
			AdjointSolvedXT:  xt[i],
			RowSkewNorm2:     rowSkew[i],
			BiconjugateMode:  mode,
			ClampedPrimalPct: bicgClampInt(int(math.Round(100.0*math.Abs(x[i])/maxAbsX)), 8, 100),
		}
	}

	cleanScanner := strings.TrimSpace(spec.ScannerName)
	if cleanScanner == "" {
		cleanScanner = "bicg-fletcher-dual-v56"
	}
	cleanPreset := strings.TrimSpace(spec.Preset)
	if cleanPreset == "" {
		cleanPreset = "custom"
	}

	var db strings.Builder
	fmt.Fprintf(&db, "scanner=%s|preset=%s|n=%d|steps=%d|prel=%.3e|arel=%.3e|verdict=%s",
		cleanScanner, cleanPreset, n, steps, primalRel, adjointRel, verdict)
	for _, vr := range vars {
		fmt.Fprintf(&db, "|%s:%.6f:%.6f", vr.VarLabel, vr.PrimalSolvedX, vr.AdjointSolvedXT)
	}
	sum := sha256.Sum256([]byte(db.String()))
	digestHex := hex.EncodeToString(sum[:])

	return &BiCGReport{
		ScanID:                  "bicg_" + digestHex[:12],
		ScannerName:             cleanScanner,
		Preset:                  cleanPreset,
		DimensionN:              n,
		BiCGStepsRun:            steps,
		ForwardMatVecsA:         fwdMV,
		AdjointMatVecsAT:        adjMV,
		MinDualPivotRhoAbs:      minRhoAbs,
		PrimalRelResidualNorm2:  primalRel,
		AdjointRelResidualNorm2: adjointRel,
		ResidualTolerance:       tol,
		SkewAsymmetryRatioPct:   skewRatioPct,
		MaxSkewCapPct:           skewCap,
		ClampedSkewRingPct:      ringPct,
		BiOrthogonalityVerified: biOrthoOK,
		ABiconjugacyVerified:    biconjugateOK,
		DualSystemConvergedOK:   dualConverged,
		HealthScorePct:          score,
		Diagnostic:              diag,
		Variables:               vars,
		Verdict:                 verdict,
		GateBiCGSafe:            gateSafe,
		ProofDigestSHA256:       digestHex,
	}, nil
}

func bicgClampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
