package sdp

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

// SDPProblem configures a standard-form Primal-Dual Semidefinite Program:
//
//	Primal: min <C, X>   subject to   <A_i, X> = b_i (i = 0..m-1),   X >= 0 (PSD)
//	Dual:   max b^T y    subject to   sum_i y_i A_i + Z = C,         Z >= 0 (PSD)
//
// Constraints may be supplied either via (A, B) or via Constraints ([]Constraint).
// Supported search directions: "NT" (Nesterov-Todd, default), "HKM" (Helmberg-Kojima-Monteiro),
// and "AHO" (Alizadeh-Haeberly-Overton).
type SDPProblem struct {
	Dimension          int           `json:"dimension"`
	C                  [][]float64   `json:"c"`
	A                  [][][]float64 `json:"a,omitempty"`
	B                  []float64     `json:"b,omitempty"`
	Constraints        []Constraint  `json:"constraints,omitempty"`
	BlockSizes         []int         `json:"block_sizes,omitempty"`
	Direction          string        `json:"direction,omitempty"` // "NT" (default), "HKM", or "AHO"
	PredictorCorrector *bool         `json:"predictor_corrector,omitempty"`
	Tolerance          float64       `json:"tolerance,omitempty"`
	MaxIterations      int           `json:"max_iterations,omitempty"`
	InitScale          float64       `json:"init_scale,omitempty"`
}

// SDPSolution reports the primal-dual interior-point solution (X, y, Z) and KKT / PSD certificates.
type SDPSolution struct {
	Converged          bool        `json:"converged"`
	Direction          string      `json:"direction"`
	Iterations         int         `json:"iterations"`
	X                  [][]float64 `json:"x"`
	Y                  []float64   `json:"y"`
	Z                  [][]float64 `json:"z"`
	PrimalObjective    float64     `json:"primal_objective"`
	DualObjective      float64     `json:"dual_objective"`
	DualityGap         float64     `json:"duality_gap"`
	RelativeDualityGap float64     `json:"relative_duality_gap"`
	ComplementarityMu  float64     `json:"complementarity_mu"`
	PrimalResidualNorm float64     `json:"primal_residual_norm"`
	DualResidualNorm   float64     `json:"dual_residual_norm"`
	RelativePrimalRes  float64     `json:"relative_primal_res"`
	RelativeDualRes    float64     `json:"relative_dual_res"`
	MinEigenvalueX     float64     `json:"min_eigenvalue_x"`
	MinEigenvalueZ     float64     `json:"min_eigenvalue_z"`
	StrictlyPDVerified bool        `json:"strictly_pd_verified"`
	KKTVerified        bool        `json:"kkt_verified"`
}

type sdpBlockRange struct {
	off int
	sz  int
}

type sdpSymEntry struct {
	blk     int
	r       int
	c       int
	val     float64
	multVal float64 // val if r==c else 2*val (since symmetric matrices match upper & lower triangles)
}

// SolveSDPPrimalDual solves a standard-form Semidefinite Program using Mehrotra predictor-corrector
// primal-dual path-following interior-point Newton steps in the Nesterov-Todd ("NT"),
// Helmberg-Kojima-Monteiro ("HKM"), or Alizadeh-Haeberly-Overton ("AHO") symmetrized direction
// with exact Cholesky positive-definiteness line search keeping X > 0 and Z > 0 strictly PD.
func SolveSDPPrimalDual(prob SDPProblem) (SDPSolution, error) {
	n := prob.Dimension
	if n <= 0 && len(prob.C) > 0 {
		n = len(prob.C)
	}
	if n <= 0 {
		return SDPSolution{}, errors.New("sdp: Dimension must be >= 1")
	}

	var rawA [][][]float64
	var b []float64
	if len(prob.A) > 0 || len(prob.B) > 0 {
		if len(prob.A) != len(prob.B) {
			return SDPSolution{}, fmt.Errorf("sdp: len(A)=%d does not match len(B)=%d", len(prob.A), len(prob.B))
		}
		rawA = prob.A
		b = append([]float64(nil), prob.B...)
	} else if len(prob.Constraints) > 0 {
		rawA = make([][][]float64, len(prob.Constraints))
		b = make([]float64, len(prob.Constraints))
		for i, c := range prob.Constraints {
			rawA[i] = c.A
			b[i] = c.B
		}
	}
	m := len(rawA)
	if m == 0 {
		return SDPSolution{}, errors.New("sdp: at least 1 linear matrix equality constraint is required")
	}

	dir := strings.ToUpper(strings.TrimSpace(prob.Direction))
	if dir == "" {
		dir = "NT"
	}
	if dir != "NT" && dir != "HKM" && dir != "AHO" {
		return SDPSolution{}, fmt.Errorf("sdp: unsupported direction %q (want NT, HKM, or AHO)", prob.Direction)
	}

	usePC := true
	if prob.PredictorCorrector != nil {
		usePC = *prob.PredictorCorrector
	}

	tol := prob.Tolerance
	if tol <= 0 {
		tol = 1e-10
	}
	maxIters := prob.MaxIterations
	if maxIters <= 0 {
		maxIters = 100
	}

	Cfull, err := symmetrizeCheck(n, prob.C, "C")
	if err != nil {
		return SDPSolution{}, err
	}
	AsFull := make([][][]float64, m)
	for i := 0; i < m; i++ {
		Ai, err := symmetrizeCheck(n, rawA[i], fmt.Sprintf("A[%d]", i))
		if err != nil {
			return SDPSolution{}, err
		}
		AsFull[i] = Ai
	}

	blocks, err := resolveSDPBlocks(n, prob.BlockSizes, Cfull, AsFull)
	if err != nil {
		return SDPSolution{}, err
	}
	nb := len(blocks)

	Cblk := extractBlocks(Cfull, blocks)
	aEntries := make([][]sdpSymEntry, m)
	aTouchedBlocks := make([][]int, m)
	for i := 0; i < m; i++ {
		var ents []sdpSymEntry
		var touched []int
		for bi, br := range blocks {
			hasNZ := false
			for r := 0; r < br.sz; r++ {
				for c := r; c < br.sz; c++ {
					v := AsFull[i][br.off+r][br.off+c]
					if v != 0 {
						hasNZ = true
						mv := v
						if r != c {
							mv = 2.0 * v
						}
						ents = append(ents, sdpSymEntry{blk: bi, r: r, c: c, val: v, multVal: mv})
					}
				}
			}
			if hasNZ {
				touched = append(touched, bi)
			}
		}
		aEntries[i] = ents
		aTouchedBlocks[i] = touched
	}

	normC := matFrobNormBlocks(Cblk)
	normB := math.Sqrt(vecDot(b, b))
	initScale := prob.InitScale
	if initScale <= 0 {
		maxBi := 1.0
		for _, bi := range b {
			if math.Abs(bi) > maxBi {
				maxBi = math.Abs(bi)
			}
		}
		initScale = math.Max(2.0, math.Sqrt(maxBi*math.Max(1.0, normC)))
	}

	X := eyeBlocks(blocks, initScale)
	Z := eyeBlocks(blocks, initScale)
	y := make([]float64, m)

	strictPDAll := true
	converged := false
	iters := 0

	rp := make([]float64, m)
	Rd := zeroBlocks(blocks)

	for iter := 1; iter <= maxIters; iter++ {
		iters = iter

		// 1. Evaluate primal & dual residuals and complementarity gap
		rpSq := 0.0
		for i := 0; i < m; i++ {
			val := b[i] - sparseInnerBlocks(aEntries[i], X)
			rp[i] = val
			rpSq += val * val
		}
		rpNorm := math.Sqrt(rpSq)

		for bi, br := range blocks {
			for r := 0; r < br.sz; r++ {
				for c := 0; c < br.sz; c++ {
					Rd[bi][r][c] = Cblk[bi][r][c] - Z[bi][r][c]
				}
			}
		}
		for i := 0; i < m; i++ {
			yi := y[i]
			if yi == 0 {
				continue
			}
			for _, e := range aEntries[i] {
				Rd[e.blk][e.r][e.c] -= yi * e.val
				if e.r != e.c {
					Rd[e.blk][e.c][e.r] -= yi * e.val
				}
			}
		}
		rdNorm := matFrobNormBlocks(Rd)

		pObj := innerBlocks(Cblk, X)
		dObj := vecDot(b, y)
		gap := math.Abs(pObj - dObj)
		mu := innerBlocks(X, Z) / float64(n)

		relGap := gap / (1.0 + math.Abs(pObj) + math.Abs(dObj))
		relP := rpNorm / (1.0 + normB)
		relD := rdNorm / (1.0 + normC)
		relMu := (math.Abs(mu) * float64(n)) / (1.0 + math.Abs(pObj) + math.Abs(dObj))

		if relP <= tol && relD <= tol && math.Max(relGap, relMu) <= tol {
			converged = true
			break
		}

		// 2. Build block-wise scaling operators for NT / HKM / AHO
		ops, okScale := buildBlockScalingOps(dir, X, Z)
		if !okScale {
			break
		}

		// 3. Assemble m x m Schur complement matrix M_{ij} = <A_i, T(A_j)>
		// Only compute T_b(A_{j,b}) on blocks b touched by A_j!
		TAj := make([][][][]float64, m)
		for j := 0; j < m; j++ {
			TAj[j] = applySparseOpBlocks(ops, blocks, aEntries[j], aTouchedBlocks[j])
		}
		M := make([][]float64, m)
		for i := 0; i < m; i++ {
			M[i] = make([]float64, m)
		}
		if dir == "AHO" {
			// AHO Schur matrix can be slightly asymmetric away from the central path
			for i := 0; i < m; i++ {
				for j := 0; j < m; j++ {
					M[i][j] = sparseInnerTouched(aEntries[i], TAj[j])
				}
			}
		} else {
			for i := 0; i < m; i++ {
				for j := i; j < m; j++ {
					v := sparseInnerTouched(aEntries[i], TAj[j])
					M[i][j] = v
					M[j][i] = v
				}
			}
		}

		TRd := applyDenseOpBlocks(ops, Rd)
		Zinv := extractZinvBlocks(ops)

		sigma := 0.2
		Rcorr := zeroBlocks(blocks)
		hasCorr := false

		// 4. Mehrotra Affine-Scaling Predictor & Bilinear Second-Order Corrector
		if usePC {
			rhsAff := make([]float64, m)
			for i := 0; i < m; i++ {
				rhsAff[i] = b[i] + sparseInnerBlocks(aEntries[i], TRd)
			}
			dyAff, okAff := solveSchurSystem(dir, M, rhsAff)
			if okAff {
				dZAff := computeDZBlocks(blocks, Rd, aEntries, dyAff)
				TdZAff := applyDenseOpBlocks(ops, dZAff)
				dXAff := zeroBlocks(blocks)
				for bi, br := range blocks {
					for r := 0; r < br.sz; r++ {
						for c := 0; c < br.sz; c++ {
							dXAff[bi][r][c] = -X[bi][r][c] - TdZAff[bi][r][c]
						}
					}
				}
				apAff := maxStepBlocksCholesky(ops, X, dXAff, true, 1.0)
				adAff := maxStepBlocksCholesky(ops, Z, dZAff, false, 1.0)

				Xaff := addScaledBlocks(X, dXAff, apAff)
				Zaff := addScaledBlocks(Z, dZAff, adAff)
				muAff := innerBlocks(Xaff, Zaff) / float64(n)
				if mu > 0 && muAff > 0 {
					minStep := math.Min(apAff, adAff)
					exp := math.Max(1.0, 3.0*minStep*minStep)
					ratio := math.Min(1.0, muAff/mu)
					sigma = math.Pow(ratio, exp)
					if relP+relD > 1e-2 {
						sigma = math.Max(sigma, 0.15)
					}
					sigma = math.Max(1e-4, math.Min(0.9, sigma))
				}

				// Damp second-order corrector when far from feasibility so predictor-corrector never overshoots
				corrWeight := math.Min(1.0, apAff*adAff)
				if relP+relD > 1e-1 {
					corrWeight *= 0.25
				}
				if corrWeight > 1e-3 {
					Rcorr = computeCorrectorBlocks(dir, ops, dXAff, dZAff, corrWeight)
					hasCorr = true
				}
			}
		}

		// 5. Solve Centered Predictor-Corrector Schur System (with SDPT3 boundary safeguard)
		stepTau := math.Min(0.995, math.Max(0.95, 1.0-0.25*math.Sqrt(math.Max(0, mu))))
		buildStep := func(useCorr bool, sig float64) ([]float64, [][][]float64, [][][]float64, float64, float64, bool) {
			rhs := make([]float64, m)
			for i := 0; i < m; i++ {
				v := b[i] - sig*mu*sparseInnerBlocks(aEntries[i], Zinv) + sparseInnerBlocks(aEntries[i], TRd)
				if useCorr {
					v -= sparseInnerBlocks(aEntries[i], Rcorr)
				}
				rhs[i] = v
			}
			dyTry, okS := solveSchurSystem(dir, M, rhs)
			if !okS {
				return nil, nil, nil, 0, 0, false
			}
			dZTry := computeDZBlocks(blocks, Rd, aEntries, dyTry)
			TdZTry := applyDenseOpBlocks(ops, dZTry)
			dXTry := zeroBlocks(blocks)
			for bi, br := range blocks {
				for r := 0; r < br.sz; r++ {
					for c := 0; c < br.sz; c++ {
						val := sig*mu*Zinv[bi][r][c] - X[bi][r][c] - TdZTry[bi][r][c]
						if useCorr {
							val += Rcorr[bi][r][c]
						}
						dXTry[bi][r][c] = val
					}
				}
			}
			ap := maxStepBlocksCholesky(ops, X, dXTry, true, stepTau)
			ad := maxStepBlocksCholesky(ops, Z, dZTry, false, stepTau)
			return dyTry, dXTry, dZTry, ap, ad, true
		}

		dy, dX, dZ, alphaP, alphaD, okSolve := buildStep(hasCorr, sigma)
		if !okSolve {
			break
		}
		if hasCorr && math.Min(alphaP, alphaD) < 0.35 {
			// Near rank-deficient PSD boundary, check if pure first-order centered direction achieves larger step
			dyC, dXC, dZC, apC, adC, okC := buildStep(false, math.Max(sigma, 0.25))
			if okC && math.Min(apC, adC) > math.Min(alphaP, alphaD) {
				dy, dX, dZ, alphaP, alphaD = dyC, dXC, dZC, apC, adC
			}
		}

		// Safeguarded Cholesky line search ensuring X + alphaP*dX > 0 and Z + alphaD*dZ > 0 strictly!
		var Xnext, Znext [][][]float64
		pPD, dPD := false, false
		for bt := 0; bt < 20; bt++ {
			cand := addScaledBlocks(X, dX, alphaP)
			if blocksStrictlyPD(cand) {
				Xnext = cand
				pPD = true
				break
			}
			alphaP *= 0.7
		}
		for bt := 0; bt < 20; bt++ {
			cand := addScaledBlocks(Z, dZ, alphaD)
			if blocksStrictlyPD(cand) {
				Znext = cand
				dPD = true
				break
			}
			alphaD *= 0.7
		}
		if !pPD || !dPD {
			strictPDAll = false
			break
		}
		if alphaP < 1e-13 && alphaD < 1e-13 {
			break
		}

		X = Xnext
		Z = Znext
		for i := 0; i < m; i++ {
			y[i] += alphaD * dy[i]
		}
		_ = nb
	}

	// Reconstruct full dense symmetric matrices X and Z and evaluate independent KKT certificates
	Xfull := assembleBlocks(n, blocks, X)
	Zfull := assembleBlocks(n, blocks, Z)

	rpSq := 0.0
	for i := 0; i < m; i++ {
		diff := b[i] - sparseInnerBlocks(aEntries[i], X)
		rpSq += diff * diff
	}
	rpNorm := math.Sqrt(rpSq)

	for bi, br := range blocks {
		for r := 0; r < br.sz; r++ {
			for c := 0; c < br.sz; c++ {
				Rd[bi][r][c] = Cblk[bi][r][c] - Z[bi][r][c]
			}
		}
	}
	for i := 0; i < m; i++ {
		yi := y[i]
		if yi == 0 {
			continue
		}
		for _, e := range aEntries[i] {
			Rd[e.blk][e.r][e.c] -= yi * e.val
			if e.r != e.c {
				Rd[e.blk][e.c][e.r] -= yi * e.val
			}
		}
	}
	rdNorm := matFrobNormBlocks(Rd)

	pObj := innerBlocks(Cblk, X)
	dObj := vecDot(b, y)
	gap := math.Abs(pObj - dObj)
	relGap := gap / (1.0 + math.Abs(pObj) + math.Abs(dObj))
	relP := rpNorm / (1.0 + normB)
	relD := rdNorm / (1.0 + normC)
	mu := innerBlocks(X, Z) / float64(n)

	minEigX, minEigZ := math.Inf(1), math.Inf(1)
	for bi := range blocks {
		for _, ev := range jacobiEigenvalues(X[bi]) {
			if ev < minEigX {
				minEigX = ev
			}
		}
		for _, ev := range jacobiEigenvalues(Z[bi]) {
			if ev < minEigZ {
				minEigZ = ev
			}
		}
	}

	verTol := math.Max(1e-8, tol*50.0)
	kktOK := relP <= verTol && relD <= verTol && relGap <= verTol && minEigX >= -1e-9 && minEigZ >= -1e-9
	pdOK := strictPDAll && minEigX > 0 && minEigZ > 0

	return SDPSolution{
		Converged:          converged || kktOK,
		Direction:          dir,
		Iterations:         iters,
		X:                  Xfull,
		Y:                  y,
		Z:                  Zfull,
		PrimalObjective:    pObj,
		DualObjective:      dObj,
		DualityGap:         gap,
		RelativeDualityGap: relGap,
		ComplementarityMu:  mu,
		PrimalResidualNorm: rpNorm,
		DualResidualNorm:   rdNorm,
		RelativePrimalRes:  relP,
		RelativeDualRes:    relD,
		MinEigenvalueX:     minEigX,
		MinEigenvalueZ:     minEigZ,
		StrictlyPDVerified: pdOK,
		KKTVerified:        kktOK,
	}, nil
}

// ============================================================================
// Nearest PSD Correlation Matrix via Standard-Form Primal-Dual SDP
// ============================================================================

// CorrelationRepairRequest configures Nearest PSD Correlation Matrix optimization:
//
//	min_{X in S^n} ||W o (X - G)||_F^2   subject to   diag(X) = 1,  X >= MinEigenFloor * I.
type CorrelationRepairRequest struct {
	Matrix        [][]float64 `json:"matrix"`
	Weights       [][]float64 `json:"weights,omitempty"`
	MinEigenFloor float64     `json:"min_eigen_floor,omitempty"`
	Direction     string      `json:"direction,omitempty"` // "NT" (default), "HKM", or "AHO"
	Tolerance     float64     `json:"tolerance,omitempty"`
}

// CorrelationRepairResult reports the repaired PSD correlation matrix and optimality certificates.
type CorrelationRepairResult struct {
	RepairedMatrix      [][]float64 `json:"repaired_matrix"`
	FrobeniusDistance   float64     `json:"frobenius_distance"`
	WeightedDistance    float64     `json:"weighted_distance"`
	InputMinEigenvalue  float64     `json:"input_min_eigenvalue"`
	OutputMinEigenvalue float64     `json:"output_min_eigenvalue"`
	MaxUnitDiagDefect   float64     `json:"max_unit_diag_defect"`
	MaxSymmetryDefect   float64     `json:"max_symmetry_defect"`
	ValidCorrelation    bool        `json:"valid_correlation"`
	SDPSolution         SDPSolution `json:"sdp_solution"`
}

// RepairCorrelationMatrixSDP computes the nearest positive-semidefinite correlation matrix X
// to a potentially indefinite symmetric empirical matrix G in (optionally weighted) Frobenius norm
// by embedding each off-diagonal error u_{ij} = sqrt(2) W_{ij} (X_{ij} - G_{ij}) into a 2x2 Schur
// PSD block [t_k, u_k; u_k, 1] >= 0 and solving the exact primal-dual SDP to gap < 10^-9.
func RepairCorrelationMatrixSDP(req CorrelationRepairRequest) (CorrelationRepairResult, error) {
	n := len(req.Matrix)
	if n < 2 {
		return CorrelationRepairResult{}, errors.New("sdp: correlation matrix dimension must be >= 2")
	}
	G, err := symmetrizeCheck(n, req.Matrix, "Matrix")
	if err != nil {
		return CorrelationRepairResult{}, err
	}
	epsFloor := req.MinEigenFloor
	if epsFloor < 0 || epsFloor >= 1.0 {
		return CorrelationRepairResult{}, errors.New("sdp: MinEigenFloor must lie in [0, 1)")
	}

	W := make([][]float64, n)
	if len(req.Weights) > 0 {
		W, err = symmetrizeCheck(n, req.Weights, "Weights")
		if err != nil {
			return CorrelationRepairResult{}, err
		}
		for i := 0; i < n; i++ {
			for j := 0; j < n; j++ {
				if i != j && W[i][j] <= 0 {
					return CorrelationRepairResult{}, errors.New("sdp: off-diagonal Weights must be > 0")
				}
			}
		}
	} else {
		for i := 0; i < n; i++ {
			W[i] = make([]float64, n)
			for j := 0; j < n; j++ {
				W[i][j] = 1.0
			}
		}
	}

	inEigs := jacobiEigenvalues(G)
	inMinEig := inEigs[0]
	for _, ev := range inEigs {
		if ev < inMinEig {
			inMinEig = ev
		}
	}

	// Substitute Xtilde = X - epsFloor * I >= 0:
	//   Xtilde_{ii} = 1 - epsFloor,   Xtilde_{ij} = X_{ij} (i != j).
	// Off-diagonal pairs k = 0..d-1 (d = n(n-1)/2) each get a 2x2 Schur PSD block:
	//   S_k = [ t_k, u_k ; u_k, w_k ] >= 0,   w_k = 1,   u_k - sqrt(2)*W_{ij}*Xtilde_{ij} = -sqrt(2)*W_{ij}*G_{ij}
	// Objective: min sum_k t_k = sum_{i != j} W_{ij}^2 (X_{ij} - G_{ij})^2.
	d := n * (n - 1) / 2
	totalDim := n + 2*d
	blockSizes := make([]int, 1+d)
	blockSizes[0] = n
	for k := 0; k < d; k++ {
		blockSizes[1+k] = 2
	}

	C := makeZeroMat(totalDim)
	var cons []Constraint

	// 1. Diagonal constraints Xtilde_{ii} = 1 - epsFloor
	for i := 0; i < n; i++ {
		Ai := makeZeroMat(totalDim)
		Ai[i][i] = 1.0
		cons = append(cons, Constraint{A: Ai, B: 1.0 - epsFloor})
	}

	// 2. Off-diagonal Schur-complement blocks
	sqrt2 := math.Sqrt2
	pairIdx := 0
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			off := n + 2*pairIdx
			C[off][off] = 1.0 // minimize t_k

			// w_k = 1
			Aw := makeZeroMat(totalDim)
			Aw[off+1][off+1] = 1.0
			cons = append(cons, Constraint{A: Aw, B: 1.0})

			// u_k - sqrt(2)*W_{ij}*Xtilde_{ij} = -sqrt(2)*W_{ij}*G_{ij}
			// Note: S_k[0][1] + S_k[1][0] = 2*u_k => coeff 0.5; Xtilde[i][j] + Xtilde[j][i] = 2*X_{ij}
			alpha := sqrt2 * W[i][j]
			Au := makeZeroMat(totalDim)
			Au[off][off+1] = 0.5
			Au[off+1][off] = 0.5
			Au[i][j] = -0.5 * alpha
			Au[j][i] = -0.5 * alpha
			cons = append(cons, Constraint{A: Au, B: -alpha * G[i][j]})

			pairIdx++
		}
	}

	tol := req.Tolerance
	if tol <= 0 {
		tol = 1e-10
	}
	sol, err := SolveSDPPrimalDual(SDPProblem{
		Dimension:   totalDim,
		C:           C,
		Constraints: cons,
		BlockSizes:  blockSizes,
		Direction:   req.Direction,
		Tolerance:   tol,
	})
	if err != nil {
		return CorrelationRepairResult{}, err
	}

	Xrep := makeZeroMat(n)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			v := 0.5 * (sol.X[i][j] + sol.X[j][i])
			if i == j {
				v += epsFloor
			}
			Xrep[i][j] = v
		}
	}

	frobSq := 0.0
	wFrobSq := 0.0
	maxDiagDef := 0.0
	maxSymDef := 0.0
	boundsOK := true
	for i := 0; i < n; i++ {
		if dDef := math.Abs(Xrep[i][i] - 1.0); dDef > maxDiagDef {
			maxDiagDef = dDef
		}
		for j := 0; j < n; j++ {
			diff := Xrep[i][j] - G[i][j]
			if i == j {
				// Account for any non-unit input diagonal G_{ii} != 1 in full Frobenius distance ||X - G||_F
				frobSq += diff * diff
				wFrobSq += (W[i][j] * diff) * (W[i][j] * diff)
			} else {
				frobSq += diff * diff
				wFrobSq += (W[i][j] * diff) * (W[i][j] * diff)
				if math.Abs(Xrep[i][j]) > 1.0+1e-7 {
					boundsOK = false
				}
			}
			if sDef := math.Abs(Xrep[i][j] - Xrep[j][i]); sDef > maxSymDef {
				maxSymDef = sDef
			}
		}
	}

	outEigs := jacobiEigenvalues(Xrep)
	outMinEig := outEigs[0]
	for _, ev := range outEigs {
		if ev < outMinEig {
			outMinEig = ev
		}
	}

	valid := sol.Converged && outMinEig >= epsFloor-1e-8 && maxDiagDef <= 1e-7 && maxSymDef <= 1e-12 && boundsOK

	return CorrelationRepairResult{
		RepairedMatrix:      Xrep,
		FrobeniusDistance:   math.Sqrt(frobSq),
		WeightedDistance:    math.Sqrt(wFrobSq),
		InputMinEigenvalue:  inMinEig,
		OutputMinEigenvalue: outMinEig,
		MaxUnitDiagDefect:   maxDiagDef,
		MaxSymmetryDefect:   maxSymDef,
		ValidCorrelation:    valid,
		SDPSolution:         sol,
	}, nil
}

// ============================================================================
// Univariate & Bivariate Sum-of-Squares (SOS) Polynomial Non-Negativity Certificate
// ============================================================================

// PolynomialTerm represents c * x^ExponX * y^ExponY in a univariate (ExponY = 0) or bivariate polynomial.
type PolynomialTerm struct {
	ExponX int     `json:"expon_x"`
	ExponY int     `json:"expon_y,omitempty"`
	Coeff  float64 `json:"coeff"`
}

// MonomialExponent represents x^ExponX * y^ExponY in the monomial basis vector v(x, y).
type MonomialExponent struct {
	ExponX int `json:"expon_x"`
	ExponY int `json:"expon_y"`
}

// SOSPolynomialRequest configures a Sum-of-Squares (SOS) certificate p(x, y) = v(x, y)^T Q v(x, y), Q >= 0.
// Either UnivariateCoeffs ([c_0, c_1, ..., c_{2d}]) or Terms ([]PolynomialTerm) may be provided.
type SOSPolynomialRequest struct {
	NumVars          int              `json:"num_vars,omitempty"` // 1 or 2 (auto-detected if 0)
	UnivariateCoeffs []float64        `json:"univariate_coeffs,omitempty"`
	Terms            []PolynomialTerm `json:"terms,omitempty"`
	Direction        string           `json:"direction,omitempty"` // "NT" (default), "HKM", or "AHO"
	Tolerance        float64          `json:"tolerance,omitempty"`
}

// SOSCertificate reports the explicit PSD Gram matrix Q >= 0, monomial basis v(x, y),
// polynomial square factors q_r(x, y) satisfying p = sum_r q_r^2, and reconstruction defects.
type SOSCertificate struct {
	Certified         bool               `json:"certified"`
	NumVars           int                `json:"num_vars"`
	Degree            int                `json:"degree"`
	Basis             []MonomialExponent `json:"basis"`
	GramMatrix        [][]float64        `json:"gram_matrix"`
	SquareFactors     [][]float64        `json:"square_factors"`
	MinGramEigenvalue float64            `json:"min_gram_eigenvalue"`
	MaxCoeffDefect    float64            `json:"max_coeff_defect"`
	MinSampledValue   float64            `json:"min_sampled_value"`
	SDPSolution       SDPSolution        `json:"sdp_solution"`
}

// CertifyPolynomialSOS certifies polynomial non-negativity via Sum-of-Squares (SOS) Semidefinite
// Programming, extracting an explicit positive-semidefinite Gram matrix Q >= 0 and square decomposition
// factors so that p(x, y) = v(x, y)^T Q v(x, y) = sum_r (q_r^T v(x, y))^2 identically across all monomials.
func CertifyPolynomialSOS(req SOSPolynomialRequest) (SOSCertificate, error) {
	numVars := req.NumVars
	coeffMap := make(map[MonomialExponent]float64)

	if len(req.UnivariateCoeffs) > 0 && len(req.Terms) > 0 {
		return SOSCertificate{}, errors.New("sdp: specify either UnivariateCoeffs or Terms, not both")
	}
	if len(req.UnivariateCoeffs) == 0 && len(req.Terms) == 0 {
		return SOSCertificate{}, errors.New("sdp: polynomial coefficients or terms must be non-empty")
	}

	if len(req.UnivariateCoeffs) > 0 {
		if numVars == 0 {
			numVars = 1
		}
		if numVars != 1 {
			return SOSCertificate{}, errors.New("sdp: UnivariateCoeffs requires NumVars == 1")
		}
		for deg, c := range req.UnivariateCoeffs {
			if c != 0 {
				coeffMap[MonomialExponent{ExponX: deg, ExponY: 0}] += c
			}
		}
	} else {
		maxY := 0
		for _, t := range req.Terms {
			if t.ExponX < 0 || t.ExponY < 0 {
				return SOSCertificate{}, errors.New("sdp: negative monomial exponents are not allowed")
			}
			if t.ExponY > maxY {
				maxY = t.ExponY
			}
			if t.Coeff != 0 {
				coeffMap[MonomialExponent{ExponX: t.ExponX, ExponY: t.ExponY}] += t.Coeff
			}
		}
		if numVars == 0 {
			if maxY > 0 {
				numVars = 2
			} else {
				numVars = 1
			}
		}
		if numVars != 1 && numVars != 2 {
			return SOSCertificate{}, errors.New("sdp: NumVars must be 1 (univariate) or 2 (bivariate)")
		}
		if numVars == 1 && maxY > 0 {
			return SOSCertificate{}, errors.New("sdp: ExponY > 0 requires NumVars == 2")
		}
	}

	// Clean near-zero cancellations and inspect Newton-polytope degree bounds
	maxDeg := 0
	minDeg := math.MaxInt
	minX, maxX := math.MaxInt, 0
	minY, maxY := math.MaxInt, 0
	nonZeroCount := 0
	for k, v := range coeffMap {
		if math.Abs(v) == 0 {
			delete(coeffMap, k)
			continue
		}
		nonZeroCount++
		deg := k.ExponX + k.ExponY
		if deg > maxDeg {
			maxDeg = deg
		}
		if deg < minDeg {
			minDeg = deg
		}
		if k.ExponX < minX {
			minX = k.ExponX
		}
		if k.ExponX > maxX {
			maxX = k.ExponX
		}
		if k.ExponY < minY {
			minY = k.ExponY
		}
		if k.ExponY > maxY {
			maxY = k.ExponY
		}
	}

	// Identically zero polynomial is trivially SOS with Q = 0
	if nonZeroCount == 0 {
		basis := buildCanonicalMonomialBasis(numVars, 0)
		qZero := makeZeroMat(len(basis))
		return SOSCertificate{
			Certified:  true,
			NumVars:    numVars,
			Degree:     0,
			Basis:      basis,
			GramMatrix: qZero,
		}, nil
	}

	halfDeg := maxDeg / 2
	fullBasis := buildCanonicalMonomialBasis(numVars, halfDeg)
	minSample := sampleMinPolynomial(numVars, coeffMap)

	// Necessary conditions from Reznick's Newton-polytope theorem:
	// total degree bounds and extremal axis exponents of any SOS polynomial must be even,
	// and sampled values cannot be negative.
	if maxDeg%2 != 0 || minDeg%2 != 0 || minX%2 != 0 || maxX%2 != 0 || minY%2 != 0 || maxY%2 != 0 {
		return SOSCertificate{
			Certified:       false,
			NumVars:         numVars,
			Degree:          maxDeg,
			Basis:           fullBasis,
			MinSampledValue: minSample,
		}, nil
	}
	if minSample < -1e-9 {
		return SOSCertificate{
			Certified:       false,
			NumVars:         numVars,
			Degree:          maxDeg,
			Basis:           fullBasis,
			MinSampledValue: minSample,
		}, nil
	}

	// Reznick facial reduction: keep only basis monomials inside 1/2 * BoundingBox(Newt(p))
	var redBasis []MonomialExponent
	var redToFull []int
	for idx, m := range fullBasis {
		tot := m.ExponX + m.ExponY
		if m.ExponX >= minX/2 && m.ExponX <= maxX/2 &&
			m.ExponY >= minY/2 && m.ExponY <= maxY/2 &&
			tot >= minDeg/2 && tot <= maxDeg/2 {
			redBasis = append(redBasis, m)
			redToFull = append(redToFull, idx)
		}
	}
	dimRed := len(redBasis)
	if dimRed == 0 {
		return SOSCertificate{Certified: false, NumVars: numVars, Degree: maxDeg, Basis: fullBasis}, nil
	}

	// Iterative Reznick Newton-polytope zero-diagonal facial reduction:
	// Whenever gamma = 2*alpha is formed ONLY by the single diagonal pair (i, i),
	// Q >= 0 requires Q_{ii} = coeffMap[gamma]. If coeffMap[gamma] < 0, p cannot be SOS;
	// if coeffMap[gamma] == 0, row/col i of Q must be identically zero, so remove i and repeat!
	type pairIJ struct{ i, j int }
	var pairBuckets map[MonomialExponent][]pairIJ
	var gammas []MonomialExponent
	for {
		dimRed = len(redBasis)
		if dimRed == 0 {
			return SOSCertificate{Certified: false, NumVars: numVars, Degree: maxDeg, Basis: fullBasis, MinSampledValue: minSample}, nil
		}
		pairBuckets = make(map[MonomialExponent][]pairIJ)
		gammas = gammas[:0]
		for i := 0; i < dimRed; i++ {
			for j := i; j < dimRed; j++ {
				g := MonomialExponent{
					ExponX: redBasis[i].ExponX + redBasis[j].ExponX,
					ExponY: redBasis[i].ExponY + redBasis[j].ExponY,
				}
				if _, exists := pairBuckets[g]; !exists {
					gammas = append(gammas, g)
				}
				pairBuckets[g] = append(pairBuckets[g], pairIJ{i: i, j: j})
			}
		}
		drop := make([]bool, dimRed)
		pruned := false
		for _, g := range gammas {
			ps := pairBuckets[g]
			if len(ps) == 1 && ps[0].i == ps[0].j {
				c := coeffMap[g]
				if c < -1e-15 {
					return SOSCertificate{Certified: false, NumVars: numVars, Degree: maxDeg, Basis: fullBasis, MinSampledValue: minSample}, nil
				}
				if math.Abs(c) == 0 {
					drop[ps[0].i] = true
					pruned = true
				}
			}
		}
		if !pruned {
			break
		}
		var nextBasis []MonomialExponent
		var nextMap []int
		for i := 0; i < dimRed; i++ {
			if !drop[i] {
				nextBasis = append(nextBasis, redBasis[i])
				nextMap = append(nextMap, redToFull[i])
			}
		}
		redBasis = nextBasis
		redToFull = nextMap
	}
	// Verify every nonzero term of p is representable by the reduced basis
	for g, c := range coeffMap {
		if math.Abs(c) > 0 {
			if _, ok := pairBuckets[g]; !ok {
				return SOSCertificate{
					Certified:       false,
					NumVars:         numVars,
					Degree:          maxDeg,
					Basis:           fullBasis,
					MinSampledValue: minSample,
				}, nil
			}
		}
	}

	// Gatermann-Parrilo Z_2 x Z_2 sign-symmetry block-diagonalization:
	// Partition redBasis by invariant parity characters (x -> -x, y -> -y, (x,y) -> (-x,-y)).
	evenX, evenY, evenTot := true, true, true
	for g, c := range coeffMap {
		if math.Abs(c) > 0 {
			if g.ExponX%2 != 0 {
				evenX = false
			}
			if g.ExponY%2 != 0 {
				evenY = false
			}
			if (g.ExponX+g.ExponY)%2 != 0 {
				evenTot = false
			}
		}
	}
	charOf := func(m MonomialExponent) int {
		ch := 0
		if evenX && m.ExponX%2 != 0 {
			ch |= 1
		}
		if evenY && m.ExponY%2 != 0 {
			ch |= 2
		}
		if !evenX && !evenY && evenTot && (m.ExponX+m.ExponY)%2 != 0 {
			ch |= 1
		}
		return ch
	}
	var symBasis []MonomialExponent
	var symToFull []int
	var symBlockSizes []int
	for ch := 0; ch < 4; ch++ {
		cnt := 0
		for i, m := range redBasis {
			if charOf(m) == ch {
				symBasis = append(symBasis, m)
				symToFull = append(symToFull, redToFull[i])
				cnt++
			}
		}
		if cnt > 0 {
			symBlockSizes = append(symBlockSizes, cnt)
		}
	}
	redBasis = symBasis
	redToFull = symToFull
	dimRed = len(redBasis)

	// Rebuild intra-block exponent buckets only (cross-character blocks are identically zero!)
	pairBuckets = make(map[MonomialExponent][]pairIJ)
	gammas = gammas[:0]
	off := 0
	for _, bsz := range symBlockSizes {
		for i := off; i < off+bsz; i++ {
			for j := i; j < off+bsz; j++ {
				g := MonomialExponent{
					ExponX: redBasis[i].ExponX + redBasis[j].ExponX,
					ExponY: redBasis[i].ExponY + redBasis[j].ExponY,
				}
				if _, exists := pairBuckets[g]; !exists {
					gammas = append(gammas, g)
				}
				pairBuckets[g] = append(pairBuckets[g], pairIJ{i: i, j: j})
			}
		}
		off += bsz
	}

	// Assemble SDP: min <eps*I, Q_red> s.t. sum_{alpha_i + alpha_j = gamma} Q_{ij} = c_gamma, Q_red >= 0.
	// Using a tiny positive trace weight eps = 1e-6 preserves strict dual Slater interior (y=0, Z=eps*I > 0)
	// while keeping dual multipliers O(1e-4) on Slater-degenerate real-zero faces (such as Motzkin multipliers)!
	C := eyeScaled(dimRed, 1e-6)
	cons := make([]Constraint, len(gammas))
	for k, g := range gammas {
		Ag := makeZeroMat(dimRed)
		for _, p := range pairBuckets[g] {
			if p.i == p.j {
				Ag[p.i][p.i] += 1.0
			} else {
				Ag[p.i][p.j] += 1.0
				Ag[p.j][p.i] += 1.0
			}
		}
		cons[k] = Constraint{A: Ag, B: coeffMap[g]}
	}

	tol := req.Tolerance
	if tol <= 0 {
		tol = 1e-10
	}
	sol, err := SolveSDPPrimalDual(SDPProblem{
		Dimension:     dimRed,
		C:             C,
		Constraints:   cons,
		BlockSizes:    symBlockSizes,
		Direction:     req.Direction,
		Tolerance:     tol,
		MaxIterations: 150,
	})
	if err != nil {
		return SOSCertificate{}, err
	}

	// Embed reduced Gram matrix Q_red into canonical full basis [1, x, ..., x^d] / [1, x, y, ...]
	dimFull := len(fullBasis)
	Qfull := makeZeroMat(dimFull)
	for i := 0; i < dimRed; i++ {
		for j := 0; j < dimRed; j++ {
			Qfull[redToFull[i]][redToFull[j]] = 0.5 * (sol.X[i][j] + sol.X[j][i])
		}
	}

	// Extract explicit square factors p(x, y) = sum_r (f_r^T v(x, y))^2 via symmetric eigendecomposition
	eigsFull, vecsFull := jacobiEigenDecomposition(Qfull)
	minEig := eigsFull[0]
	var factors [][]float64
	for k, ev := range eigsFull {
		if ev < minEig {
			minEig = ev
		}
		if ev > 1e-11 {
			scale := math.Sqrt(ev)
			row := make([]float64, dimFull)
			for i := 0; i < dimFull; i++ {
				row[i] = scale * vecsFull[i][k]
			}
			factors = append(factors, row)
		}
	}

	// Verify exact polynomial identity p(x, y) == v(x, y)^T Q v(x, y) across all monomials
	recon := make(map[MonomialExponent]float64)
	for k, v := range coeffMap {
		recon[k] = -v
	}
	for i := 0; i < dimFull; i++ {
		for j := 0; j < dimFull; j++ {
			g := MonomialExponent{
				ExponX: fullBasis[i].ExponX + fullBasis[j].ExponX,
				ExponY: fullBasis[i].ExponY + fullBasis[j].ExponY,
			}
			recon[g] += Qfull[i][j]
		}
	}
	maxDef := 0.0
	coeffScale := 1.0
	for _, v := range coeffMap {
		if math.Abs(v) > coeffScale {
			coeffScale = math.Abs(v)
		}
	}
	for _, diff := range recon {
		if math.Abs(diff) > maxDef {
			maxDef = math.Abs(diff)
		}
	}

	// A symmetric matrix Q >= 0 satisfying p(x,y) == v(x,y)^T Q v(x,y) within tolerance is a
	// constructive algebraic SOS certificate even on Slater-degenerate faces with real roots p(x0,y0)=0.
	certOK := minEig >= -1e-8*coeffScale && maxDef <= 1e-7*coeffScale

	return SOSCertificate{
		Certified:         certOK,
		NumVars:           numVars,
		Degree:            maxDeg,
		Basis:             fullBasis,
		GramMatrix:        Qfull,
		SquareFactors:     factors,
		MinGramEigenvalue: minEig,
		MaxCoeffDefect:    maxDef,
		MinSampledValue:   minSample,
		SDPSolution:       sol,
	}, nil
}

// EvaluateSOSPolynomial evaluates p(x, y) = v(x, y)^T Q v(x, y) using the certificate's Gram matrix.
func (c SOSCertificate) EvaluateGram(x, y float64) float64 {
	n := len(c.Basis)
	if n == 0 || len(c.GramMatrix) != n {
		return 0
	}
	v := make([]float64, n)
	for i, m := range c.Basis {
		v[i] = powInt(x, m.ExponX) * powInt(y, m.ExponY)
	}
	tot := 0.0
	for i := 0; i < n; i++ {
		vi := v[i]
		for j := 0; j < n; j++ {
			tot += vi * c.GramMatrix[i][j] * v[j]
		}
	}
	return tot
}

// ExpectedGoemansWilliamsonCut computes the exact analytical expected value of random-hyperplane
// rounding E[Cut] = (1/pi) * sum_{(u,v) in E} w_{uv} * arccos(clamp(X_{uv}, -1, 1)).
func ExpectedGoemansWilliamsonCut(X [][]float64, edges []WeightedEdge) float64 {
	tot := 0.0
	for _, e := range edges {
		rho := X[e.U][e.V]
		if rho > 1.0 {
			rho = 1.0
		} else if rho < -1.0 {
			rho = -1.0
		}
		tot += e.W * (math.Acos(rho) / math.Pi)
	}
	return tot
}

// ============================================================================
// Block-Diagonal Interior-Point Scaling & Linear Algebra Kernels
// ============================================================================

type blockScaleOp struct {
	sz int
	// Cholesky factors & inverses of X and Z for fast boundary step search
	LXinv [][]float64
	LZinv [][]float64
	Zinv  [][]float64

	// NT scaling W (W Z W = X), G (G G^T = W, G^T Z G = Lambda), Ginv, and diagonal Lambda
	W      [][]float64
	G      [][]float64
	Ginv   [][]float64
	lambda []float64

	// HKM X_b and Z_b^{-1}
	Xb [][]float64

	// AHO eigendecomposition Z_b = Q_Z diag(d_Z) Q_Z^T
	QZ [][]float64
	dZ []float64
}

func resolveSDPBlocks(n int, userBlocks []int, C [][]float64, As [][][]float64) ([]sdpBlockRange, error) {
	if len(userBlocks) > 0 {
		sum := 0
		out := make([]sdpBlockRange, len(userBlocks))
		for i, sz := range userBlocks {
			if sz <= 0 {
				return nil, errors.New("sdp: BlockSizes entries must be >= 1")
			}
			out[i] = sdpBlockRange{off: sum, sz: sz}
			sum += sz
		}
		if sum != n {
			return nil, fmt.Errorf("sdp: sum(BlockSizes)=%d != Dimension=%d", sum, n)
		}
		return out, nil
	}

	// Auto-detect contiguous block-diagonal intervals [start, reach+1) across {C, A_0, ..., A_{m-1}}
	var blocks []sdpBlockRange
	start := 0
	reach := 0
	for r := 0; r < n; r++ {
		if r > reach {
			reach = r
		}
		for c := n - 1; c > reach; c-- {
			if C[r][c] != 0 {
				reach = c
				break
			}
			nz := false
			for i := range As {
				if As[i][r][c] != 0 {
					nz = true
					break
				}
			}
			if nz {
				reach = c
				break
			}
		}
		if r == reach {
			blocks = append(blocks, sdpBlockRange{off: start, sz: r - start + 1})
			start = r + 1
			reach = r + 1
		}
	}
	return blocks, nil
}

func buildBlockScalingOps(dir string, X, Z [][][]float64) ([]blockScaleOp, bool) {
	nb := len(X)
	ops := make([]blockScaleOp, nb)
	for bi := 0; bi < nb; bi++ {
		sz := len(X[bi])
		LX, okX := choleskySPD(X[bi], 0)
		if !okX {
			return nil, false
		}
		LZ, okZ := choleskySPD(Z[bi], 0)
		if !okZ {
			return nil, false
		}
		LXinv := invertLowerTriangular(LX)
		LZinv := invertLowerTriangular(LZ)
		// Z^{-1} = LZ^{-T} * LZ^{-1}
		LZinvT := transposeMat(LZinv)
		Zinv := symmetrize(matMul(LZinvT, LZinv))

		op := blockScaleOp{
			sz:    sz,
			LXinv: LXinv,
			LZinv: LZinv,
			Zinv:  Zinv,
			Xb:    X[bi],
		}

		switch dir {
		case "NT":
			// M_ZX = LZ^T * X * LZ = U * diag(d) * U^T, d_k > 0
			LZT := transposeMat(LZ)
			MZX := symmetrize(matMul(matMul(LZT, X[bi]), LZ))
			d, U := jacobiEigenDecomposition(MZX)
			lam := make([]float64, sz)
			G := makeZeroMat(sz)
			Ginv := makeZeroMat(sz)
			// G = LZ^{-T} * U * diag(d^{1/4}),  Ginv = diag(d^{-1/4}) * U^T * LZ^T
			LZinvTU := matMul(LZinvT, U)
			UTLZT := matMul(transposeMat(U), LZT)
			for k := 0; k < sz; k++ {
				if d[k] <= 1e-30 {
					return nil, false
				}
				sq := math.Sqrt(d[k])
				q4 := math.Sqrt(sq)
				invQ4 := 1.0 / q4
				lam[k] = sq
				for r := 0; r < sz; r++ {
					G[r][k] = LZinvTU[r][k] * q4
					Ginv[k][r] = invQ4 * UTLZT[k][r]
				}
			}
			op.W = symmetrize(matMul(G, transposeMat(G)))
			op.G = G
			op.Ginv = Ginv
			op.lambda = lam

		case "AHO":
			dZ, QZ := jacobiEigenDecomposition(Z[bi])
			for _, ev := range dZ {
				if ev <= 1e-30 {
					return nil, false
				}
			}
			op.QZ = QZ
			op.dZ = dZ
		}

		ops[bi] = op
	}
	return ops, true
}

func applyBlockOpSingle(op blockScaleOp, dir string, S [][]float64) [][]float64 {
	switch dir {
	case "NT":
		return symmetrize(matMul(matMul(op.W, S), op.W))
	case "HKM":
		return symmetrize(matMul(matMul(op.Xb, S), op.Zinv))
	case "AHO":
		symXS := symmetrize(matMul(op.Xb, S))
		return solveLyapunovEigen(op.QZ, op.dZ, symXS)
	default:
		return symmetrize(matMul(matMul(op.W, S), op.W))
	}
}

func applySparseOpBlocks(ops []blockScaleOp, blocks []sdpBlockRange, ents []sdpSymEntry, touched []int) [][][]float64 {
	out := make([][][]float64, len(blocks))
	if len(touched) == 0 {
		return out
	}
	// Group entries per touched block
	dir := inferOpDir(ops[0])
	for _, bi := range touched {
		sz := blocks[bi].sz
		Sb := makeZeroMat(sz)
		for _, e := range ents {
			if e.blk == bi {
				Sb[e.r][e.c] = e.val
				Sb[e.c][e.r] = e.val
			}
		}
		out[bi] = applyBlockOpSingle(ops[bi], dir, Sb)
	}
	return out
}

func inferOpDir(op blockScaleOp) string {
	if op.W != nil {
		return "NT"
	}
	if op.QZ != nil {
		return "AHO"
	}
	return "HKM"
}

func applyDenseOpBlocks(ops []blockScaleOp, S [][][]float64) [][][]float64 {
	dir := inferOpDir(ops[0])
	out := make([][][]float64, len(ops))
	for bi := range ops {
		out[bi] = applyBlockOpSingle(ops[bi], dir, S[bi])
	}
	return out
}

func computeCorrectorBlocks(dir string, ops []blockScaleOp, dXAff, dZAff [][][]float64, weight float64) [][][]float64 {
	out := make([][][]float64, len(ops))
	for bi, op := range ops {
		sz := op.sz
		switch dir {
		case "NT":
			// Simultaneous diagonalization space: V = diag(lambda)
			dxT := symmetrize(matMul(matMul(op.Ginv, dXAff[bi]), transposeMat(op.Ginv)))
			dzT := symmetrize(matMul(matMul(transposeMat(op.G), dZAff[bi]), op.G))
			prod := symmetrize(matMul(dxT, dzT))
			H := makeZeroMat(sz)
			for p := 0; p < sz; p++ {
				for q := 0; q < sz; q++ {
					H[p][q] = -weight * (2.0 * prod[p][q]) / (op.lambda[p] + op.lambda[q])
				}
			}
			out[bi] = symmetrize(matMul(matMul(op.G, H), transposeMat(op.G)))

		case "HKM":
			prod := matMul(matMul(dXAff[bi], dZAff[bi]), op.Zinv)
			out[bi] = matScale(symmetrize(prod), -weight)

		case "AHO":
			rhs := matScale(symmetrize(matMul(dXAff[bi], dZAff[bi])), -weight)
			out[bi] = solveLyapunovEigen(op.QZ, op.dZ, rhs)
		}
	}
	return out
}

// solveLyapunovEigen solves 1/2 * (Z H + H Z) = B for symmetric B using Z = Q diag(d) Q^T.
func solveLyapunovEigen(Q [][]float64, d []float64, B [][]float64) [][]float64 {
	QT := transposeMat(Q)
	Bhat := matMul(matMul(QT, B), Q)
	n := len(d)
	Hhat := makeZeroMat(n)
	for p := 0; p < n; p++ {
		for q := 0; q < n; q++ {
			Hhat[p][q] = (2.0 * Bhat[p][q]) / (d[p] + d[q])
		}
	}
	return symmetrize(matMul(matMul(Q, Hhat), QT))
}

func maxStepBlocksCholesky(ops []blockScaleOp, W, dW [][][]float64, isPrimal bool, tau float64) float64 {
	alphaMax := 1.0
	for bi, op := range ops {
		var Linv [][]float64
		if isPrimal {
			Linv = op.LXinv
		} else {
			Linv = op.LZinv
		}
		S := symmetrize(matMul(matMul(Linv, dW[bi]), transposeMat(Linv)))
		eigs := jacobiEigenvalues(S)
		minEig := 0.0
		for _, ev := range eigs {
			if ev < minEig {
				minEig = ev
			}
		}
		if minEig < -1e-15 {
			step := tau * (-1.0 / minEig)
			if step < alphaMax {
				alphaMax = step
			}
		}
		_ = W
	}
	return alphaMax
}

func blocksStrictlyPD(B [][][]float64) bool {
	for bi := range B {
		if _, ok := choleskySPD(B[bi], 0); !ok {
			return false
		}
	}
	return true
}

func solveSchurSystem(dir string, M [][]float64, rhs []float64) ([]float64, bool) {
	m := len(M)
	if m == 0 {
		return nil, false
	}
	// SDPT3 symmetric diagonal equilibration: Mhat_{ij} = M_{ij} / (d_i * d_j), d_i = sqrt(|M_{ii}|)
	// eliminates O(1/mu^2) ill-conditioning when optimal X* or Z* is rank-deficient on the PSD boundary.
	d := make([]float64, m)
	for i := 0; i < m; i++ {
		mii := math.Abs(M[i][i])
		if mii > 1e-30 {
			d[i] = math.Sqrt(mii)
		} else {
			d[i] = 1.0
		}
	}
	Mhat := makeZeroMat(m)
	rhat := make([]float64, m)
	for i := 0; i < m; i++ {
		rhat[i] = rhs[i] / d[i]
		di := d[i]
		for j := 0; j < m; j++ {
			Mhat[i][j] = M[i][j] / (di * d[j])
		}
	}

	solveScaled := func(rh []float64) ([]float64, bool) {
		if dir != "AHO" {
			for _, reg := range []float64{0, 1e-14, 1e-12, 1e-10, 1e-8} {
				if l, ok := choleskySPD(Mhat, reg); ok {
					u := solveCholesky(l, rh)
					sol := make([]float64, m)
					for i := 0; i < m; i++ {
						sol[i] = u[i] / d[i]
					}
					return sol, true
				}
			}
		}
		u, ok := solveGaussianPivoted(Mhat, rh)
		if !ok {
			return nil, false
		}
		sol := make([]float64, m)
		for i := 0; i < m; i++ {
			sol[i] = u[i] / d[i]
		}
		return sol, true
	}

	dy, ok := solveScaled(rhat)
	if !ok {
		return nil, false
	}
	// Two steps of iterative refinement in unscaled residual space
	for ref := 0; ref < 2; ref++ {
		remScaled := make([]float64, m)
		for i := 0; i < m; i++ {
			s := rhs[i]
			for j := 0; j < m; j++ {
				s -= M[i][j] * dy[j]
			}
			remScaled[i] = s / d[i]
		}
		corr, okRef := solveScaled(remScaled)
		if !okRef {
			break
		}
		for i := 0; i < m; i++ {
			dy[i] += corr[i]
		}
	}
	return dy, true
}

func solveGaussianPivoted(M [][]float64, rhs []float64) ([]float64, bool) {
	n := len(M)
	aug := make([][]float64, n)
	normDiag := 1e-14
	for i := 0; i < n; i++ {
		if math.Abs(M[i][i]) > normDiag {
			normDiag = math.Abs(M[i][i])
		}
	}
	for i := 0; i < n; i++ {
		row := make([]float64, n+1)
		copy(row, M[i])
		row[i] += 1e-13 * normDiag
		row[n] = rhs[i]
		aug[i] = row
	}
	for col := 0; col < n; col++ {
		piv := col
		maxVal := math.Abs(aug[col][col])
		for r := col + 1; r < n; r++ {
			if v := math.Abs(aug[r][col]); v > maxVal {
				maxVal = v
				piv = r
			}
		}
		if maxVal <= 1e-28 || math.IsNaN(maxVal) {
			return nil, false
		}
		if piv != col {
			aug[col], aug[piv] = aug[piv], aug[col]
		}
		invPiv := 1.0 / aug[col][col]
		for r := col + 1; r < n; r++ {
			f := aug[r][col] * invPiv
			if f == 0 {
				continue
			}
			for c := col; c <= n; c++ {
				aug[r][c] -= f * aug[col][c]
			}
		}
	}
	x := make([]float64, n)
	for i := n - 1; i >= 0; i-- {
		s := aug[i][n]
		for j := i + 1; j < n; j++ {
			s -= aug[i][j] * x[j]
		}
		x[i] = s / aug[i][i]
	}
	return x, true
}

func jacobiEigenDecomposition(a [][]float64) ([]float64, [][]float64) {
	n := len(a)
	d := cloneMat(a)
	v := eyeScaled(n, 1.0)
	for sweep := 0; sweep < 70; sweep++ {
		maxOff := 0.0
		for p := 0; p < n; p++ {
			for q := p + 1; q < n; q++ {
				if math.Abs(d[p][q]) > maxOff {
					maxOff = math.Abs(d[p][q])
				}
			}
		}
		if maxOff < 1e-15 {
			break
		}
		for p := 0; p < n; p++ {
			for q := p + 1; q < n; q++ {
				apq := d[p][q]
				if math.Abs(apq) < 1e-16 {
					continue
				}
				tau := (d[q][q] - d[p][p]) / (2.0 * apq)
				var t float64
				if tau >= 0 {
					t = 1.0 / (tau + math.Sqrt(1.0+tau*tau))
				} else {
					t = -1.0 / (-tau + math.Sqrt(1.0+tau*tau))
				}
				c := 1.0 / math.Sqrt(1.0+t*t)
				s := t * c
				d[p][p] -= t * apq
				d[q][q] += t * apq
				d[p][q] = 0.0
				d[q][p] = 0.0
				for r := 0; r < n; r++ {
					if r != p && r != q {
						drp, drq := d[r][p], d[r][q]
						d[r][p] = c*drp - s*drq
						d[p][r] = d[r][p]
						d[r][q] = s*drp + c*drq
						d[q][r] = d[r][q]
					}
					vrp, vrq := v[r][p], v[r][q]
					v[r][p] = c*vrp - s*vrq
					v[r][q] = s*vrp + c*vrq
				}
			}
		}
	}
	eigs := make([]float64, n)
	for i := 0; i < n; i++ {
		eigs[i] = d[i][i]
	}
	return eigs, v
}

func invertLowerTriangular(L [][]float64) [][]float64 {
	n := len(L)
	inv := makeZeroMat(n)
	for j := 0; j < n; j++ {
		for i := j; i < n; i++ {
			s := 0.0
			if i == j {
				s = 1.0
			}
			for k := j; k < i; k++ {
				s -= L[i][k] * inv[k][j]
			}
			inv[i][j] = s / L[i][i]
		}
	}
	return inv
}

func transposeMat(a [][]float64) [][]float64 {
	n := len(a)
	out := makeZeroMat(n)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			out[i][j] = a[j][i]
		}
	}
	return out
}

func makeZeroMat(n int) [][]float64 {
	m := make([][]float64, n)
	for i := 0; i < n; i++ {
		m[i] = make([]float64, n)
	}
	return m
}

func extractBlocks(full [][]float64, blocks []sdpBlockRange) [][][]float64 {
	out := make([][][]float64, len(blocks))
	for bi, br := range blocks {
		b := makeZeroMat(br.sz)
		for r := 0; r < br.sz; r++ {
			copy(b[r], full[br.off+r][br.off:br.off+br.sz])
		}
		out[bi] = b
	}
	return out
}

func assembleBlocks(n int, blocks []sdpBlockRange, blkMats [][][]float64) [][]float64 {
	out := makeZeroMat(n)
	for bi, br := range blocks {
		for r := 0; r < br.sz; r++ {
			copy(out[br.off+r][br.off:br.off+br.sz], blkMats[bi][r])
		}
	}
	return out
}

func eyeBlocks(blocks []sdpBlockRange, alpha float64) [][][]float64 {
	out := make([][][]float64, len(blocks))
	for bi, br := range blocks {
		out[bi] = eyeScaled(br.sz, alpha)
	}
	return out
}

func zeroBlocks(blocks []sdpBlockRange) [][][]float64 {
	out := make([][][]float64, len(blocks))
	for bi, br := range blocks {
		out[bi] = makeZeroMat(br.sz)
	}
	return out
}

func extractZinvBlocks(ops []blockScaleOp) [][][]float64 {
	out := make([][][]float64, len(ops))
	for bi, op := range ops {
		out[bi] = op.Zinv
	}
	return out
}

func addScaledBlocks(a, b [][][]float64, alpha float64) [][][]float64 {
	out := make([][][]float64, len(a))
	for bi := range a {
		sz := len(a[bi])
		m := makeZeroMat(sz)
		for r := 0; r < sz; r++ {
			for c := 0; c < sz; c++ {
				v := a[bi][r][c] + alpha*b[bi][r][c]
				m[r][c] = v
			}
		}
		out[bi] = symmetrize(m)
	}
	return out
}

func computeDZBlocks(blocks []sdpBlockRange, Rd [][][]float64, aEntries [][]sdpSymEntry, dy []float64) [][][]float64 {
	dZ := zeroBlocks(blocks)
	for bi, br := range blocks {
		for r := 0; r < br.sz; r++ {
			copy(dZ[bi][r], Rd[bi][r])
		}
	}
	for i, dyi := range dy {
		if dyi == 0 {
			continue
		}
		for _, e := range aEntries[i] {
			dZ[e.blk][e.r][e.c] -= dyi * e.val
			if e.r != e.c {
				dZ[e.blk][e.c][e.r] -= dyi * e.val
			}
		}
	}
	return dZ
}

func sparseInnerBlocks(ents []sdpSymEntry, M [][][]float64) float64 {
	s := 0.0
	for _, e := range ents {
		s += e.multVal * M[e.blk][e.r][e.c]
	}
	return s
}

func sparseInnerTouched(ents []sdpSymEntry, M [][][]float64) float64 {
	s := 0.0
	for _, e := range ents {
		blk := M[e.blk]
		if blk != nil {
			s += e.multVal * blk[e.r][e.c]
		}
	}
	return s
}

func innerBlocks(a, b [][][]float64) float64 {
	s := 0.0
	for bi := range a {
		s += matInner(a[bi], b[bi])
	}
	return s
}

func matFrobNormBlocks(a [][][]float64) float64 {
	return math.Sqrt(innerBlocks(a, a))
}

func buildCanonicalMonomialBasis(numVars, maxHalfDeg int) []MonomialExponent {
	var basis []MonomialExponent
	if numVars == 1 {
		for d := 0; d <= maxHalfDeg; d++ {
			basis = append(basis, MonomialExponent{ExponX: d, ExponY: 0})
		}
		return basis
	}
	for tot := 0; tot <= maxHalfDeg; tot++ {
		for ax := tot; ax >= 0; ax-- {
			ay := tot - ax
			basis = append(basis, MonomialExponent{ExponX: ax, ExponY: ay})
		}
	}
	return basis
}

func sampleMinPolynomial(numVars int, coeffs map[MonomialExponent]float64) float64 {
	grid := []float64{-3.0, -2.0, -1.5, -1.0, -0.5, 0.0, 0.5, 1.0, 1.5, 2.0, 3.0}
	minVal := math.Inf(1)
	if numVars == 1 {
		for _, x := range grid {
			val := 0.0
			for m, c := range coeffs {
				val += c * powInt(x, m.ExponX)
			}
			if val < minVal {
				minVal = val
			}
		}
		return minVal
	}
	for _, x := range grid {
		for _, y := range grid {
			val := 0.0
			for m, c := range coeffs {
				val += c * powInt(x, m.ExponX) * powInt(y, m.ExponY)
			}
			if val < minVal {
				minVal = val
			}
		}
	}
	return minVal
}

func powInt(x float64, e int) float64 {
	if e == 0 {
		return 1.0
	}
	res := 1.0
	b := x
	for e > 0 {
		if e&1 == 1 {
			res *= b
		}
		b *= b
		e >>= 1
	}
	return res
}
