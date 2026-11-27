// Package qmr implements Roland Freund & Noel Nachtigal's (1991) two-sided
// Bi-Lanczos Quasi-Minimal Residual (QMR) solver for non-Hermitian linear
// conservation systems A x = b, constructing dual unit-norm bi-orthogonal
// Lanczos bases (V_k, W_k) via A and A^T and minimizing the tridiagonal
// quasi-residual ||rho_1 e_1 - T_tilde_k y_k||_2 via Givens QR rotations.
package qmr

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
)

// QMRSpec defines a non-Hermitian linear conservation system A x = b.
type QMRSpec struct {
	ScannerName       string      `json:"scanner_name"`
	Preset            string      `json:"preset,omitempty"`
	StateLabels       []string    `json:"state_labels"`
	OperatorA         [][]float64 `json:"operator_a"`
	RightHandSideB    []float64   `json:"right_hand_side_b"`
	ResidualTolerance float64     `json:"residual_tolerance"`
	MaxSteps          int         `json:"max_steps"`
	MaxSkewCapPct     float64     `json:"max_skew_cap_pct"`
}

// QMRVariableItem captures one solved conservation state, residual, and bi-Lanczos delta.
type QMRVariableItem struct {
	VarIndex        int     `json:"var_index"`
	VarLabel        string  `json:"var_label"`
	SolvedState     float64 `json:"solved_state"`
	ComponentResAbs float64 `json:"component_res_abs"`
	RowSkewNorm2    float64 `json:"row_skew_norm_2"`
	BiLanczosRegime string  `json:"bi_lanczos_regime"`
	ClampedStatePct int     `json:"clamped_state_pct"`
}

// QMRReport contains the machine-checkable Freund-Nachtigal two-sided QMR certificate.
type QMRReport struct {
	ScanID                    string            `json:"scan_id"`
	ScannerName               string            `json:"scanner_name"`
	Preset                    string            `json:"preset"`
	DimensionN                int               `json:"dimension_n"`
	BiLanczosStepsRun         int               `json:"bi_lanczos_steps_run"`
	ForwardMatVecsA           int               `json:"forward_mat_vecs_a"`
	AdjointMatVecsAT          int               `json:"adjoint_mat_vecs_at"`
	MinBiOrthogonalDeltaAbs   float64           `json:"min_bi_orthogonal_delta_abs"`
	InitialQuasiResNorm2      float64           `json:"initial_quasi_res_norm_2"`
	FinalQuasiResNorm2        float64           `json:"final_quasi_res_norm_2"`
	QMRUpperBoundNorm2        float64           `json:"qmr_upper_bound_norm_2"`
	TrueFinalResidualNorm2    float64           `json:"true_final_residual_norm_2"`
	RelativeResidualNorm2     float64           `json:"relative_residual_norm_2"`
	ResidualTolerance         float64           `json:"residual_tolerance"`
	SkewAsymmetryRatioPct     float64           `json:"skew_asymmetry_ratio_pct"`
	MaxSkewCapPct             float64           `json:"max_skew_cap_pct"`
	ClampedSkewRingPct        int               `json:"clamped_skew_ring_pct"`
	BiOrthogonalityVerified   bool              `json:"bi_orthogonality_verified"`
	MonotoneQuasiResVerified  bool              `json:"monotone_quasi_res_verified"`
	QMRBoundHoldsVerified     bool              `json:"qmr_bound_holds_verified"`
	ResidualConvergedVerified bool              `json:"residual_converged_verified"`
	HealthScorePct            int               `json:"health_score_pct"`
	Diagnostic                string            `json:"diagnostic"`
	Variables                 []QMRVariableItem `json:"variables"`
	Verdict                   string            `json:"verdict"`
	GateQMRSafe               bool              `json:"gate_qmr_safe"`
	ProofDigestSHA256         string            `json:"proof_digest_sha256"`
}

// PresetQMRSpec returns deterministic 6x6 non-Hermitian conservation operators.
func PresetQMRSpec(preset, scannerName string) QMRSpec {
	name := scannerName
	if name == "" {
		name = "qmr-bilanczos-v54"
	}
	labels := []string{
		"bilanczos_node_0",
		"bilanczos_node_1",
		"bilanczos_node_2",
		"bilanczos_node_3",
		"bilanczos_node_4",
		"bilanczos_node_5",
	}

	switch preset {
	case "near_serious_breakdown_skew_bilanczos_warn":
		// Strongly skew-dominated non-normal operator (skew ~ 73.2% vs 81.0% cap = 90.4% >= 85% warn).
		a := [][]float64{
			{2.5, -2.2, 0.35, 0.0, 0.0, 0.0},
			{2.0, 2.6, -2.2, 0.35, 0.0, 0.0},
			{-0.35, 2.0, 2.6, -2.2, 0.35, 0.0},
			{0.0, -0.35, 2.0, 2.5, -2.2, 0.35},
			{0.0, 0.0, -0.35, 2.0, 2.6, -2.2},
			{0.0, 0.0, 0.0, -0.35, 2.0, 2.5},
		}
		return QMRSpec{
			ScannerName:       name,
			Preset:            preset,
			StateLabels:       labels,
			OperatorA:         a,
			RightHandSideB:    []float64{2.7, -1.6, 2.3, -1.8, 2.5, 1.5},
			ResidualTolerance: 1e-10,
			MaxSteps:          12,
			MaxSkewCapPct:     81.0,
		}
	case "lanczos_shadow_orthogonality_breakdown_breach":
		// Rank-deficient non-Hermitian operator (Row 5 == Row 4) with inconsistent RHS -> stagnation breach.
		a := [][]float64{
			{4.5, -1.3, 0.0, 0.0, 0.0, 0.0},
			{0.85, 4.6, -1.3, 0.0, 0.0, 0.0},
			{0.0, 0.85, 4.5, -1.2, 0.0, 0.0},
			{0.0, 0.0, 0.85, 4.7, -1.1, 0.0},
			{0.0, 0.0, 0.0, 0.75, 3.2, -1.4},
			{0.0, 0.0, 0.0, 0.75, 3.2, -1.4},
		}
		return QMRSpec{
			ScannerName:       name,
			Preset:            preset,
			StateLabels:       labels,
			OperatorA:         a,
			RightHandSideB:    []float64{2.2, -1.4, 1.9, 2.3, 3.5, -1.0},
			ResidualTolerance: 1e-9,
			MaxSteps:          12,
			MaxSkewCapPct:     80.0,
		}
	default:
		if preset == "" {
			preset = "certified_qmr_bilanczos_quasiminimal_converged"
		}
		// Balanced non-Hermitian advection-diffusion system: dual A / A^T bi-Lanczos, skew ~ 29.1% / 75% (38.8%).
		a := [][]float64{
			{4.9, -1.4, 0.25, 0.0, 0.0, 0.0},
			{0.9, 5.1, -1.4, 0.25, 0.0, 0.0},
			{-0.25, 0.9, 5.2, -1.35, 0.25, 0.0},
			{0.0, -0.25, 0.9, 5.0, -1.4, 0.25},
			{0.0, 0.0, -0.25, 0.9, 5.3, -1.35},
			{0.0, 0.0, 0.0, -0.25, 0.9, 4.8},
		}
		return QMRSpec{
			ScannerName:       name,
			Preset:            preset,
			StateLabels:       labels,
			OperatorA:         a,
			RightHandSideB:    []float64{2.6, -1.5, 2.8, -1.3, 2.4, 1.7},
			ResidualTolerance: 1e-10,
			MaxSteps:          12,
			MaxSkewCapPct:     75.0,
		}
	}
}

func matVecQMR(a [][]float64, x []float64) []float64 {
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

func matTransVecQMR(a [][]float64, w []float64) []float64 {
	n := len(w)
	out := make([]float64, n)
	for j := 0; j < n; j++ {
		s := 0.0
		for i := 0; i < n; i++ {
			s += a[i][j] * w[i]
		}
		out[j] = s
	}
	return out
}

func dotQMR(u, v []float64) float64 {
	s := 0.0
	for i := range u {
		s += u[i] * v[i]
	}
	return s
}

func norm2QMR(u []float64) float64 {
	return math.Sqrt(dotQMR(u, u))
}

// solveUpperHessenbergGivensQR solves min_y ||rho1 * e_1 - H_{k+1 x k} y||_2 via Givens QR.
func solveUpperHessenbergGivensQR(hMat [][]float64, k int, rho1 float64) ([]float64, float64) {
	r := make([][]float64, k+1)
	for i := 0; i <= k; i++ {
		r[i] = make([]float64, k)
		copy(r[i], hMat[i][:k])
	}
	g := make([]float64, k+1)
	g[0] = rho1

	for j := 0; j < k; j++ {
		a := r[j][j]
		b := r[j+1][j]
		hyp := math.Hypot(a, b)
		if hyp <= 1e-30 {
			continue
		}
		cs := a / hyp
		sn := b / hyp
		for col := j; col < k; col++ {
			top := cs*r[j][col] + sn*r[j+1][col]
			bot := -sn*r[j][col] + cs*r[j+1][col]
			r[j][col] = top
			r[j+1][col] = bot
		}
		gTop := cs*g[j] + sn*g[j+1]
		gBot := -sn*g[j] + cs*g[j+1]
		g[j] = gTop
		g[j+1] = gBot
	}

	y := make([]float64, k)
	for i := k - 1; i >= 0; i-- {
		s := g[i]
		for j := i + 1; j < k; j++ {
			s -= r[i][j] * y[j]
		}
		if math.Abs(r[i][i]) > 1e-14 {
			y[i] = s / r[i][i]
		}
	}
	return y, math.Abs(g[k])
}

// ScanQMR executes Freund & Nachtigal's two-sided Bi-Lanczos QMR solver using
// forward A and adjoint A^T products and Givens QR quasi-minimization.
func ScanQMR(spec QMRSpec) (*QMRReport, error) {
	n := len(spec.OperatorA)
	if n == 0 || len(spec.RightHandSideB) != n || len(spec.StateLabels) != n {
		return nil, errors.New("qmr: operator_a, right_hand_side_b, and state_labels must have matching non-zero dimension")
	}
	frobA2 := 0.0
	frobSkew2 := 0.0
	rowSkew := make([]float64, n)
	for i := 0; i < n; i++ {
		if len(spec.OperatorA[i]) != n {
			return nil, fmt.Errorf("qmr: row %d length (%d) != %d", i, len(spec.OperatorA[i]), n)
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
		return nil, errors.New("qmr: operator_a must be non-zero")
	}
	skewRatioPct := (math.Sqrt(frobSkew2) / math.Sqrt(frobA2)) * 100.0

	tol := spec.ResidualTolerance
	if tol <= 0 {
		tol = 1e-10
	}
	maxSteps := spec.MaxSteps
	if maxSteps <= 0 || maxSteps > 2*n {
		maxSteps = n
	}
	maxSkewCap := spec.MaxSkewCapPct
	if maxSkewCap <= 0 {
		maxSkewCap = 75.0
	}

	rho1 := norm2QMR(spec.RightHandSideB)
	if rho1 <= 1e-15 {
		return nil, errors.New("qmr: right_hand_side_b must be non-zero")
	}

	vBasis := make([][]float64, 0, maxSteps+1)
	wBasis := make([][]float64, 0, maxSteps+1)
	deltas := make([]float64, 0, maxSteps+1)

	v1 := make([]float64, n)
	w1 := make([]float64, n)
	for i := 0; i < n; i++ {
		v1[i] = spec.RightHandSideB[i] / rho1
		w1[i] = v1[i]
	}
	vBasis = append(vBasis, v1)
	wBasis = append(wBasis, w1)
	deltas = append(deltas, 1.0)

	hTilde := make([][]float64, maxSteps+1)
	for i := range hTilde {
		hTilde[i] = make([]float64, maxSteps)
	}

	fwdCnt := 0
	adjCnt := 0
	stepsRun := 0
	minDelta := 1.0
	monotoneQuasi := true
	prevQuasi := rho1
	finalQuasi := rho1
	xBest := make([]float64, n)

	for j := 0; j < maxSteps; j++ {
		dj := deltas[j]
		if math.Abs(dj) <= 1e-14 {
			break
		}
		if math.Abs(dj) < minDelta {
			minDelta = math.Abs(dj)
		}

		u := matVecQMR(spec.OperatorA, vBasis[j])
		fwdCnt++
		z := matTransVecQMR(spec.OperatorA, wBasis[j])
		adjCnt++

		// Bi-orthogonal projection against W_j, V_j so A V_k = V_{k+1} H_tilde_k holds to machine precision
		for i := 0; i <= j; i++ {
			hIJ := dotQMR(wBasis[i], u) / deltas[i]
			hTilde[i][j] = hIJ
			for idx := 0; idx < n; idx++ {
				u[idx] -= hIJ * vBasis[i][idx]
			}
			gIJ := dotQMR(z, vBasis[i]) / deltas[i]
			for idx := 0; idx < n; idx++ {
				z[idx] -= gIJ * wBasis[i][idx]
			}
		}

		vNextNorm := norm2QMR(u)
		wNextNorm := norm2QMR(z)
		hTilde[j+1][j] = vNextNorm
		stepsRun = j + 1

		yk, qRes := solveUpperHessenbergGivensQR(hTilde, stepsRun, rho1)
		if qRes > prevQuasi+1e-12 {
			monotoneQuasi = false
		}
		prevQuasi = qRes
		finalQuasi = qRes

		xCand := make([]float64, n)
		for col := 0; col < stepsRun; col++ {
			for idx := 0; idx < n; idx++ {
				xCand[idx] += vBasis[col][idx] * yk[col]
			}
		}
		xBest = xCand

		ax := matVecQMR(spec.OperatorA, xBest)
		resSq := 0.0
		for idx := 0; idx < n; idx++ {
			df := spec.RightHandSideB[idx] - ax[idx]
			resSq += df * df
		}
		if math.Sqrt(resSq)/rho1 <= tol || vNextNorm <= 1e-14 || wNextNorm <= 1e-14 {
			break
		}

		vNext := make([]float64, n)
		wNext := make([]float64, n)
		for idx := 0; idx < n; idx++ {
			vNext[idx] = u[idx] / vNextNorm
			wNext[idx] = z[idx] / wNextNorm
		}
		dNext := dotQMR(wNext, vNext)
		vBasis = append(vBasis, vNext)
		wBasis = append(wBasis, wNext)
		deltas = append(deltas, dNext)
	}

	// Verify dual bi-orthogonality <w_p, v_q> == 0 for p != q
	biOrthoOK := len(vBasis) >= 1
	for p := 0; p < len(vBasis) && biOrthoOK; p++ {
		for q := 0; q < len(vBasis); q++ {
			if p == q {
				continue
			}
			if math.Abs(dotQMR(wBasis[p], vBasis[q])) > 1e-8 {
				biOrthoOK = false
				break
			}
		}
	}

	axFinal := matVecQMR(spec.OperatorA, xBest)
	resVec := make([]float64, n)
	for i := 0; i < n; i++ {
		resVec[i] = spec.RightHandSideB[i] - axFinal[i]
	}
	trueRes := norm2QMR(resVec)
	relRes := trueRes / rho1
	qmrBound := finalQuasi * math.Sqrt(float64(stepsRun+1))
	boundHolds := trueRes <= qmrBound+1e-8
	convOK := relRes <= tol

	maxSt := 1e-9
	for _, sv := range xBest {
		if math.Abs(sv) > maxSt {
			maxSt = math.Abs(sv)
		}
	}
	vars := make([]QMRVariableItem, n)
	for i := 0; i < n; i++ {
		reg := "BILANCZOS_BIORTHO_CLEAN"
		if math.Abs(resVec[i]) > 1e-3 {
			reg = "SERIOUS_BREAKDOWN_STALL"
		} else if skewRatioPct >= 0.85*maxSkewCap || minDelta < 0.15 {
			reg = "HIGH_SKEW_LOOKAHEAD"
		}
		vars[i] = QMRVariableItem{
			VarIndex:        i,
			VarLabel:        spec.StateLabels[i],
			SolvedState:     xBest[i],
			ComponentResAbs: math.Abs(resVec[i]),
			RowSkewNorm2:    rowSkew[i],
			BiLanczosRegime: reg,
			ClampedStatePct: max(5, min(100, int(math.Round((math.Abs(xBest[i])/maxSt)*100.0)))),
		}
	}

	skewUtilPct := (skewRatioPct / maxSkewCap) * 100.0
	ringPct := max(0, min(100, int(math.Round(skewUtilPct))))

	verdict := "CERTIFIED_QMR_BILANCZOS_QUASIMINIMAL_CONVERGED"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf("Freund-Nachtigal two-sided QMR converged in %d steps (A=%d, A^T=%d): rel_res=%.2e <= %.1e, min_|delta|=%.3f, bi_ortho=%v.",
		stepsRun, fwdCnt, adjCnt, relRes, tol, minDelta, biOrthoOK)

	if !convOK || !biOrthoOK || !monotoneQuasi || !boundHolds || skewRatioPct > maxSkewCap {
		verdict = "VIOLATED_QMR_SERIOUS_BREAKDOWN_OR_STAGNATION"
		gateSafe = false
		score = 19
		ringPct = 100
		diag = fmt.Sprintf("Freund-Nachtigal QMR breakdown/stagnation breach: rel_res=%.2e (tol %.1e), min_|delta|=%.3e, skew=%.1f%%/%.1f%%.",
			relRes, tol, minDelta, skewRatioPct, maxSkewCap)
	} else if skewUtilPct >= 85.0 || minDelta < 0.15 {
		verdict = "WARN_NEAR_BREAKDOWN_DELTA_OR_HIGH_SKEW"
		gateSafe = true
		score = 85
		diag = fmt.Sprintf("Freund-Nachtigal QMR converged under high skew / small delta warning: skew=%.1f%%/%.1f%% (%.1f%%), min_|delta|=%.3f, rel_res=%.2e.",
			skewRatioPct, maxSkewCap, skewUtilPct, minDelta, relRes)
	}

	name := spec.ScannerName
	if name == "" {
		name = "qmr-bilanczos"
	}
	preset := spec.Preset
	if preset == "" {
		preset = "custom"
	}

	canon := fmt.Sprintf("qmr|%s|%s|%d|%d|%d|%.3e|%.4f|%.2f|%s",
		name, preset, n, stepsRun, adjCnt, relRes, minDelta, skewRatioPct, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &QMRReport{
		ScanID:                    "qmr_" + digest[:12],
		ScannerName:               name,
		Preset:                    preset,
		DimensionN:                n,
		BiLanczosStepsRun:         stepsRun,
		ForwardMatVecsA:           fwdCnt,
		AdjointMatVecsAT:          adjCnt,
		MinBiOrthogonalDeltaAbs:   minDelta,
		InitialQuasiResNorm2:      rho1,
		FinalQuasiResNorm2:        finalQuasi,
		QMRUpperBoundNorm2:        qmrBound,
		TrueFinalResidualNorm2:    trueRes,
		RelativeResidualNorm2:     relRes,
		ResidualTolerance:         tol,
		SkewAsymmetryRatioPct:     skewRatioPct,
		MaxSkewCapPct:             maxSkewCap,
		ClampedSkewRingPct:        ringPct,
		BiOrthogonalityVerified:   biOrthoOK,
		MonotoneQuasiResVerified:  monotoneQuasi,
		QMRBoundHoldsVerified:     boundHolds,
		ResidualConvergedVerified: convOK,
		HealthScorePct:            score,
		Diagnostic:                diag,
		Variables:                 vars,
		Verdict:                   verdict,
		GateQMRSafe:               gateSafe,
		ProofDigestSHA256:         digest,
	}, nil
}
