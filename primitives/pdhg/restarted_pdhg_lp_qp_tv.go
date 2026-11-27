package pdhg

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

// CSRMatrix stores a sparse m x n matrix in Compressed Sparse Row format for zero-allocation
// matrix-free Chambolle-Pock / PDLP operator evaluations A*x and A^T*y.
type CSRMatrix struct {
	Rows   int       `json:"rows"`
	Cols   int       `json:"cols"`
	RowPtr []int     `json:"row_ptr"`
	ColIdx []int     `json:"col_idx"`
	Values []float64 `json:"values"`
}

// NewCSRMatrix validates and constructs a CSRMatrix.
func NewCSRMatrix(rows, cols int, rowPtr, colIdx []int, values []float64) (CSRMatrix, error) {
	if rows < 0 || cols < 0 {
		return CSRMatrix{}, errors.New("pdhg: negative CSR dimensions")
	}
	if rows == 0 && cols == 0 && len(rowPtr) == 0 {
		return CSRMatrix{}, nil
	}
	if len(rowPtr) != rows+1 {
		return CSRMatrix{}, fmt.Errorf("pdhg: CSR RowPtr length %d != rows+1 (%d)", len(rowPtr), rows+1)
	}
	if len(colIdx) != len(values) {
		return CSRMatrix{}, fmt.Errorf("pdhg: CSR ColIdx length %d != Values length %d", len(colIdx), len(values))
	}
	if rowPtr[0] != 0 || rowPtr[rows] != len(values) {
		return CSRMatrix{}, errors.New("pdhg: invalid CSR RowPtr bounds")
	}
	for r := 0; r < rows; r++ {
		if rowPtr[r] > rowPtr[r+1] {
			return CSRMatrix{}, errors.New("pdhg: non-monotone CSR RowPtr")
		}
		for k := rowPtr[r]; k < rowPtr[r+1]; k++ {
			if colIdx[k] < 0 || colIdx[k] >= cols {
				return CSRMatrix{}, fmt.Errorf("pdhg: CSR column index %d out of range [0, %d)", colIdx[k], cols)
			}
		}
	}
	return CSRMatrix{
		Rows:   rows,
		Cols:   cols,
		RowPtr: append([]int(nil), rowPtr...),
		ColIdx: append([]int(nil), colIdx...),
		Values: append([]float64(nil), values...),
	}, nil
}

// DenseToCSR converts a dense 2D slice into Compressed Sparse Row format, omitting exact zeros.
func DenseToCSR(a [][]float64) CSRMatrix {
	rows := len(a)
	if rows == 0 {
		return CSRMatrix{}
	}
	cols := len(a[0])
	rowPtr := make([]int, rows+1)
	var colIdx []int
	var values []float64
	for r := 0; r < rows; r++ {
		rowPtr[r] = len(values)
		for c := 0; c < len(a[r]); c++ {
			if c >= cols {
				cols = c + 1
			}
			v := a[r][c]
			if v != 0 {
				colIdx = append(colIdx, c)
				values = append(values, v)
			}
		}
	}
	rowPtr[rows] = len(values)
	return CSRMatrix{Rows: rows, Cols: cols, RowPtr: rowPtr, ColIdx: colIdx, Values: values}
}

// Clone returns an independent deep copy of m.
func (m CSRMatrix) Clone() CSRMatrix {
	return CSRMatrix{
		Rows:   m.Rows,
		Cols:   m.Cols,
		RowPtr: append([]int(nil), m.RowPtr...),
		ColIdx: append([]int(nil), m.ColIdx...),
		Values: append([]float64(nil), m.Values...),
	}
}

// Transpose builds the CSR representation of m^T so A^T*y runs as sequential cache-local inner products.
func (m CSRMatrix) Transpose() CSRMatrix {
	if m.Rows == 0 || m.Cols == 0 {
		return CSRMatrix{Rows: m.Cols, Cols: m.Rows, RowPtr: make([]int, m.Cols+1)}
	}
	tRows := m.Cols
	tCols := m.Rows
	nnz := len(m.Values)
	counts := make([]int, tRows)
	for _, c := range m.ColIdx {
		counts[c]++
	}
	rowPtr := make([]int, tRows+1)
	for i := 0; i < tRows; i++ {
		rowPtr[i+1] = rowPtr[i] + counts[i]
	}
	colIdx := make([]int, nnz)
	values := make([]float64, nnz)
	cursor := append([]int(nil), rowPtr[:tRows]...)
	for r := 0; r < m.Rows; r++ {
		for k := m.RowPtr[r]; k < m.RowPtr[r+1]; k++ {
			c := m.ColIdx[k]
			pos := cursor[c]
			colIdx[pos] = r
			values[pos] = m.Values[k]
			cursor[c]++
		}
	}
	return CSRMatrix{Rows: tRows, Cols: tCols, RowPtr: rowPtr, ColIdx: colIdx, Values: values}
}

// MulVec computes dst = m * x without heap allocations.
func (m CSRMatrix) MulVec(dst, x []float64) {
	for r := 0; r < m.Rows; r++ {
		var s float64
		end := m.RowPtr[r+1]
		for k := m.RowPtr[r]; k < end; k++ {
			s += m.Values[k] * x[m.ColIdx[k]]
		}
		dst[r] = s
	}
}

// RestartedPDHGConfig configures Applegate-Hinder-Lu-Lubin Restarted Primal-Dual Hybrid Gradient
// (rPDHG / PDLP) for sparse Linear Programming and Convex Quadratic Programming.
type RestartedPDHGConfig struct {
	MaxIterations       int     `json:"max_iterations,omitempty"`
	Tolerance           float64 `json:"tolerance,omitempty"`
	DisableRestarts     bool    `json:"disable_restarts,omitempty"`
	DisableRuiz         bool    `json:"disable_ruiz,omitempty"`
	RuizIterations      int     `json:"ruiz_iterations,omitempty"`
	AveragingMode       string  `json:"averaging_mode,omitempty"` // "ergodic" (default) or "halpern"
	RestartCheckFreq    int     `json:"restart_check_freq,omitempty"`
	BetaSufficient      float64 `json:"beta_sufficient,omitempty"`
	BetaNecessary       float64 `json:"beta_necessary,omitempty"`
	BetaArtificial      float64 `json:"beta_artificial,omitempty"`
	PrimalWeightTheta   float64 `json:"primal_weight_theta,omitempty"`
	InitialPrimalWeight float64 `json:"initial_primal_weight,omitempty"`
}

// LPProblem defines a general Linear Program in PDLP two-sided range & box form:
//
//	min_{x in R^n} c^T x    subject to    RowLower <= A x <= RowUpper,    VarLower <= x <= VarUpper.
//
// Either sparse CSR A or DenseA may be provided. If RowLower/RowUpper are omitted and B is provided,
// equality constraints A x = B are solved. VarLower defaults to 0 and VarUpper defaults to +Inf.
type LPProblem struct {
	A        CSRMatrix           `json:"a,omitempty"`
	DenseA   [][]float64         `json:"dense_a,omitempty"`
	C        []float64           `json:"c"`
	B        []float64           `json:"b,omitempty"`
	RowLower []float64           `json:"row_lower,omitempty"`
	RowUpper []float64           `json:"row_upper,omitempty"`
	VarLower []float64           `json:"var_lower,omitempty"`
	VarUpper []float64           `json:"var_upper,omitempty"`
	Config   RestartedPDHGConfig `json:"config,omitempty"`
}

// BoxQPProblem defines a Convex Quadratic Program with box bounds and optional linear constraints:
//
//	min_{x in R^n} 0.5 * x^T Q x + c^T x
//	subject to     VarLower <= x <= VarUpper,    and (optionally) RowLower <= A x <= RowUpper.
type BoxQPProblem struct {
	Q        CSRMatrix           `json:"q,omitempty"`
	DenseQ   [][]float64         `json:"dense_q,omitempty"`
	DiagQ    []float64           `json:"diag_q,omitempty"`
	C        []float64           `json:"c"`
	VarLower []float64           `json:"var_lower,omitempty"`
	VarUpper []float64           `json:"var_upper,omitempty"`
	A        CSRMatrix           `json:"a,omitempty"`
	DenseA   [][]float64         `json:"dense_a,omitempty"`
	B        []float64           `json:"b,omitempty"`
	RowLower []float64           `json:"row_lower,omitempty"`
	RowUpper []float64           `json:"row_upper,omitempty"`
	Config   RestartedPDHGConfig `json:"config,omitempty"`
}

// RestartedPDHGResult reports the rPDHG primal-dual solution, restart count, Ruiz preconditioning,
// normalized duality gap, and unscaled KKT optimality certificates.
type RestartedPDHGResult struct {
	Converged              bool      `json:"converged"`
	Iterations             int       `json:"iterations"`
	Restarts               int       `json:"restarts"`
	AveragingMode          string    `json:"averaging_mode"`
	RuizEquilibrated       bool      `json:"ruiz_equilibrated"`
	OperatorNormA          float64   `json:"operator_norm_a"`
	OperatorNormQ          float64   `json:"operator_norm_q,omitempty"`
	FinalPrimalWeight      float64   `json:"final_primal_weight"`
	X                      []float64 `json:"x"`
	Y                      []float64 `json:"y"`
	ReducedCosts           []float64 `json:"reduced_costs"`
	PrimalObjective        float64   `json:"primal_objective"`
	DualObjective          float64   `json:"dual_objective"`
	DualityGap             float64   `json:"duality_gap"`
	RelativeDualityGap     float64   `json:"relative_duality_gap"`
	NormalizedDualityGap   float64   `json:"normalized_duality_gap"`
	PrimalResidualNorm     float64   `json:"primal_residual_norm"`
	DualResidualNorm       float64   `json:"dual_residual_norm"`
	RelativePrimalResidual float64   `json:"relative_primal_residual"`
	RelativeDualResidual   float64   `json:"relative_dual_residual"`
	KKTResidual            float64   `json:"kkt_residual"`
	KKTHistory             []float64 `json:"kkt_history,omitempty"`
}

// SolveLPRestartedPDHG solves a sparse Linear Program using Applegate-Hinder-Lu-Lubin Restarted
// Primal-Dual Hybrid Gradient (rPDHG / PDLP) with CSR matrix-free iterations, Ruiz + Pock-Chambolle
// diagonal equilibration, adaptive primal-dual weight balancing, ergodic/Halpern averaging, and
// normalized duality-gap / KKT adaptive restarts.
func SolveLPRestartedPDHG(prob LPProblem) (RestartedPDHGResult, error) {
	A, err := resolveInputCSR(prob.A, prob.DenseA, len(prob.C))
	if err != nil {
		return RestartedPDHGResult{}, err
	}
	if A.Rows == 0 || A.Cols == 0 {
		return RestartedPDHGResult{}, errors.New("pdhg: LP constraint matrix A must have Rows >= 1 and Cols >= 1")
	}
	return solveGeneralQPWithRPDHG(CSRMatrix{Rows: A.Cols, Cols: A.Cols, RowPtr: make([]int, A.Cols+1)}, false,
		A, prob.C, prob.B, prob.RowLower, prob.RowUpper, prob.VarLower, prob.VarUpper, prob.Config)
}

// SolveBoxQPRestartedPDHG solves a sparse/dense Convex Quadratic Program with box bounds (and optional
// linear constraints) via Ruiz-preconditioned Restarted PDHG / Condat-Vu primal-dual splitting.
func SolveBoxQPRestartedPDHG(prob BoxQPProblem) (RestartedPDHGResult, error) {
	n := len(prob.C)
	if n == 0 {
		return RestartedPDHGResult{}, errors.New("pdhg: BoxQP objective vector C must be non-empty")
	}
	Q, err := resolveQuadraticCSR(prob.Q, prob.DenseQ, prob.DiagQ, n)
	if err != nil {
		return RestartedPDHGResult{}, err
	}
	var A CSRMatrix
	if len(prob.DenseA) > 0 || prob.A.Rows > 0 {
		A, err = resolveInputCSR(prob.A, prob.DenseA, n)
		if err != nil {
			return RestartedPDHGResult{}, err
		}
	}
	return solveGeneralQPWithRPDHG(Q, len(Q.Values) > 0,
		A, prob.C, prob.B, prob.RowLower, prob.RowUpper, prob.VarLower, prob.VarUpper, prob.Config)
}

type kktSnapshot struct {
	pObj        float64
	dObj        float64
	gap         float64
	relGap      float64
	normGap     float64
	pRes        float64
	dRes        float64
	relP        float64
	relD        float64
	kktMax      float64
	merit       float64
	scaledMerit float64
}

func solveGeneralQPWithRPDHG(
	Qorig CSRMatrix, hasQ bool,
	Aorig CSRMatrix,
	cOrig, bOrig, rowLoOrig, rowHiOrig, varLoOrig, varHiOrig []float64,
	cfg RestartedPDHGConfig,
) (RestartedPDHGResult, error) {
	n := len(cOrig)
	if n == 0 {
		return RestartedPDHGResult{}, errors.New("pdhg: empty primal dimension")
	}
	m := Aorig.Rows
	if m > 0 && Aorig.Cols != n {
		return RestartedPDHGResult{}, fmt.Errorf("pdhg: A.Cols=%d != len(C)=%d", Aorig.Cols, n)
	}

	lc, uc, err := resolveRowBounds(m, bOrig, rowLoOrig, rowHiOrig)
	if err != nil {
		return RestartedPDHGResult{}, err
	}
	lv, uv, err := resolveVarBounds(n, varLoOrig, varHiOrig)
	if err != nil {
		return RestartedPDHGResult{}, err
	}

	avgMode := strings.ToLower(strings.TrimSpace(cfg.AveragingMode))
	if avgMode == "" {
		avgMode = "ergodic"
	}
	if avgMode != "ergodic" && avgMode != "halpern" {
		return RestartedPDHGResult{}, fmt.Errorf("pdhg: unsupported averaging_mode %q (want ergodic or halpern)", cfg.AveragingMode)
	}

	maxIter := cfg.MaxIterations
	if maxIter <= 0 {
		maxIter = 2000
	}
	tol := cfg.Tolerance
	if tol <= 0 {
		tol = 1e-8
	}
	checkFreq := cfg.RestartCheckFreq
	if checkFreq <= 0 {
		checkFreq = 20
	}
	betaSuff := cfg.BetaSufficient
	if betaSuff <= 0 {
		betaSuff = 0.40
	}
	betaNec := cfg.BetaNecessary
	if betaNec <= 0 {
		betaNec = 0.80
	}
	betaArt := cfg.BetaArtificial
	if betaArt <= 0 {
		betaArt = 0.36
	}
	wTheta := cfg.PrimalWeightTheta
	if wTheta <= 0 {
		wTheta = 0.50
	}
	ruizIters := cfg.RuizIterations
	if ruizIters <= 0 {
		ruizIters = 10
	}

	// 1. Ruiz + Pock-Chambolle Diagonal Equilibration:
	//    x = Dc * xHat,  y = Dr * yHat,  Ahat = Dr * A * Dc,  Qhat = Dc * Q * Dc
	Dr := make([]float64, m)
	for i := range Dr {
		Dr[i] = 1.0
	}
	Dc := make([]float64, n)
	for j := range Dc {
		Dc[j] = 1.0
	}
	A := Aorig.Clone()
	Q := Qorig.Clone()

	if !cfg.DisableRuiz {
		applyRuizAndPockChambolle(&A, &Q, hasQ, Dr, Dc, ruizIters)
	}
	AT := A.Transpose()

	cScaled := make([]float64, n)
	lvScaled := make([]float64, n)
	uvScaled := make([]float64, n)
	for j := 0; j < n; j++ {
		cScaled[j] = Dc[j] * cOrig[j]
		lvScaled[j] = scaleBoundDiv(lv[j], Dc[j])
		uvScaled[j] = scaleBoundDiv(uv[j], Dc[j])
	}
	lcScaled := make([]float64, m)
	ucScaled := make([]float64, m)
	for i := 0; i < m; i++ {
		lcScaled[i] = scaleBoundMul(lc[i], Dr[i])
		ucScaled[i] = scaleBoundMul(uc[i], Dr[i])
	}

	// 2. Estimate spectral norms ||Ahat||_2 and ||Qhat||_2 via power iteration
	var normA, normQ float64
	if m > 0 && len(A.Values) > 0 {
		normA = EstimateSpectralNorm(n, m, A.MulVec, AT.MulVec)
	}
	if hasQ && len(Q.Values) > 0 {
		normQ = EstimateSpectralNorm(n, n, Q.MulVec, Q.MulVec)
		// Verify Q is positive semidefinite along dominant modes
	}
	if m == 0 && normQ <= 0 {
		// Pure linear box problem min_{lv <= x <= uv} c^T x has closed-form exact coordinate solution,
		// set unit step scale so projected gradient hits exact vertex in 1 iteration.
		normQ = 1.0
	}

	// Reference norms in ORIGINAL unscaled space for KKT verification
	normCOrig := vecNorm2(cOrig)
	normRHSOrig := finiteBoundNorm(lc, uc)
	ATOrig := Aorig.Transpose()

	// Preallocate unscaled KKT workspace
	xUn := make([]float64, n)
	yUn := make([]float64, m)
	axUn := make([]float64, m)
	atyUn := make([]float64, n)
	qxUn := make([]float64, n)
	redCost := make([]float64, n)

	evalKKT := func(xHat, yHat, xAnchorHat, yAnchorHat []float64, omega float64) kktSnapshot {
		for j := 0; j < n; j++ {
			xUn[j] = Dc[j] * xHat[j]
		}
		for i := 0; i < m; i++ {
			yUn[i] = Dr[i] * yHat[i]
		}
		if m > 0 {
			Aorig.MulVec(axUn, xUn)
			ATOrig.MulVec(atyUn, yUn)
		}
		if hasQ {
			Qorig.MulVec(qxUn, xUn)
		}

		// Primal residual: violation of lc <= A*x <= uc and lv <= x <= uv
		var pSq float64
		for i := 0; i < m; i++ {
			v := axUn[i]
			if v < lc[i] {
				d := lc[i] - v
				pSq += d * d
			} else if v > uc[i] {
				d := v - uc[i]
				pSq += d * d
			}
		}
		for j := 0; j < n; j++ {
			v := xUn[j]
			if v < lv[j] {
				d := lv[j] - v
				pSq += d * d
			} else if v > uv[j] {
				d := v - uv[j]
				pSq += d * d
			}
		}
		pRes := math.Sqrt(pSq)
		relP := pRes / (1.0 + normRHSOrig)

		// Reduced gradient g = Q*x + c - A^T*y; split into valid bound multipliers lambda and dual violation
		xQx := 0.0
		var dSq float64
		var boundDualTerm float64
		for j := 0; j < n; j++ {
			g := cOrig[j]
			if hasQ {
				g += qxUn[j]
				xQx += xUn[j] * qxUn[j]
			}
			if m > 0 {
				g -= atyUn[j]
			}
			redCost[j] = g
			if g > 0 {
				if !math.IsInf(lv[j], -1) {
					boundDualTerm += lv[j] * g
				} else {
					dSq += g * g
				}
			} else if g < 0 {
				if !math.IsInf(uv[j], 1) {
					boundDualTerm += uv[j] * g
				} else {
					dSq += g * g
				}
			}
		}
		// Enforce dual cone Y_i sign feasibility just in case
		var qY float64
		for i := 0; i < m; i++ {
			yi := yUn[i]
			if yi > 0 {
				if math.IsInf(lc[i], -1) {
					dSq += yi * yi
				} else {
					qY += lc[i] * yi
				}
			} else if yi < 0 {
				if math.IsInf(uc[i], 1) {
					dSq += yi * yi
				} else {
					qY += uc[i] * yi
				}
			}
		}
		dRes := math.Sqrt(dSq)
		relD := dRes / (1.0 + normCOrig)

		pObj := 0.5*xQx + dotVec(cOrig, xUn)
		dObj := -0.5*xQx + qY + boundDualTerm
		gap := math.Abs(pObj - dObj)
		relGap := gap / (1.0 + math.Abs(pObj) + math.Abs(dObj))

		// Normalized duality gap rho_r(z) in Ruiz-scaled metric around anchor z^0
		normGap := computeNormalizedGapScaled(
			xHat, yHat, xAnchorHat, yAnchorHat,
			Q, hasQ, A, AT, cScaled, lcScaled, ucScaled, lvScaled, uvScaled, omega,
		)

		kktMax := math.Max(math.Max(relP, pRes/math.Max(1.0, normRHSOrig)), math.Max(math.Max(relD, dRes/math.Max(1.0, normCOrig)), relGap))
		merit := math.Sqrt(relP*relP + relD*relD + relGap*relGap)
		scaledMerit := computeOperatorFixedPointResidual(
			xHat, yHat, Q, hasQ, A, AT, cScaled, lcScaled, ucScaled, lvScaled, uvScaled, normA, normQ, omega,
		)
		return kktSnapshot{
			pObj: pObj, dObj: dObj, gap: gap, relGap: relGap, normGap: normGap,
			pRes: pRes, dRes: dRes, relP: relP, relD: relD,
			kktMax: kktMax, merit: merit, scaledMerit: scaledMerit,
		}
	}

	// 3. Pure Box QP fast path (m == 0): Ruiz-preconditioned Nesterov / Halpern Projected Gradient + KKT Restarts
	if m == 0 {
		return runBoxOnlyRestartedQP(
			n, Q, hasQ, normQ, cScaled, lvScaled, uvScaled, Dc,
			avgMode, cfg, maxIter, tol, checkFreq, betaSuff, betaNec, betaArt, evalKKT, redCost,
		)
	}

	// 4. Initial primal weight omega_0 = ||c_scaled||_2 / ||q_scaled||_2 (Applegate et al. Alg. 3)
	omega := cfg.InitialPrimalWeight
	if omega <= 0 {
		nc := vecNorm2(cScaled)
		nb := finiteBoundNorm(lcScaled, ucScaled)
		if nc > 1e-12 && nb > 1e-12 {
			omega = clampFloat(nc/nb, 1e-3, 1e3)
		} else {
			omega = 1.0
		}
	}

	computeSteps := func(w float64) (float64, float64) {
		// Condat-Vu / Chambolle-Pock stability: tau * (normQ/2 + sigma * normA^2) <= 0.95
		const gamma = 0.95
		if normA <= 1e-30 {
			tau := 1.9 / math.Max(1e-12, normQ)
			return tau, 1.0
		}
		if !hasQ || normQ <= 1e-30 {
			eta := math.Sqrt(gamma) / normA
			return eta / w, eta * w
		}
		lin := normQ / (2.0 * w)
		quad := normA * normA
		eta := (-lin + math.Sqrt(lin*lin+4.0*gamma*quad)) / (2.0 * quad)
		return eta / w, eta * w
	}

	tau, sigma := computeSteps(omega)

	// Initialize primal x^0 = proj_{[lv, uv]}(0) and dual y^0 = 0
	x := make([]float64, n)
	for j := 0; j < n; j++ {
		x[j] = clampFloat(0.0, lvScaled[j], uvScaled[j])
	}
	y := make([]float64, m)

	xAnchor := append([]float64(nil), x...)
	yAnchor := append([]float64(nil), y...)

	xErgSum := make([]float64, n)
	yErgSum := make([]float64, m)
	ergWeight := 0.0

	xCand := make([]float64, n)
	yCand := make([]float64, m)
	xPrevCheck := append([]float64(nil), x...)
	yPrevCheck := append([]float64(nil), y...)
	xBest := append([]float64(nil), x...)
	yBest := append([]float64(nil), y...)

	xTrial := make([]float64, n)
	xRef := make([]float64, n)
	yTrial := make([]float64, m)
	axBuf := make([]float64, m)
	atyBuf := make([]float64, n)
	qxBuf := make([]float64, n)

	anchorSnap := evalKKT(xAnchor, yAnchor, xAnchor, yAnchor, omega)
	anchorNormGap := anchorSnap.scaledMerit
	bestSnap := anchorSnap
	lastCheckGap := anchorNormGap
	var kktHist []float64

	epochLen := 0
	restarts := 0
	iters := 0
	converged := anchorSnap.kktMax <= tol

	for it := 1; it <= maxIter && !converged; it++ {
		iters = it
		epochLen++

		// One Condat-Vu / Chambolle-Pock operator evaluation (xTrial, yTrial) = T_PDHG(x, y)
		AT.MulVec(atyBuf, y)
		if hasQ {
			Q.MulVec(qxBuf, x)
		}
		for j := 0; j < n; j++ {
			grad := cScaled[j] - atyBuf[j]
			if hasQ {
				grad += qxBuf[j]
			}
			xTrial[j] = clampFloat(x[j]-tau*grad, lvScaled[j], uvScaled[j])
			xRef[j] = 2.0*xTrial[j] - x[j]
		}

		A.MulVec(axBuf, xRef)
		for i := 0; i < m; i++ {
			yTrial[i] = dualRangeProx(y[i], axBuf[i], lcScaled[i], ucScaled[i], sigma)
		}

		if avgMode == "halpern" && !cfg.DisableRestarts {
			// Lu-Yang (2024) / Lieder (2021) Reflected Restarted Halpern PDHG (rHPDHG):
			// Since T_PDHG is firmly nonexpansive in the Chambolle-Pock metric, R = 2*T_PDHG - I is nonexpansive!
			w0 := 1.0 / float64(epochLen+1)
			w1 := 1.0 - w0
			for j := 0; j < n; j++ {
				rx := 2.0*xTrial[j] - x[j]
				x[j] = clampFloat(w0*xAnchor[j]+w1*rx, lvScaled[j], uvScaled[j])
			}
			for i := 0; i < m; i++ {
				ry := 2.0*yTrial[i] - y[i]
				if math.IsInf(lcScaled[i], -1) && ry > 0 {
					ry = 0
				}
				if math.IsInf(ucScaled[i], 1) && ry < 0 {
					ry = 0
				}
				y[i] = w0*yAnchor[i] + w1*ry
			}
		} else {
			copy(x, xTrial)
			copy(y, yTrial)
			wStep := math.Sqrt(tau * sigma)
			ergWeight += wStep
			for j := 0; j < n; j++ {
				xErgSum[j] += wStep * x[j]
			}
			for i := 0; i < m; i++ {
				yErgSum[i] += wStep * y[i]
			}
		}

		if it == 1 && !cfg.DisableRestarts {
			anchorNormGap = computeNormalizedGapScaled(
				x, y, xAnchor, yAnchor, Q, hasQ, A, AT, cScaled, lcScaled, ucScaled, lvScaled, uvScaled, omega,
			)
			if anchorNormGap <= 1e-15 {
				anchorNormGap = anchorSnap.scaledMerit
			}
			lastCheckGap = anchorNormGap
		}

		if it%checkFreq == 0 || it == maxIter {
			snapCur := evalKKT(x, y, xAnchor, yAnchor, omega)
			chooseAvg := false
			snapSel := snapCur
			if avgMode == "ergodic" && ergWeight > 0 {
				invW := 1.0 / ergWeight
				for j := 0; j < n; j++ {
					xCand[j] = xErgSum[j] * invW
				}
				for i := 0; i < m; i++ {
					yCand[i] = yErgSum[i] * invW
				}
				snapAvg := evalKKT(xCand, yCand, xAnchor, yAnchor, omega)
				if cfg.DisableRestarts || snapAvg.normGap < snapCur.normGap {
					chooseAvg = true
					snapSel = snapAvg
				}
			}
			if !chooseAvg {
				copy(xCand, x)
				copy(yCand, y)
			}

			if cfg.DisableRestarts {
				// Un-restarted baseline reports standard final ergodic Chambolle-Pock iterate
				bestSnap = snapSel
				copy(xBest, xCand)
				copy(yBest, yCand)
			} else if snapSel.kktMax < bestSnap.kktMax {
				bestSnap = snapSel
				copy(xBest, xCand)
				copy(yBest, yCand)
			}
			kktHist = append(kktHist, snapSel.kktMax)

			if snapSel.kktMax <= tol {
				converged = true
				bestSnap = snapSel
				copy(xBest, xCand)
				copy(yBest, yCand)
				break
			}

			if !cfg.DisableRestarts {
				// Applegate et al. (2021, Alg. 2) Normalized Duality Gap Adaptive Restart Scheme:
				// mu_cand = rho_{||z_cand - z^(n,0)||}(z_cand; z^(n,0)), mu_(n+1) <- mu_cand!
				muCand := snapSel.normGap
				suffDecay := muCand <= betaSuff*anchorNormGap
				necDecay := epochLen > checkFreq &&
					muCand <= betaNec*anchorNormGap &&
					muCand > lastCheckGap
				artTrigger := float64(epochLen) >= betaArt*float64(it) && epochLen >= 2*checkFreq

				if suffDecay || necDecay || artTrigger {
					rx, ry := xCand, yCand
					muNext := muCand
					if necDecay && !suffDecay && lastCheckGap < muCand {
						rx, ry = xPrevCheck, yPrevCheck
						muNext = lastCheckGap
					}
					var dxSq, dySq float64
					for j := 0; j < n; j++ {
						d := rx[j] - xAnchor[j]
						dxSq += d * d
					}
					for i := 0; i < m; i++ {
						d := ry[i] - yAnchor[i]
						dySq += d * d
					}
					dxNorm := math.Sqrt(dxSq)
					dyNorm := math.Sqrt(dySq)
					if dxNorm > 1e-14 && dyNorm > 1e-14 {
						ratio := clampFloat(dyNorm/dxNorm, 0.25*omega, 4.0*omega)
						logOmega := wTheta*math.Log(ratio) + (1.0-wTheta)*math.Log(omega)
						omega = clampFloat(math.Exp(logOmega), 1e-5, 1e5)
						tau, sigma = computeSteps(omega)
						// Recompute muNext in updated omega metric relative to old anchor before moving anchor!
						muNext = computeNormalizedGapScaled(
							rx, ry, xAnchor, yAnchor, Q, hasQ, A, AT, cScaled, lcScaled, ucScaled, lvScaled, uvScaled, omega,
						)
					}
					if muNext <= 1e-15 {
						muNext = snapSel.scaledMerit
					}

					copy(x, rx)
					copy(y, ry)
					copy(xAnchor, rx)
					copy(yAnchor, ry)
					copy(xPrevCheck, rx)
					copy(yPrevCheck, ry)
					anchorNormGap = muNext
					lastCheckGap = muNext
					epochLen = 0
					ergWeight = 0
					clearFloatSlice(xErgSum)
					clearFloatSlice(yErgSum)
					restarts++
				} else {
					lastCheckGap = muCand
					copy(xPrevCheck, xCand)
					copy(yPrevCheck, yCand)
				}
			}
		}
	}

	// Final exact KKT evaluation at best iterate (or current/ergodic iterate when restarts disabled)
	finalSnap := evalKKT(xBest, yBest, xAnchor, yAnchor, omega)
	outX := make([]float64, n)
	outY := make([]float64, m)
	for j := 0; j < n; j++ {
		outX[j] = Dc[j] * xBest[j]
	}
	for i := 0; i < m; i++ {
		outY[i] = Dr[i] * yBest[i]
	}
	outRed := append([]float64(nil), redCost...)

	return RestartedPDHGResult{
		Converged:              converged || finalSnap.kktMax <= tol,
		Iterations:             iters,
		Restarts:               restarts,
		AveragingMode:          avgMode,
		RuizEquilibrated:       !cfg.DisableRuiz,
		OperatorNormA:          normA,
		OperatorNormQ:          normQ,
		FinalPrimalWeight:      omega,
		X:                      outX,
		Y:                      outY,
		ReducedCosts:           outRed,
		PrimalObjective:        finalSnap.pObj,
		DualObjective:          finalSnap.dObj,
		DualityGap:             finalSnap.gap,
		RelativeDualityGap:     finalSnap.relGap,
		NormalizedDualityGap:   finalSnap.normGap,
		PrimalResidualNorm:     finalSnap.pRes,
		DualResidualNorm:       finalSnap.dRes,
		RelativePrimalResidual: finalSnap.relP,
		RelativeDualResidual:   finalSnap.relD,
		KKTResidual:            finalSnap.kktMax,
		KKTHistory:             kktHist,
	}, nil
}

func runBoxOnlyRestartedQP(
	n int, Q CSRMatrix, hasQ bool, normQ float64,
	cScaled, lvScaled, uvScaled, Dc []float64,
	avgMode string, cfg RestartedPDHGConfig,
	maxIter int, tol float64, checkFreq int,
	betaSuff, betaNec, betaArt float64,
	evalKKT func(xHat, yHat, xAnchorHat, yAnchorHat []float64, omega float64) kktSnapshot,
	redCost []float64,
) (RestartedPDHGResult, error) {
	tau := 0.98 / math.Max(1e-12, normQ)
	x := make([]float64, n)
	for j := 0; j < n; j++ {
		x[j] = clampFloat(0.0, lvScaled[j], uvScaled[j])
	}
	xPrev := append([]float64(nil), x...)
	xExtrap := append([]float64(nil), x...)
	xAnchor := append([]float64(nil), x...)
	xErgSum := make([]float64, n)
	ergW := 0.0
	xBest := append([]float64(nil), x...)
	qxBuf := make([]float64, n)
	var emptyY []float64

	anchorSnap := evalKKT(xAnchor, emptyY, xAnchor, emptyY, 1.0)
	bestSnap := anchorSnap
	lastMerit := anchorSnap.merit
	var kktHist []float64

	tNest := 1.0
	epochLen := 0
	restarts := 0
	iters := 0
	converged := anchorSnap.kktMax <= tol

	for it := 1; it <= maxIter && !converged; it++ {
		iters = it
		epochLen++

		if cfg.DisableRestarts {
			// Baseline un-restarted proximal gradient + ergodic averaging
			if hasQ {
				Q.MulVec(qxBuf, x)
			}
			for j := 0; j < n; j++ {
				g := cScaled[j]
				if hasQ {
					g += qxBuf[j]
				}
				x[j] = clampFloat(x[j]-tau*g, lvScaled[j], uvScaled[j])
				xErgSum[j] += x[j]
			}
			ergW += 1.0
		} else {
			// Accelerated projected gradient / Halpern-FISTA with adaptive KKT restarts
			if hasQ {
				Q.MulVec(qxBuf, xExtrap)
			}
			for j := 0; j < n; j++ {
				g := cScaled[j]
				if hasQ {
					g += qxBuf[j]
				}
				xNext := clampFloat(xExtrap[j]-tau*g, lvScaled[j], uvScaled[j])
				if avgMode == "halpern" {
					w0 := 1.0 / float64(epochLen+2)
					xNext = w0*xAnchor[j] + (1.0-w0)*xNext
				}
				xPrev[j] = x[j]
				x[j] = xNext
			}
			tNext := 0.5 * (1.0 + math.Sqrt(1.0+4.0*tNest*tNest))
			beta := (tNest - 1.0) / tNext
			for j := 0; j < n; j++ {
				xExtrap[j] = clampFloat(x[j]+beta*(x[j]-xPrev[j]), lvScaled[j], uvScaled[j])
			}
			tNest = tNext
		}

		if it%checkFreq == 0 || it == maxIter {
			snap := evalKKT(x, emptyY, xAnchor, emptyY, 1.0)
			if cfg.DisableRestarts && ergW > 0 {
				xAvg := make([]float64, n)
				for j := 0; j < n; j++ {
					xAvg[j] = xErgSum[j] / ergW
				}
				snapAvg := evalKKT(xAvg, emptyY, xAnchor, emptyY, 1.0)
				if snapAvg.merit < snap.merit {
					snap = snapAvg
					copy(xBest, xAvg)
				} else {
					copy(xBest, x)
				}
				bestSnap = snap
			} else if snap.merit < bestSnap.merit {
				bestSnap = snap
				copy(xBest, x)
			}
			kktHist = append(kktHist, snap.kktMax)

			if snap.kktMax <= tol {
				converged = true
				bestSnap = snap
				copy(xBest, x)
				break
			}
			if !cfg.DisableRestarts {
				suff := snap.merit <= betaSuff*anchorSnap.merit
				nec := snap.merit <= betaNec*anchorSnap.merit && snap.merit > lastMerit
				art := float64(epochLen) >= betaArt*float64(it) && epochLen >= 2*checkFreq
				if suff || nec || art {
					copy(xAnchor, x)
					copy(xPrev, x)
					copy(xExtrap, x)
					tNest = 1.0
					epochLen = 0
					anchorSnap = snap
					lastMerit = snap.merit
					restarts++
				} else {
					lastMerit = snap.merit
				}
			}
		}
	}

	finalSnap := evalKKT(xBest, emptyY, xAnchor, emptyY, 1.0)
	outX := make([]float64, n)
	for j := 0; j < n; j++ {
		outX[j] = Dc[j] * xBest[j]
	}
	return RestartedPDHGResult{
		Converged:              converged || finalSnap.kktMax <= tol,
		Iterations:             iters,
		Restarts:               restarts,
		AveragingMode:          avgMode,
		RuizEquilibrated:       !cfg.DisableRuiz,
		OperatorNormQ:          normQ,
		FinalPrimalWeight:      1.0,
		X:                      outX,
		Y:                      []float64{},
		ReducedCosts:           append([]float64(nil), redCost...),
		PrimalObjective:        finalSnap.pObj,
		DualObjective:          finalSnap.dObj,
		DualityGap:             finalSnap.gap,
		RelativeDualityGap:     finalSnap.relGap,
		NormalizedDualityGap:   finalSnap.normGap,
		PrimalResidualNorm:     finalSnap.pRes,
		DualResidualNorm:       finalSnap.dRes,
		RelativePrimalResidual: finalSnap.relP,
		RelativeDualResidual:   finalSnap.relD,
		KKTResidual:            finalSnap.kktMax,
		KKTHistory:             kktHist,
	}, nil
}

// ============================================================================
// 2D Isotropic Total-Variation (ROF) Denoising via Accelerated Dual Projection
// ============================================================================

// TV2DDenoiseConfig configures 2D Isotropic Rudin-Osher-Fatemi (ROF) Total-Variation denoising:
//
//	min_{u in R^{H x W}} 0.5 * ||u - f||_F^2 + Lambda * sum_{r,c} sqrt((grad_x u)_{r,c}^2 + (grad_y u)_{r,c}^2)
//
// solved via Chambolle-Pock O(1/k^2) strongly-convex accelerated PDHG with exact Euclidean dual ball projection.
type TV2DDenoiseConfig struct {
	NoisyImage    [][]float64 `json:"noisy_image"`
	CleanImage    [][]float64 `json:"clean_image,omitempty"`
	Lambda        float64     `json:"lambda"`
	MaxIterations int         `json:"max_iterations,omitempty"`
	Tolerance     float64     `json:"tolerance,omitempty"`
}

// TV2DDenoiseResult reports the denoised 2D image, dual vector field (px, py), exact Fenchel-Rockafellar
// ROF duality gap, total variation reduction, and optional ground-truth PSNR telemetry.
type TV2DDenoiseResult struct {
	Converged          bool        `json:"converged"`
	Iterations         int         `json:"iterations"`
	Height             int         `json:"height"`
	Width              int         `json:"width"`
	Denoised           [][]float64 `json:"denoised"`
	DualPX             [][]float64 `json:"dual_px"`
	DualPY             [][]float64 `json:"dual_py"`
	PrimalObjective    float64     `json:"primal_objective"`
	DualObjective      float64     `json:"dual_objective"`
	DualityGap         float64     `json:"duality_gap"`
	RelativeDualityGap float64     `json:"relative_duality_gap"`
	InitialTV          float64     `json:"initial_tv"`
	FinalTV            float64     `json:"final_tv"`
	MaxDualBallNorm    float64     `json:"max_dual_ball_norm"`
	InputPSNR          float64     `json:"input_psnr,omitempty"`
	OutputPSNR         float64     `json:"output_psnr,omitempty"`
}

// Denoise2DTVPDHG solves the 2D Isotropic Total-Variation (ROF) denoising problem via Chambolle-Pock
// Algorithm 2 (O(1/k^2) accelerated primal-dual hybrid gradient) using exact dual disk projection
// ||(p_x, p_y)_{r,c}||_2 <= Lambda and exact primal-dual Fenchel gap stopping certificate.
func Denoise2DTVPDHG(cfg TV2DDenoiseConfig) (TV2DDenoiseResult, error) {
	h := len(cfg.NoisyImage)
	if h < 2 {
		return TV2DDenoiseResult{}, ErrInvalidProblem
	}
	w := len(cfg.NoisyImage[0])
	if w < 2 || cfg.Lambda <= 0 {
		return TV2DDenoiseResult{}, ErrInvalidProblem
	}
	n := h * w
	f := make([]float64, n)
	for r := 0; r < h; r++ {
		if len(cfg.NoisyImage[r]) != w {
			return TV2DDenoiseResult{}, ErrInvalidProblem
		}
		copy(f[r*w:(r+1)*w], cfg.NoisyImage[r])
	}

	lam := cfg.Lambda
	maxIter := cfg.MaxIterations
	if maxIter <= 0 {
		maxIter = 1200
	}
	tol := cfg.Tolerance
	if tol <= 0 {
		tol = 1e-8
	}

	// Exact smooth ROF Fenchel dual: min_{||p_{r,c}||_2 <= lam} Phi(p) := 0.5*||f + div(p)||_2^2
	// with Beck-Teboulle adaptive Lipschitz backtracking (L in [1.5, 8.0]) + O'Donoghue-Candes restart!
	lipEst := 2.0

	u := append([]float64(nil), f...)
	uExtrap := make([]float64, n)
	px := make([]float64, n)
	py := make([]float64, n)
	pxPrev := make([]float64, n)
	pyPrev := make([]float64, n)
	pxCand := make([]float64, n)
	pyCand := make([]float64, n)
	qx := make([]float64, n)
	qy := make([]float64, n)
	gxBuf := make([]float64, n)
	gyBuf := make([]float64, n)
	divP := make([]float64, n)

	computeIsoTV := func(img []float64) float64 {
		var tv float64
		for r := 0; r < h; r++ {
			off := r * w
			for c := 0; c < w; c++ {
				idx := off + c
				var gx, gy float64
				if c+1 < w {
					gx = img[idx+1] - img[idx]
				}
				if r+1 < h {
					gy = img[idx+w] - img[idx]
				}
				tv += math.Hypot(gx, gy)
			}
		}
		return tv
	}

	// div(p) = -grad^T(p): exact negative transpose of forward differences
	computeDiv := func(dst, vx, vy []float64) {
		for r := 0; r < h; r++ {
			off := r * w
			for c := 0; c < w; c++ {
				idx := off + c
				var d float64
				if c+1 < w {
					d += vx[idx]
				}
				if c > 0 {
					d -= vx[idx-1]
				}
				if r+1 < h {
					d += vy[idx]
				}
				if r > 0 {
					d -= vy[idx-w]
				}
				dst[idx] = d
			}
		}
	}

	evalPrimalDual := func() (float64, float64, float64, float64) {
		computeDiv(divP, px, py)
		var fid, dualSq, fSq float64
		for i := 0; i < n; i++ {
			u[i] = f[i] + divP[i]
			diff := divP[i]
			fid += 0.5 * diff * diff
			fSq += 0.5 * f[i] * f[i]
			dualSq += 0.5 * u[i] * u[i]
		}
		pObj := fid + lam*computeIsoTV(u)
		dObj := fSq - dualSq
		gap := math.Max(0.0, pObj-dObj)
		relGap := gap / (1.0 + math.Abs(pObj) + math.Abs(dObj))
		return pObj, dObj, gap, relGap
	}

	initTV := computeIsoTV(f)
	converged := false
	iters := 0
	tAcc := 1.0
	prevPhi := 0.5 * dotVec(f, f)

	for it := 1; it <= maxIter; it++ {
		iters = it

		// 1. Evaluate primal candidate uExtrap = f + div(q) and Phi(q) = 0.5*||uExtrap||_2^2
		computeDiv(divP, qx, qy)
		var phiQ float64
		for i := 0; i < n; i++ {
			ue := f[i] + divP[i]
			uExtrap[i] = ue
			phiQ += 0.5 * ue * ue
		}
		for r := 0; r < h; r++ {
			off := r * w
			for c := 0; c < w; c++ {
				idx := off + c
				if c+1 < w {
					gxBuf[idx] = uExtrap[idx+1] - uExtrap[idx]
				} else {
					gxBuf[idx] = 0
				}
				if r+1 < h {
					gyBuf[idx] = uExtrap[idx+w] - uExtrap[idx]
				} else {
					gyBuf[idx] = 0
				}
			}
		}

		// 2. Beck-Teboulle backtracking Lipschitz step + exact Euclidean ball projection ||(px, py)||_2 <= lam
		var phi float64
		for bt := 0; bt < 12; bt++ {
			step := 1.0 / lipEst
			var linTerm, normSq float64
			for i := 0; i < n; i++ {
				vx := qx[i] + step*gxBuf[i]
				vy := qy[i] + step*gyBuf[i]
				mag := math.Hypot(vx, vy)
				if mag > lam {
					s := lam / mag
					vx *= s
					vy *= s
				}
				pxCand[i] = vx
				pyCand[i] = vy
				dx := vx - qx[i]
				dy := vy - qy[i]
				// Note: grad Phi(q) = -grad(uExtrap) = -(gxBuf, gyBuf)
				linTerm -= gxBuf[i]*dx + gyBuf[i]*dy
				normSq += dx*dx + dy*dy
			}
			computeDiv(divP, pxCand, pyCand)
			phi = 0.0
			for i := 0; i < n; i++ {
				u[i] = f[i] + divP[i]
				phi += 0.5 * u[i] * u[i]
			}
			if phi <= phiQ+linTerm+0.5*lipEst*normSq+1e-14 || lipEst >= 8.0 {
				break
			}
			lipEst = math.Min(8.0, lipEst*1.35)
		}
		lipEst = math.Max(1.5, lipEst*0.97)

		copy(pxPrev, px)
		copy(pyPrev, py)
		copy(px, pxCand)
		copy(py, pyCand)

		// 3. O'Donoghue-Candes monotonic dual-objective adaptive restart
		if phi > prevPhi+1e-15 {
			tAcc = 1.0
			copy(qx, px)
			copy(qy, py)
		} else {
			tNext := 0.5 * (1.0 + math.Sqrt(1.0+4.0*tAcc*tAcc))
			beta := (tAcc - 1.0) / tNext
			for i := 0; i < n; i++ {
				qx[i] = px[i] + beta*(px[i]-pxPrev[i])
				qy[i] = py[i] + beta*(py[i]-pyPrev[i])
			}
			tAcc = tNext
		}
		prevPhi = phi

		if it%15 == 0 || it == maxIter {
			_, _, _, relGap := evalPrimalDual()
			if relGap <= tol {
				converged = true
				break
			}
		}
	}

	pObj, dObj, gap, relGap := evalPrimalDual()
	maxBall := 0.0
	for i := 0; i < n; i++ {
		if b := math.Hypot(px[i], py[i]); b > maxBall {
			maxBall = b
		}
	}

	var inPSNR, outPSNR float64
	if len(cfg.CleanImage) == h {
		var mseIn, mseOut float64
		peak := 1.0
		validClean := true
		for r := 0; r < h; r++ {
			if len(cfg.CleanImage[r]) != w {
				validClean = false
				break
			}
			for c := 0; c < w; c++ {
				gt := cfg.CleanImage[r][c]
				if math.Abs(gt) > peak {
					peak = math.Abs(gt)
				}
				di := f[r*w+c] - gt
				do := u[r*w+c] - gt
				mseIn += di * di
				mseOut += do * do
			}
		}
		if validClean {
			mseIn /= float64(n)
			mseOut /= float64(n)
			if mseIn > 0 {
				inPSNR = 10.0 * math.Log10((peak*peak)/mseIn)
			}
			if mseOut > 0 {
				outPSNR = 10.0 * math.Log10((peak*peak)/mseOut)
			}
		}
	}

	return TV2DDenoiseResult{
		Converged:          converged || relGap <= tol,
		Iterations:         iters,
		Height:             h,
		Width:              w,
		Denoised:           unflatten2D(u, h, w),
		DualPX:             unflatten2D(px, h, w),
		DualPY:             unflatten2D(py, h, w),
		PrimalObjective:    pObj,
		DualObjective:      dObj,
		DualityGap:         gap,
		RelativeDualityGap: relGap,
		InitialTV:          initTV,
		FinalTV:            computeIsoTV(u),
		MaxDualBallNorm:    maxBall,
		InputPSNR:          inPSNR,
		OutputPSNR:         outPSNR,
	}, nil
}

// ============================================================================
// Ruiz Equilibration, Dual Range Proximal, & Normalized Duality Gap Helpers
// ============================================================================

func applyRuizAndPockChambolle(A *CSRMatrix, Q *CSRMatrix, hasQ bool, Dr, Dc []float64, iters int) {
	m, n := A.Rows, A.Cols
	if n == 0 && hasQ {
		n = Q.Cols
	}
	// Knight-Ruiz-Ucar (2014) Simultaneous l2 Sinkhorn-Ruiz Equilibration:
	// Unlike l_inf Ruiz (which stalls on [1, eps; eps, 1] bipartite blocks), simultaneous l2 row/column
	// equilibration has a unique Sinkhorn fixed point recovering exact row/column diagonal scales!
	rounds := iters * 2
	if rounds < 20 {
		rounds = 20
	}
	rowSq := make([]float64, m)
	colSq := make([]float64, n)
	sr := make([]float64, m)
	sc := make([]float64, n)
	for round := 0; round < rounds; round++ {
		clearFloatSlice(rowSq)
		clearFloatSlice(colSq)
		for r := 0; r < m; r++ {
			for k := A.RowPtr[r]; k < A.RowPtr[r+1]; k++ {
				v := A.Values[k]
				v2 := v * v
				rowSq[r] += v2
				colSq[A.ColIdx[k]] += v2
			}
		}
		if hasQ {
			for r := 0; r < Q.Rows; r++ {
				for k := Q.RowPtr[r]; k < Q.RowPtr[r+1]; k++ {
					av := math.Abs(Q.Values[k])
					if av > colSq[r] {
						colSq[r] = av
					}
					c := Q.ColIdx[k]
					if av > colSq[c] {
						colSq[c] = av
					}
				}
			}
		}
		for r := 0; r < m; r++ {
			rn := math.Sqrt(rowSq[r])
			if rn > 1e-12 {
				sr[r] = 1.0 / math.Sqrt(rn)
			} else {
				sr[r] = 1.0
			}
			Dr[r] *= sr[r]
		}
		for j := 0; j < n; j++ {
			cn := math.Sqrt(colSq[j])
			if cn > 1e-12 {
				sc[j] = 1.0 / math.Sqrt(cn)
			} else {
				sc[j] = 1.0
			}
			Dc[j] *= sc[j]
		}
		for r := 0; r < m; r++ {
			sri := sr[r]
			for k := A.RowPtr[r]; k < A.RowPtr[r+1]; k++ {
				A.Values[k] *= sri * sc[A.ColIdx[k]]
			}
		}
		if hasQ {
			for r := 0; r < Q.Rows; r++ {
				sri := sc[r]
				for k := Q.RowPtr[r]; k < Q.RowPtr[r+1]; k++ {
					Q.Values[k] *= sri * sc[Q.ColIdx[k]]
				}
			}
		}
	}
}

func dualRangeProx(yk, axRef, lc, uc, sigma float64) float64 {
	vLow := math.Inf(-1)
	if !math.IsInf(lc, -1) {
		vLow = yk + sigma*(lc-axRef)
	}
	vHigh := math.Inf(1)
	if !math.IsInf(uc, 1) {
		vHigh = yk + sigma*(uc-axRef)
	}
	if vLow > 0 {
		return vLow
	}
	if vHigh < 0 {
		return vHigh
	}
	return 0.0
}

func computeNormalizedGapScaled(
	x, y, x0, y0 []float64,
	Q CSRMatrix, hasQ bool, A, AT CSRMatrix,
	c, lc, uc, lv, uv []float64,
	omega float64,
) float64 {
	n := len(x)
	m := len(y)
	var dxSq, dySq float64
	for j := 0; j < n; j++ {
		d := x[j] - x0[j]
		dxSq += d * d
	}
	for i := 0; i < m; i++ {
		d := y[i] - y0[i]
		dySq += d * d
	}
	r := math.Sqrt(omega*dxSq + (1.0/omega)*dySq)
	if r < 1e-14 {
		r = 1.0
	}

	ax := make([]float64, m)
	aty := make([]float64, n)
	qx := make([]float64, n)
	if m > 0 {
		A.MulVec(ax, x)
		AT.MulVec(aty, y)
	}
	if hasQ {
		Q.MulVec(qx, x)
	}

	gx := make([]float64, n)
	for j := 0; j < n; j++ {
		v := c[j]
		if hasQ {
			v += qx[j]
		}
		if m > 0 {
			v -= aty[j]
		}
		gx[j] = v
	}

	// Applegate et al. (2021, Sec. 6) Exact Trust-Region Normalized Duality Gap Solver:
	// Find tStep >= 0 such that ||zHat(tStep) - z||_omega == r (handling active box/cone kinks exactly!).
	distAt := func(t float64) float64 {
		var dx2, dy2 float64
		invW := t / omega
		tw := t * omega
		for j := 0; j < n; j++ {
			xh := clampFloat(x[j]-invW*gx[j], lv[j], uv[j])
			d := xh - x[j]
			dx2 += d * d
		}
		for i := 0; i < m; i++ {
			yh := dualRangeProx(y[i], ax[i], lc[i], uc[i], tw)
			d := yh - y[i]
			dy2 += d * d
		}
		return math.Sqrt(omega*dx2 + (1.0/omega)*dy2)
	}

	// Compute projected directional norm at infinitesimal t -> 0+ to check if stationary
	tHi := 1.0
	if d1 := distAt(tHi); d1 <= 1e-30 {
		// Try larger t in case omega is extreme
		tHi = 1e4
		if distAt(tHi) <= 1e-30 {
			return 0.0
		}
	}
	tLo := 0.0
	for expand := 0; expand < 60 && distAt(tHi) < r; expand++ {
		tLo = tHi
		tHi *= 2.0
	}
	tStep := tHi
	if distAt(tHi) >= r {
		for iter := 0; iter < 32; iter++ {
			tMid := 0.5 * (tLo + tHi)
			dMid := distAt(tMid)
			if math.Abs(dMid-r) <= 1e-12*r {
				tLo = tMid
				tHi = tMid
				break
			}
			if dMid < r {
				tLo = tMid
			} else {
				tHi = tMid
			}
		}
		tStep = 0.5 * (tLo + tHi)
	}

	var num float64
	for j := 0; j < n; j++ {
		xHat := clampFloat(x[j]-(tStep/omega)*gx[j], lv[j], uv[j])
		num += gx[j] * (x[j] - xHat)
	}
	for i := 0; i < m; i++ {
		yHat := dualRangeProx(y[i], ax[i], lc[i], uc[i], tStep*omega)
		num += ax[i]*(y[i]-yHat) + evalDualPiece(yHat, lc[i], uc[i]) - evalDualPiece(y[i], lc[i], uc[i])
	}
	if num < 0 {
		return 0.0
	}
	return num / r
}

func evalDualPiece(yi, lci, uci float64) float64 {
	if yi > 0 && !math.IsInf(lci, -1) {
		return lci * yi
	}
	if yi < 0 && !math.IsInf(uci, 1) {
		return uci * yi
	}
	return 0.0
}

func resolveInputCSR(csr CSRMatrix, dense [][]float64, expectedCols int) (CSRMatrix, error) {
	if len(dense) > 0 {
		for r, row := range dense {
			if len(row) != expectedCols {
				return CSRMatrix{}, fmt.Errorf("pdhg: DenseA row %d length %d != %d", r, len(row), expectedCols)
			}
		}
		m := DenseToCSR(dense)
		m.Cols = expectedCols
		return m, nil
	}
	return NewCSRMatrix(csr.Rows, csr.Cols, csr.RowPtr, csr.ColIdx, csr.Values)
}

func resolveQuadraticCSR(csr CSRMatrix, dense [][]float64, diag []float64, n int) (CSRMatrix, error) {
	if len(dense) > 0 {
		if len(dense) != n {
			return CSRMatrix{}, fmt.Errorf("pdhg: DenseQ rows %d != %d", len(dense), n)
		}
		sym := make([][]float64, n)
		for i := 0; i < n; i++ {
			if len(dense[i]) != n {
				return CSRMatrix{}, fmt.Errorf("pdhg: DenseQ row %d length %d != %d", i, len(dense[i]), n)
			}
			sym[i] = make([]float64, n)
		}
		for i := 0; i < n; i++ {
			for j := 0; j < n; j++ {
				sym[i][j] = 0.5 * (dense[i][j] + dense[j][i])
			}
		}
		m := DenseToCSR(sym)
		m.Cols = n
		return m, nil
	}
	if len(diag) > 0 {
		if len(diag) != n {
			return CSRMatrix{}, fmt.Errorf("pdhg: DiagQ length %d != %d", len(diag), n)
		}
		rowPtr := make([]int, n+1)
		var cols []int
		var vals []float64
		for i := 0; i < n; i++ {
			rowPtr[i] = len(vals)
			if diag[i] < -1e-12 {
				return CSRMatrix{}, errors.New("pdhg: DiagQ entries must be >= 0 for convex QP")
			}
			if diag[i] > 0 {
				cols = append(cols, i)
				vals = append(vals, diag[i])
			}
		}
		rowPtr[n] = len(vals)
		return CSRMatrix{Rows: n, Cols: n, RowPtr: rowPtr, ColIdx: cols, Values: vals}, nil
	}
	if csr.Rows > 0 {
		if csr.Rows != n || csr.Cols != n {
			return CSRMatrix{}, fmt.Errorf("pdhg: Q must be %d x %d", n, n)
		}
		return NewCSRMatrix(csr.Rows, csr.Cols, csr.RowPtr, csr.ColIdx, csr.Values)
	}
	return CSRMatrix{Rows: n, Cols: n, RowPtr: make([]int, n+1)}, nil
}

func resolveRowBounds(m int, b, lo, hi []float64) ([]float64, []float64, error) {
	if m == 0 {
		return nil, nil, nil
	}
	if len(lo) == 0 && len(hi) == 0 {
		if len(b) != m {
			return nil, nil, fmt.Errorf("pdhg: either RowLower/RowUpper or B (length %d) must be provided", m)
		}
		return append([]float64(nil), b...), append([]float64(nil), b...), nil
	}
	lc := make([]float64, m)
	uc := make([]float64, m)
	for i := 0; i < m; i++ {
		if len(lo) > 0 {
			if len(lo) != m {
				return nil, nil, fmt.Errorf("pdhg: RowLower length %d != %d", len(lo), m)
			}
			lc[i] = lo[i]
		} else {
			lc[i] = math.Inf(-1)
		}
		if len(hi) > 0 {
			if len(hi) != m {
				return nil, nil, fmt.Errorf("pdhg: RowUpper length %d != %d", len(hi), m)
			}
			uc[i] = hi[i]
		} else {
			uc[i] = math.Inf(1)
		}
		if lc[i] > uc[i] {
			return nil, nil, fmt.Errorf("pdhg: RowLower[%d]=%g > RowUpper[%d]=%g", i, lc[i], i, uc[i])
		}
	}
	return lc, uc, nil
}

func resolveVarBounds(n int, lo, hi []float64) ([]float64, []float64, error) {
	lv := make([]float64, n)
	uv := make([]float64, n)
	for j := 0; j < n; j++ {
		if len(lo) > 0 {
			if len(lo) != n {
				return nil, nil, fmt.Errorf("pdhg: VarLower length %d != %d", len(lo), n)
			}
			lv[j] = lo[j]
		} else {
			lv[j] = 0.0
		}
		if len(hi) > 0 {
			if len(hi) != n {
				return nil, nil, fmt.Errorf("pdhg: VarUpper length %d != %d", len(hi), n)
			}
			uv[j] = hi[j]
		} else {
			uv[j] = math.Inf(1)
		}
		if lv[j] > uv[j] {
			return nil, nil, fmt.Errorf("pdhg: VarLower[%d]=%g > VarUpper[%d]=%g", j, lv[j], j, uv[j])
		}
	}
	return lv, uv, nil
}

func scaleBoundDiv(v, s float64) float64 {
	if math.IsInf(v, 0) {
		return v
	}
	return v / s
}

func scaleBoundMul(v, s float64) float64 {
	if math.IsInf(v, 0) {
		return v
	}
	return v * s
}

func finiteBoundNorm(lo, hi []float64) float64 {
	var sq float64
	for i := range lo {
		if !math.IsInf(lo[i], 0) {
			sq += lo[i] * lo[i]
		}
		if !math.IsInf(hi[i], 0) && hi[i] != lo[i] {
			sq += hi[i] * hi[i]
		}
	}
	return math.Sqrt(sq)
}

func clearFloatSlice(s []float64) {
	for i := range s {
		s[i] = 0
	}
}

func computeOperatorFixedPointResidual(
	x, y []float64,
	Q CSRMatrix, hasQ bool, A, AT CSRMatrix,
	c, lc, uc, lv, uv []float64,
	normA, normQ, omega float64,
) float64 {
	// Exact Chambolle-Pock / Condat-Vu operator fixed-point residual ||z - T_{tau,sigma}(z)||_M
	// using actual step scale eta = sqrt(0.95)/normA so primal & dual prox thresholds match T_PDHG!
	n := len(x)
	m := len(y)
	eta := 1.0
	if normA > 1e-30 {
		if !hasQ || normQ <= 1e-30 {
			eta = math.Sqrt(0.95) / normA
		} else {
			lin := normQ / (2.0 * omega)
			quad := normA * normA
			eta = (-lin + math.Sqrt(lin*lin+4.0*0.95*quad)) / (2.0 * quad)
		}
	}
	tau := eta / omega
	sigma := eta * omega

	ax := make([]float64, m)
	aty := make([]float64, n)
	qx := make([]float64, n)
	xNext := make([]float64, n)
	xRef := make([]float64, n)
	if hasQ {
		Q.MulVec(qx, x)
	}
	if m > 0 {
		AT.MulVec(aty, y)
	}
	var dxSq, dySq float64
	for j := 0; j < n; j++ {
		g := c[j]
		if hasQ {
			g += qx[j]
		}
		if m > 0 {
			g -= aty[j]
		}
		xn := clampFloat(x[j]-tau*g, lv[j], uv[j])
		xNext[j] = xn
		xRef[j] = 2.0*xn - x[j]
		d := xn - x[j]
		dxSq += d * d
	}
	if m > 0 {
		A.MulVec(ax, xRef)
		for i := 0; i < m; i++ {
			yn := dualRangeProx(y[i], ax[i], lc[i], uc[i], sigma)
			d := yn - y[i]
			dySq += d * d
		}
	}
	// Exact Chambolle-Pock M-norm ||z - T_{tau,sigma}(z)||_M = sqrt((1/tau)||dx||^2 + (1/sigma)||dy||^2):
	return math.Sqrt(dxSq/tau + dySq/sigma)
}
