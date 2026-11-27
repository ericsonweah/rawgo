// Package symmlq implements the Paige-Saunders (1975) SYMMLQ Lanczos-LQ orthogonal
// projection solver for symmetric indefinite linear systems A x = b, guaranteeing
// monotonic Euclidean solution-error reduction ||x* - x_k^L||_2 without pivot breakdown.
package symmlq

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
)

// SYMMLQSpec defines a symmetric (possibly indefinite) conservation system A x = b.
type SYMMLQSpec struct {
	ScannerName       string      `json:"scanner_name"`
	Preset            string      `json:"preset,omitempty"`
	StateLabels       []string    `json:"state_labels"`
	OperatorA         [][]float64 `json:"operator_a"`
	RightHandSideB    []float64   `json:"right_hand_side_b"`
	ResidualTolerance float64     `json:"residual_tolerance"`
	MaxIterations     int         `json:"max_iterations"`
	MaxConditionCap   float64     `json:"max_condition_cap"`
}

// SYMMLQVariableItem captures one solved conservation coordinate, residual, and eigenvalue.
type SYMMLQVariableItem struct {
	VarIndex         int     `json:"var_index"`
	VarLabel         string  `json:"var_label"`
	SolvedLQCoord    float64 `json:"solved_lq_coord"`
	ComponentResAbs  float64 `json:"component_res_abs"`
	EigenSpectrumVal float64 `json:"eigen_spectrum_val"`
	InertiaBranch    string  `json:"inertia_branch"`
	ClampedCoordPct  int     `json:"clamped_coord_pct"`
}

// SYMMLQReport contains the machine-checkable Paige-Saunders SYMMLQ convergence certificate.
type SYMMLQReport struct {
	ScanID                     string               `json:"scan_id"`
	ScannerName                string               `json:"scanner_name"`
	Preset                     string               `json:"preset"`
	DimensionN                 int                  `json:"dimension_n"`
	LanczosLQStepsRun          int                  `json:"lanczos_lq_steps_run"`
	PositiveEigenCount         int                  `json:"positive_eigen_count"`
	NegativeEigenCount         int                  `json:"negative_eigen_count"`
	ZeroEigenCount             int                  `json:"zero_eigen_count"`
	NearZeroPivotsBypassed     int                  `json:"near_zero_pivots_bypassed"`
	InitialErrorNorm2          float64              `json:"initial_error_norm_2"`
	FinalErrorNorm2            float64              `json:"final_error_norm_2"`
	FinalResidualNorm2         float64              `json:"final_residual_norm_2"`
	RelativeResidualNorm2      float64              `json:"relative_residual_norm_2"`
	ResidualTolerance          float64              `json:"residual_tolerance"`
	SpectralCondition2         float64              `json:"spectral_condition_2"`
	MaxConditionCap            float64              `json:"max_condition_cap"`
	ConditionUtilizationPct    float64              `json:"condition_utilization_pct"`
	ClampedConditionRingPct    int                  `json:"clamped_condition_ring_pct"`
	SymmetryVerified           bool                 `json:"symmetry_verified"`
	IndefiniteSpectrumVerified bool                 `json:"indefinite_spectrum_verified"`
	MonotoneErrorNormVerified  bool                 `json:"monotone_error_norm_verified"`
	MonotoneSolutionNormOK     bool                 `json:"monotone_solution_norm_ok"`
	ResidualConvergedVerified  bool                 `json:"residual_converged_verified"`
	HealthScorePct             int                  `json:"health_score_pct"`
	Diagnostic                 string               `json:"diagnostic"`
	Variables                  []SYMMLQVariableItem `json:"variables"`
	Verdict                    string               `json:"verdict"`
	GateSYMMLQSafe             bool                 `json:"gate_symmlq_safe"`
	ProofDigestSHA256          string               `json:"proof_digest_sha256"`
}

// PresetSYMMLQSpec returns deterministic symmetric indefinite conservation systems.
func PresetSYMMLQSpec(preset, scannerName string) SYMMLQSpec {
	name := scannerName
	if name == "" {
		name = "symmlq-lanczos-lq-v51"
	}
	labels := []string{
		"vel_flux_q0",
		"vel_flux_q1",
		"mass_pot_q2",
		"lagrange_p3",
		"lagrange_p4",
		"lagrange_p5",
	}

	switch preset {
	case "near_zero_lanczos_pivot_high_kappa_warn":
		// Symmetric indefinite 6x6 with isotropic step-1 Lanczos pivot alpha_1 = v_1^T A v_1 = 0
		// (where CG divides by zero immediately) and weak negative mode ~ -0.088 -> kappa_2 ~ 143.5 / 160.0 (89.7% warn).
		a := [][]float64{
			{5.00, 0.00, 0.45, 0.00, 0.00, 0.00},
			{0.00, -5.00, 0.00, 0.45, 0.00, 0.00},
			{0.45, 0.00, 12.6, 0.00, 0.35, 0.00},
			{0.00, 0.45, 0.00, -4.20, 0.00, 0.12},
			{0.00, 0.00, 0.35, 0.00, 6.40, 0.00},
			{0.00, 0.00, 0.00, 0.12, 0.00, -0.088},
		}
		return SYMMLQSpec{
			ScannerName:       name,
			Preset:            preset,
			StateLabels:       labels,
			OperatorA:         a,
			RightHandSideB:    []float64{2.0, 2.0, 0.0, 0.0, 0.0, 0.0},
			ResidualTolerance: 1e-10,
			MaxIterations:     18,
			MaxConditionCap:   160.0,
		}
	case "singular_indefinite_kernel_inconsistent_breach":
		// Rank-deficient symmetric indefinite operator (Row 5 == -Row 4) with inconsistent RHS.
		a := [][]float64{
			{4.8, 0.30, 0.00, 0.00, 0.00, 0.00},
			{0.30, -3.9, 0.20, 0.00, 0.00, 0.00},
			{0.00, 0.20, 5.5, -0.25, 0.00, 0.00},
			{0.00, 0.00, -0.25, -4.2, 0.00, 0.00},
			{0.00, 0.00, 0.00, 0.00, 2.5, -2.5},
			{0.00, 0.00, 0.00, 0.00, -2.5, 2.5},
		}
		return SYMMLQSpec{
			ScannerName:       name,
			Preset:            preset,
			StateLabels:       labels,
			OperatorA:         a,
			RightHandSideB:    []float64{1.8, -2.0, 1.5, 2.1, 2.0, 2.0},
			ResidualTolerance: 1e-9,
			MaxIterations:     18,
			MaxConditionCap:   120.0,
		}
	default:
		if preset == "" {
			preset = "certified_symmlq_indefinite_lanczos_converged"
		}
		// Balanced 3+/3- symmetric indefinite system with kappa_2 ~ 2.1
		a := [][]float64{
			{5.4, 0.35, 0.00, -0.30, 0.00, 0.00},
			{0.35, 6.1, 0.25, 0.00, -0.28, 0.00},
			{0.00, 0.25, 4.9, 0.00, 0.00, -0.25},
			{-0.30, 0.00, 0.00, -4.2, 0.22, 0.00},
			{0.00, -0.28, 0.00, 0.22, -5.1, 0.20},
			{0.00, 0.00, -0.25, 0.00, 0.20, -3.8},
		}
		return SYMMLQSpec{
			ScannerName:       name,
			Preset:            preset,
			StateLabels:       labels,
			OperatorA:         a,
			RightHandSideB:    []float64{2.2, -1.9, 2.7, -1.6, 2.4, -2.1},
			ResidualTolerance: 1e-10,
			MaxIterations:     18,
			MaxConditionCap:   120.0,
		}
	}
}

func matVecSym(a [][]float64, x []float64) []float64 {
	n := len(x)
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

func dotSym(u, v []float64) float64 {
	s := 0.0
	for i := range u {
		s += u[i] * v[i]
	}
	return s
}

func norm2Sym(u []float64) float64 {
	return math.Sqrt(dotSym(u, u))
}

func solveDenseGaussianRef(a [][]float64, b []float64) ([]float64, bool) {
	n := len(b)
	aug := make([][]float64, n)
	for i := 0; i < n; i++ {
		aug[i] = make([]float64, n+1)
		copy(aug[i], a[i])
		aug[i][n] = b[i]
	}
	for col := 0; col < n; col++ {
		piv := col
		for r := col + 1; r < n; r++ {
			if math.Abs(aug[r][col]) > math.Abs(aug[piv][col]) {
				piv = r
			}
		}
		if math.Abs(aug[piv][col]) <= 1e-11 {
			return nil, false
		}
		aug[col], aug[piv] = aug[piv], aug[col]
		div := aug[col][col]
		for j := col; j <= n; j++ {
			aug[col][j] /= div
		}
		for r := 0; r < n; r++ {
			if r != col && aug[r][col] != 0 {
				f := aug[r][col]
				for j := col; j <= n; j++ {
					aug[r][j] -= f * aug[col][j]
				}
			}
		}
	}
	sol := make([]float64, n)
	for i := 0; i < n; i++ {
		sol[i] = aug[i][n]
	}
	return sol, true
}

func jacobiEigenSym(a [][]float64) []float64 {
	n := len(a)
	m := make([][]float64, n)
	for i := 0; i < n; i++ {
		m[i] = make([]float64, n)
		copy(m[i], a[i])
	}
	for sw := 0; sw < 80; sw++ {
		maxOff := 0.0
		p, q := 0, 1
		for i := 0; i < n; i++ {
			for j := i + 1; j < n; j++ {
				if math.Abs(m[i][j]) > maxOff {
					maxOff = math.Abs(m[i][j])
					p, q = i, j
				}
			}
		}
		if maxOff < 1e-13 {
			break
		}
		tau := (m[q][q] - m[p][p]) / (2.0 * m[p][q])
		var t float64
		if tau >= 0 {
			t = 1.0 / (tau + math.Sqrt(1.0+tau*tau))
		} else {
			t = -1.0 / (-tau + math.Sqrt(1.0+tau*tau))
		}
		c := 1.0 / math.Sqrt(1.0+t*t)
		s := t * c
		app, aqq, apq := m[p][p], m[q][q], m[p][q]
		m[p][p] = app - t*apq
		m[q][q] = aqq + t*apq
		m[p][q], m[q][p] = 0, 0
		for k := 0; k < n; k++ {
			if k != p && k != q {
				akp, akq := m[k][p], m[k][q]
				m[k][p] = c*akp - s*akq
				m[p][k] = m[k][p]
				m[k][q] = s*akp + c*akq
				m[q][k] = m[k][q]
			}
		}
	}
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		out[i] = m[i][i]
	}
	sort.Float64s(out)
	return out
}

// ScanSYMMLQ executes Paige-Saunders SYMMLQ Lanczos-LQ factorization on A x = b
// and certifies monotonic Euclidean error contraction ||x* - x_k^L||_2.
func ScanSYMMLQ(spec SYMMLQSpec) (*SYMMLQReport, error) {
	n := len(spec.OperatorA)
	if n == 0 || len(spec.RightHandSideB) != n || len(spec.StateLabels) != n {
		return nil, errors.New("symmlq: operator_a, right_hand_side_b, and state_labels must have matching non-zero dimension")
	}
	symOK := true
	for i := 0; i < n; i++ {
		if len(spec.OperatorA[i]) != n {
			return nil, fmt.Errorf("symmlq: row %d length (%d) != %d", i, len(spec.OperatorA[i]), n)
		}
		for j := i + 1; j < n; j++ {
			if math.Abs(spec.OperatorA[i][j]-spec.OperatorA[j][i]) > 1e-9 {
				symOK = false
			}
		}
	}
	tol := spec.ResidualTolerance
	if tol <= 0 {
		tol = 1e-10
	}
	maxIter := spec.MaxIterations
	if maxIter <= 0 {
		maxIter = 3 * n
	}
	capCond := spec.MaxConditionCap
	if capCond <= 0 {
		capCond = 120.0
	}

	beta1 := norm2Sym(spec.RightHandSideB)
	if beta1 <= 1e-15 {
		return nil, errors.New("symmlq: right_hand_side_b must be non-zero")
	}

	xRef, refOK := solveDenseGaussianRef(spec.OperatorA, spec.RightHandSideB)
	initErrNorm := 0.0
	if refOK {
		initErrNorm = norm2Sym(xRef)
	}
	prevErrNorm := initErrNorm
	monotoneErrOK := true
	prevSolNorm := 0.0
	monotoneSolOK := true

	// Lanczos basis V and incremental Givens LQ recurrence for T_bar_k^T u = beta1 * e_1
	vBasis := make([][]float64, 0, maxIter+2)
	v1 := make([]float64, n)
	for i := 0; i < n; i++ {
		v1[i] = spec.RightHandSideB[i] / beta1
	}
	vBasis = append(vBasis, make([]float64, n)) // v_0 = 0
	vBasis = append(vBasis, v1)                  // v_1

	wBar := make([]float64, n)
	copy(wBar, v1)
	xLQ := make([]float64, n)
	xBest := make([]float64, n)

	cs := make([]float64, maxIter+3)
	sn := make([]float64, maxIter+3)
	zeta := make([]float64, maxIter+3)
	beta := make([]float64, maxIter+3)
	beta[1] = beta1

	nearZeroPivots := 0
	stepsRun := 0

	for k := 1; k <= maxIter; k++ {
		vk := vBasis[k]
		u := matVecSym(spec.OperatorA, vk)
		if k > 1 {
			for i := 0; i < n; i++ {
				u[i] -= beta[k] * vBasis[k-1][i]
			}
		}
		alphaK := dotSym(vk, u)
		for i := 0; i < n; i++ {
			u[i] -= alphaK * vk[i]
		}
		// Reorthogonalize against previous Lanczos vectors to preserve exact Krylov subspace
		for j := 1; j <= k; j++ {
			proj := dotSym(vBasis[j], u)
			for i := 0; i < n; i++ {
				u[i] -= proj * vBasis[j][i]
			}
		}
		betaNext := norm2Sym(u)
		beta[k+1] = betaNext
		vNext := make([]float64, n)
		if betaNext > 1e-14 {
			for i := 0; i < n; i++ {
				vNext[i] = u[i] / betaNext
			}
		}
		vBasis = append(vBasis, vNext)

		// Apply stored right Givens rotations G_{k-2}, G_{k-1} to row k of T_bar_k^T:
		// Initial row k has beta[k] at col k-1, alphaK at col k, betaNext at col k+1.
		epsK := 0.0
		dltK := beta[k]
		gamBar := alphaK
		if k >= 3 {
			// G_{k-2} acted on cols (k-2, k-1): new col k-2 = sn[k-2]*beta[k], new col k-1 = -cs[k-2]*beta[k]
			// Using standard Givens [c, s; -s, c] applied from right:
			// [col_{a}, col_{b}] * [c, -s; s, c] = [c*col_a + s*col_b, -s*col_a + c*col_b]
			epsK = sn[k-2] * dltK
			dltK = cs[k-2] * dltK
		}
		if k >= 2 {
			// G_{k-1} acts on cols (k-1, k): [dltK, alphaK] * [c_{k-1}, -s_{k-1}; s_{k-1}, c_{k-1}]
			newDlt := cs[k-1]*dltK + sn[k-1]*gamBar
			newGam := -sn[k-1]*dltK + cs[k-1]*gamBar
			dltK = newDlt
			gamBar = newGam
		}

		if math.Abs(gamBar) <= 1e-6 {
			nearZeroPivots++
		}

		gamK := math.Hypot(gamBar, betaNext)
		stepsRun = k
		if gamK <= 1e-15 {
			break
		}
		cK := gamBar / gamK
		sK := betaNext / gamK
		cs[k] = cK
		sn[k] = sK

		// Forward-substitute row k of L_k z_k = beta1 * e_1
		rhs := 0.0
		if k == 1 {
			rhs = beta1
		}
		num := rhs
		if k >= 3 {
			num -= epsK * zeta[k-2]
		}
		if k >= 2 {
			num -= dltK * zeta[k-1]
		}
		zeta[k] = num / gamK

		// Update orthonormal LQ basis w_k = c_k * wBar + s_k * v_{k+1}, wBar_{k+1} = -s_k * wBar + c_k * v_{k+1}
		wK := make([]float64, n)
		wBarNext := make([]float64, n)
		for i := 0; i < n; i++ {
			wK[i] = cK*wBar[i] + sK*vNext[i]
			wBarNext[i] = -sK*wBar[i] + cK*vNext[i]
			xLQ[i] += zeta[k] * wK[i]
		}
		wBar = wBarNext

		solNorm := norm2Sym(xLQ)
		if solNorm < prevSolNorm-1e-10 {
			monotoneSolOK = false
		}
		prevSolNorm = solNorm

		if refOK {
			diff := make([]float64, n)
			for i := 0; i < n; i++ {
				diff[i] = xRef[i] - xLQ[i]
			}
			errNorm := norm2Sym(diff)
			if errNorm > prevErrNorm+1e-10 {
				monotoneErrOK = false
			}
			prevErrNorm = errNorm
		}

		copy(xBest, xLQ)
		// Also check Galerkin CG-point x_k^C = x_{k-1}^L + (num / gamBar) * wBar_old when well-defined
		if math.Abs(cK) > 1e-12 {
			xCG := make([]float64, n)
			zetaC := zeta[k] / cK
			for i := 0; i < n; i++ {
				// x_{k-1}^L = xLQ - zeta[k]*wK; wBar_old = cK*wK - sK*wBarNext
				wBarOld := cK*wK[i] - sK*wBar[i]
				xCG[i] = (xLQ[i] - zeta[k]*wK[i]) + zetaC*wBarOld
			}
			axCG := matVecSym(spec.OperatorA, xCG)
			resCG := 0.0
			for i := 0; i < n; i++ {
				d := spec.RightHandSideB[i] - axCG[i]
				resCG += d * d
			}
			if math.Sqrt(resCG)/beta1 <= tol {
				copy(xBest, xCG)
				if betaNext <= 1e-14 {
					break
				}
			}
		}

		axLQ := matVecSym(spec.OperatorA, xLQ)
		resLQ := 0.0
		for i := 0; i < n; i++ {
			d := spec.RightHandSideB[i] - axLQ[i]
			resLQ += d * d
		}
		if math.Sqrt(resLQ)/beta1 <= tol || betaNext <= 1e-14 {
			copy(xBest, xLQ)
			break
		}
	}

	axFinal := matVecSym(spec.OperatorA, xBest)
	resVec := make([]float64, n)
	for i := 0; i < n; i++ {
		resVec[i] = spec.RightHandSideB[i] - axFinal[i]
	}
	finalRes := norm2Sym(resVec)
	relRes := finalRes / beta1
	convergedOK := relRes <= tol && symOK

	finalErr := 0.0
	if refOK {
		diff := make([]float64, n)
		for i := 0; i < n; i++ {
			diff[i] = xRef[i] - xLQ[i]
		}
		finalErr = norm2Sym(diff)
	}

	eigs := jacobiEigenSym(spec.OperatorA)
	posCnt, negCnt, zeroCnt := 0, 0, 0
	maxAbsEig := 0.0
	minAbsEig := math.Inf(1)
	for _, ev := range eigs {
		ab := math.Abs(ev)
		if ab <= 1e-8 {
			zeroCnt++
		} else {
			if ev > 0 {
				posCnt++
			} else {
				negCnt++
			}
			if ab > maxAbsEig {
				maxAbsEig = ab
			}
			if ab < minAbsEig {
				minAbsEig = ab
			}
		}
	}
	cond2 := 1.0
	if zeroCnt > 0 || math.IsInf(minAbsEig, 1) || minAbsEig <= 0 {
		cond2 = capCond * 10.0
	} else {
		cond2 = maxAbsEig / minAbsEig
	}
	indefOK := posCnt > 0 && negCnt > 0

	maxCoord := 1e-9
	for _, v := range xBest {
		if math.Abs(v) > maxCoord {
			maxCoord = math.Abs(v)
		}
	}
	vars := make([]SYMMLQVariableItem, n)
	for i := 0; i < n; i++ {
		br := "POSITIVE_INERTIA"
		if math.Abs(eigs[i]) <= 1e-8 {
			br = "ZERO_NULL_MODE"
		} else if eigs[i] < 0 {
			br = "NEGATIVE_INERTIA"
		}
		vars[i] = SYMMLQVariableItem{
			VarIndex:         i,
			VarLabel:         spec.StateLabels[i],
			SolvedLQCoord:    xBest[i],
			ComponentResAbs:  math.Abs(resVec[i]),
			EigenSpectrumVal: eigs[i],
			InertiaBranch:    br,
			ClampedCoordPct:  max(4, min(100, int(math.Round((math.Abs(xBest[i])/maxCoord)*100.0)))),
		}
	}

	condUtilPct := (cond2 / capCond) * 100.0
	ringPct := max(0, min(100, int(math.Round(condUtilPct))))

	verdict := "CERTIFIED_SYMMLQ_ORTHOGONAL_LQ_CONVERGED"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf("Paige-Saunders SYMMLQ converged in %d steps: rel_res=%.2e <= %.1e, signature=(%d+/%d-/%d0), kappa_2=%.2f, monotone ||x*-x_k^L||_2=%v.",
		stepsRun, relRes, tol, posCnt, negCnt, zeroCnt, cond2, monotoneErrOK)

	if !symOK || zeroCnt > 0 || !convergedOK || !monotoneErrOK || cond2 > capCond {
		verdict = "VIOLATED_SINGULAR_KERNEL_OR_LQ_STAGNATION"
		gateSafe = false
		score = 19
		ringPct = 100
		diag = fmt.Sprintf("SYMMLQ kernel/conditioning breach: zero_eigs=%d, rel_res=%.2e (tol %.1e), kappa_2=%.2f vs cap %.1f.",
			zeroCnt, relRes, tol, cond2, capCond)
	} else if condUtilPct >= 85.0 || nearZeroPivots > 0 {
		verdict = "WARN_NEAR_ZERO_PIVOT_OR_HIGH_KAPPA"
		gateSafe = true
		score = 85
		diag = fmt.Sprintf("SYMMLQ converged bypassing near-zero pivot / high conditioning: near_zero_pivots=%d, kappa_2=%.2f/%.1f (%.1f%%), rel_res=%.2e.",
			nearZeroPivots, cond2, capCond, condUtilPct, relRes)
	}

	name := spec.ScannerName
	if name == "" {
		name = "symmlq-lanczos-lq"
	}
	preset := spec.Preset
	if preset == "" {
		preset = "custom"
	}

	canon := fmt.Sprintf("symmlq|%s|%s|%d|%d|%d|%d|%d|%d|%.3e|%.4f|%s",
		name, preset, n, stepsRun, posCnt, negCnt, zeroCnt, nearZeroPivots, relRes, cond2, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &SYMMLQReport{
		ScanID:                     "slq_" + digest[:12],
		ScannerName:                name,
		Preset:                     preset,
		DimensionN:                 n,
		LanczosLQStepsRun:          stepsRun,
		PositiveEigenCount:         posCnt,
		NegativeEigenCount:         negCnt,
		ZeroEigenCount:             zeroCnt,
		NearZeroPivotsBypassed:     nearZeroPivots,
		InitialErrorNorm2:          initErrNorm,
		FinalErrorNorm2:            finalErr,
		FinalResidualNorm2:         finalRes,
		RelativeResidualNorm2:      relRes,
		ResidualTolerance:          tol,
		SpectralCondition2:         cond2,
		MaxConditionCap:            capCond,
		ConditionUtilizationPct:    condUtilPct,
		ClampedConditionRingPct:    ringPct,
		SymmetryVerified:           symOK,
		IndefiniteSpectrumVerified: indefOK,
		MonotoneErrorNormVerified:  monotoneErrOK,
		MonotoneSolutionNormOK:     monotoneSolOK,
		ResidualConvergedVerified:  convergedOK,
		HealthScorePct:             score,
		Diagnostic:                 diag,
		Variables:                  vars,
		Verdict:                    verdict,
		GateSYMMLQSafe:             gateSafe,
		ProofDigestSHA256:          digest,
	}, nil
}
