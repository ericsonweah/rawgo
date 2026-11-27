// Package sdp implements the Helmberg-Rendl-Vanderbei-Wolkowicz / Kojima-Shindoh-Hara (HKM)
// Primal-Dual Path-Following Interior-Point Semidefinite Programming (SDP) solver over the
// symmetric positive-semidefinite cone S_+^n, Goemans-Williamson 0.87856 MAX-CUT relaxation
// with Cholesky hyperplane rounding, and László Lovász's theta function theta(G) (proving
// Shannon capacity Theta(C_5) = sqrt(5)) with zero third-party dependencies.
package sdp

import (
	"errors"
	"fmt"
	"math"
)

// Constraint defines a linear matrix equality <A, X> = tr(A * X) = B with symmetric n x n matrix A.
type Constraint struct {
	A [][]float64 `json:"a"`
	B float64     `json:"b"`
}

// Problem configures min <C, X> subject to <A_i, X> = b_i (i = 0..m-1), X >= 0 (PSD).
// Dual: max b^T y subject to sum_i y_i A_i + Z = C, Z >= 0 (PSD).
type Problem struct {
	Dimension   int          `json:"dimension"`
	C           [][]float64  `json:"c"`
	Constraints []Constraint `json:"constraints"`
	Tolerance   float64      `json:"tolerance,omitempty"`
	MaxIters    int          `json:"max_iters,omitempty"`
	ScaleInit   float64      `json:"scale_init,omitempty"`
}

// Result reports the primal-dual SDP solution and independent KKT / PSD certificates.
type Result struct {
	Converged                  bool        `json:"converged"`
	Iterations                 int         `json:"iterations"`
	X                          [][]float64 `json:"x"`
	Y                          []float64   `json:"y"`
	Z                          [][]float64 `json:"z"`
	PrimalObjective            float64     `json:"primal_objective"`
	DualObjective              float64     `json:"dual_objective"`
	DualityGap                 float64     `json:"duality_gap"`
	PrimalResidualNorm         float64     `json:"primal_residual_norm"`
	DualResidualNorm           float64     `json:"dual_residual_norm"`
	MinEigenvalueX             float64     `json:"min_eigenvalue_x"`
	MinEigenvalueZ             float64     `json:"min_eigenvalue_z"`
	PrimalFeasibleVerified     bool        `json:"primal_feasible_verified"`
	DualFeasibleVerified       bool        `json:"dual_feasible_verified"`
	PSDConeVerified            bool        `json:"psd_cone_verified"`
	ZeroDualityGapVerified     bool        `json:"zero_duality_gap_verified"`
}

// Solve solves a standard-form Semidefinite Program via the symmetrized HKM primal-dual
// predictor-centered interior-point method with exact Choleskycone-boundary step lengths.
func Solve(prob Problem) (Result, error) {
	n := prob.Dimension
	m := len(prob.Constraints)
	if n <= 0 {
		return Result{}, errors.New("sdp: Dimension must be >= 1")
	}
	if m == 0 {
		return Result{}, errors.New("sdp: at least 1 linear matrix equality constraint is required")
	}
	C, err := symmetrizeCheck(n, prob.C, "C")
	if err != nil {
		return Result{}, err
	}
	As := make([][][]float64, m)
	b := make([]float64, m)
	for i, con := range prob.Constraints {
		Ai, err := symmetrizeCheck(n, con.A, fmt.Sprintf("A[%d]", i))
		if err != nil {
			return Result{}, err
		}
		As[i] = Ai
		b[i] = con.B
	}

	tol := prob.Tolerance
	if tol <= 0 {
		tol = 1e-9
	}
	maxIters := prob.MaxIters
	if maxIters <= 0 {
		maxIters = 80
	}
	initScale := prob.ScaleInit
	if initScale <= 0 {
		normC := math.Max(1.0, matFrobNorm(C))
		normB := 1.0
		for _, bi := range b {
			if math.Abs(bi) > normB {
				normB = math.Abs(bi)
			}
		}
		initScale = math.Max(2.0, math.Sqrt(normB*normC))
	}

	X := eyeScaled(n, initScale)
	Z := eyeScaled(n, initScale)
	y := make([]float64, m)

	converged := false
	iters := 0

	for iter := 1; iter <= maxIters; iter++ {
		iters = iter
		rp := make([]float64, m)
		rpNormSq := 0.0
		for i := 0; i < m; i++ {
			rp[i] = b[i] - matInner(As[i], X)
			rpNormSq += rp[i] * rp[i]
		}
		rpNorm := math.Sqrt(rpNormSq)

		// Rd = C - Z - sum_i y_i A_i
		Rd := cloneMat(C)
		for r := 0; r < n; r++ {
			for c := 0; c < n; c++ {
				s := Z[r][c]
				for i := 0; i < m; i++ {
					s += y[i] * As[i][r][c]
				}
				Rd[r][c] -= s
			}
		}
		rdNorm := matFrobNorm(Rd)
		mu := matInner(X, Z) / float64(n)
		pObj := matInner(C, X)
		dObj := vecDot(b, y)
		gap := math.Abs(pObj - dObj)

		scaleRef := 1.0 + math.Abs(pObj) + math.Abs(dObj)
		if rpNorm <= tol*scaleRef && rdNorm <= tol*scaleRef && math.Max(gap, math.Abs(mu)*float64(n)) <= tol*scaleRef {
			converged = true
			break
		}

		Zinv, ok := invertSPD(Z)
		if !ok {
			break
		}

		// Assemble m x m Schur matrix M_{ij} = tr(A_i X A_j Z^{-1})
		// Precompute P_j = X * A_j * Z^{-1} for j = 0..m-1
		P := make([][][]float64, m)
		for j := 0; j < m; j++ {
			XAj := matMul(X, As[j])
			P[j] = matMul(XAj, Zinv)
		}
		M := make([][]float64, m)
		for i := 0; i < m; i++ {
			M[i] = make([]float64, m)
		}
		for i := 0; i < m; i++ {
			for j := i; j < m; j++ {
				v := matTraceProd(As[i], P[j])
				M[i][j] = v
				M[j][i] = v
			}
		}

		// Predictor-corrector adaptive centering sigma
		XRdZinv := matMul(matMul(X, Rd), Zinv)

		// 1. Affine-scaling predictor (sigma = 0) to estimate Mehrotra-style centering
		rhsAff := make([]float64, m)
		for i := 0; i < m; i++ {
			rhsAff[i] = b[i] + matTraceProd(As[i], XRdZinv)
		}
		dyAff, okSolve := solveSPDReg(M, rhsAff)
		sigma := 0.25
		if okSolve {
			dZAff := cloneMat(Rd)
			for i := 0; i < m; i++ {
				matAddScaledInPlace(dZAff, As[i], -dyAff[i])
			}
			dXAffRaw := matScale(X, -1.0)
			matAddScaledInPlace(dXAffRaw, XRdZinv, -1.0)
			for j := 0; j < m; j++ {
				matAddScaledInPlace(dXAffRaw, P[j], dyAff[j])
			}
			dXAff := symmetrize(dXAffRaw)
			apAff := maxStepToBoundary(X, dXAff, 1.0)
			adAff := maxStepToBoundary(Z, dZAff, 1.0)
			// Trial affine complementarity mu_aff
			Xtry := matAddScaled(X, dXAff, apAff)
			Ztry := matAddScaled(Z, dZAff, adAff)
			muAff := matInner(Xtry, Ztry) / float64(n)
			if mu > 0 && muAff > 0 {
				ratio := muAff / mu
				sigma = math.Pow(math.Min(1.0, ratio), 2.0)
				if rpNorm+rdNorm > 1e-3 {
					sigma = math.Max(sigma, 0.2)
				}
				sigma = math.Max(0.02, math.Min(0.85, sigma))
			}
		}

		// 2. Centered HKM step with sigma * mu
		rhs := make([]float64, m)
		for i := 0; i < m; i++ {
			rhs[i] = b[i] - sigma*mu*matInner(As[i], Zinv) + matTraceProd(As[i], XRdZinv)
		}
		dy, okC := solveSPDReg(M, rhs)
		if !okC {
			break
		}

		dZ := cloneMat(Rd)
		for i := 0; i < m; i++ {
			matAddScaledInPlace(dZ, As[i], -dy[i])
		}
		dXRaw := matAddScaled(matScale(Zinv, sigma*mu), X, -1.0)
		matAddScaledInPlace(dXRaw, XRdZinv, -1.0)
		for j := 0; j < m; j++ {
			matAddScaledInPlace(dXRaw, P[j], dy[j])
		}
		dX := symmetrize(dXRaw)

		alphaP := maxStepToBoundary(X, dX, 0.98)
		alphaD := maxStepToBoundary(Z, dZ, 0.98)

		X = symmetrize(matAddScaled(X, dX, alphaP))
		for i := 0; i < m; i++ {
			y[i] += alphaD * dy[i]
		}
		Z = symmetrize(matAddScaled(Z, dZ, alphaD))
	}

	// Independent KKT & PSD cone verification
	rpNormSq := 0.0
	for i := 0; i < m; i++ {
		diff := b[i] - matInner(As[i], X)
		rpNormSq += diff * diff
	}
	rpNorm := math.Sqrt(rpNormSq)

	Rd := cloneMat(C)
	for r := 0; r < n; r++ {
		for c := 0; c < n; c++ {
			s := Z[r][c]
			for i := 0; i < m; i++ {
				s += y[i] * As[i][r][c]
			}
			Rd[r][c] -= s
		}
	}
	rdNorm := matFrobNorm(Rd)
	pObj := matInner(C, X)
	dObj := vecDot(b, y)
	gap := math.Abs(pObj - dObj)
	eigX := jacobiEigenvalues(X)
	eigZ := jacobiEigenvalues(Z)
	minEigX, minEigZ := eigX[0], eigZ[0]
	for _, ev := range eigX {
		if ev < minEigX {
			minEigX = ev
		}
	}
	for _, ev := range eigZ {
		if ev < minEigZ {
			minEigZ = ev
		}
	}

	verTol := math.Max(1e-6, tol*100) * (1.0 + math.Abs(pObj) + math.Abs(dObj))
	pOK := rpNorm <= verTol
	dOK := rdNorm <= verTol
	psdOK := minEigX >= -1e-7 && minEigZ >= -1e-7
	gapOK := gap <= verTol

	return Result{
		Converged:              converged || (pOK && dOK && psdOK && gapOK),
		Iterations:             iters,
		X:                      X,
		Y:                      y,
		Z:                      Z,
		PrimalObjective:        pObj,
		DualObjective:          dObj,
		DualityGap:             gap,
		PrimalResidualNorm:     rpNorm,
		DualResidualNorm:       rdNorm,
		MinEigenvalueX:         minEigX,
		MinEigenvalueZ:         minEigZ,
		PrimalFeasibleVerified: pOK,
		DualFeasibleVerified:   dOK,
		PSDConeVerified:        psdOK,
		ZeroDualityGapVerified: gapOK,
	}, nil
}

// ============================================================================
// Goemans-Williamson 0.87856 MAX-CUT SDP Relaxation & Hyperplane Rounding
// ============================================================================

// WeightedEdge represents an undirected weighted edge for MAX-CUT.
type WeightedEdge struct {
	U int     `json:"u"`
	V int     `json:"v"`
	W float64 `json:"w"`
}

// MaxCutRequest configures Goemans-Williamson SDP MAX-CUT relaxation and hyperplane rounding.
type MaxCutRequest struct {
	NumVertices    int            `json:"num_vertices"`
	Edges          []WeightedEdge `json:"edges"`
	RoundingTrials int            `json:"rounding_trials,omitempty"`
	Seed           uint64         `json:"seed,omitempty"`
	Direction      string         `json:"direction,omitempty"` // Optional: "NT", "HKM", or "AHO" via SolveSDPPrimalDual
}

// MaxCutResult reports the SDP relaxation bound, Cholesky hyperplane rounded cut, and exact oracle ratio.
type MaxCutResult struct {
	SDPResult          Result       `json:"sdp_result"`
	SDPSolution        *SDPSolution `json:"sdp_solution,omitempty"`
	SDPRelaxationBound float64      `json:"sdp_relaxation_bound"`
	ExpectedGWCutValue float64      `json:"expected_gw_cut_value"`
	RoundedCutValue    float64      `json:"rounded_cut_value"`
	RoundedPartition   []int        `json:"rounded_partition"` // +1 or -1
	ExactMaxCutValue   float64      `json:"exact_max_cut_value,omitempty"`
	ApproximationRatio float64      `json:"approximation_ratio"`
	GWBoundVerified    bool         `json:"gw_bound_verified"`
	UpperBoundValid    bool         `json:"upper_bound_valid"`
}

// SolveMaxCutGoemansWilliamson solves the Goemans-Williamson MAX-CUT SDP relaxation
// max 1/4 sum_{(u,v)} w_{uv}(1 - X_{uv}) s.t. diag(X) = 1, X >= 0, factors X = V^T V,
// and performs deterministic Gaussian random-hyperplane rounding.
func SolveMaxCutGoemansWilliamson(req MaxCutRequest) (MaxCutResult, error) {
	n := req.NumVertices
	if n < 2 {
		return MaxCutResult{}, errors.New("sdp: MaxCut NumVertices must be >= 2")
	}
	// Laplacian L: L_{uu} += w, L_{vv} += w, L_{uv} -= w, L_{vu} -= w.
	// Cut objective = 1/4 <L, X>, so minimize <-1/4 L, X> s.t. X_{ii} = 1, X >= 0.
	C := make([][]float64, n)
	for i := 0; i < n; i++ {
		C[i] = make([]float64, n)
	}
	for _, e := range req.Edges {
		if e.U < 0 || e.U >= n || e.V < 0 || e.V >= n || e.U == e.V {
			return MaxCutResult{}, errors.New("sdp: invalid MaxCut edge")
		}
		w4 := 0.25 * e.W
		C[e.U][e.U] -= w4
		C[e.V][e.V] -= w4
		C[e.U][e.V] += w4
		C[e.V][e.U] += w4
	}

	cons := make([]Constraint, n)
	for i := 0; i < n; i++ {
		Ai := make([][]float64, n)
		for r := 0; r < n; r++ {
			Ai[r] = make([]float64, n)
		}
		Ai[i][i] = 1.0
		cons[i] = Constraint{A: Ai, B: 1.0}
	}

	var sdpRes Result
	var sdpSolPtr *SDPSolution
	if req.Direction != "" {
		sol, err := SolveSDPPrimalDual(SDPProblem{
			Dimension:   n,
			C:           C,
			Constraints: cons,
			Direction:   req.Direction,
			Tolerance:   1e-10,
		})
		if err != nil {
			return MaxCutResult{}, err
		}
		sdpSolPtr = &sol
		sdpRes = Result{
			Converged:              sol.Converged,
			Iterations:             sol.Iterations,
			X:                      sol.X,
			Y:                      sol.Y,
			Z:                      sol.Z,
			PrimalObjective:        sol.PrimalObjective,
			DualObjective:          sol.DualObjective,
			DualityGap:             sol.DualityGap,
			PrimalResidualNorm:     sol.PrimalResidualNorm,
			DualResidualNorm:       sol.DualResidualNorm,
			MinEigenvalueX:         sol.MinEigenvalueX,
			MinEigenvalueZ:         sol.MinEigenvalueZ,
			PrimalFeasibleVerified: sol.RelativePrimalRes <= 1e-7,
			DualFeasibleVerified:   sol.RelativeDualRes <= 1e-7,
			PSDConeVerified:        sol.MinEigenvalueX >= -1e-8 && sol.MinEigenvalueZ >= -1e-8,
			ZeroDualityGapVerified: sol.RelativeDualityGap <= 1e-7,
		}
	} else {
		var err error
		sdpRes, err = Solve(Problem{
			Dimension:   n,
			C:           C,
			Constraints: cons,
			Tolerance:   1e-9,
		})
		if err != nil {
			return MaxCutResult{}, err
		}
	}
	sdpBound := -sdpRes.PrimalObjective
	expGW := ExpectedGoemansWilliamsonCut(sdpRes.X, req.Edges)

	// Factor X + eps*I = L * L^T so rows of L are unit Gram vectors v_i in R^n
	L := choleskyClipped(sdpRes.X)
	trials := req.RoundingTrials
	if trials <= 0 {
		trials = 64
	}
	rng := req.Seed
	if rng == 0 {
		rng = 0x9E3779B97F4A7C15
	}

	evalCut := func(signs []int) float64 {
		tot := 0.0
		for _, e := range req.Edges {
			if signs[e.U] != signs[e.V] {
				tot += e.W
			}
		}
		return tot
	}

	bestCut := -1.0
	bestSigns := make([]int, n)
	rvec := make([]float64, n)
	cand := make([]int, n)
	for t := 0; t < trials; t++ {
		for j := 0; j < n; j++ {
			rvec[j] = nextStandardNormal(&rng)
		}
		for i := 0; i < n; i++ {
			dot := 0.0
			for j := 0; j < n; j++ {
				dot += L[i][j] * rvec[j]
			}
			if dot >= 0 {
				cand[i] = 1
			} else {
				cand[i] = -1
			}
		}
		val := evalCut(cand)
		if val > bestCut {
			bestCut = val
			copy(bestSigns, cand)
		}
	}

	exactOpt := bestCut
	if n <= 18 {
		limit := 1 << (n - 1)
		brute := make([]int, n)
		brute[0] = 1
		for mask := 0; mask < limit; mask++ {
			for i := 1; i < n; i++ {
				if (mask>>(i-1))&1 == 1 {
					brute[i] = 1
				} else {
					brute[i] = -1
				}
			}
			if v := evalCut(brute); v > exactOpt {
				exactOpt = v
			}
		}
	}

	ratio := 1.0
	if sdpBound > 1e-12 {
		ratio = bestCut / sdpBound
	}

	return MaxCutResult{
		SDPResult:          sdpRes,
		SDPSolution:        sdpSolPtr,
		SDPRelaxationBound: sdpBound,
		ExpectedGWCutValue: expGW,
		RoundedCutValue:    bestCut,
		RoundedPartition:   bestSigns,
		ExactMaxCutValue:   exactOpt,
		ApproximationRatio: ratio,
		GWBoundVerified:    ratio >= 0.87856-1e-6,
		UpperBoundValid:    sdpBound+1e-6 >= exactOpt && exactOpt+1e-9 >= bestCut,
	}, nil
}

// ============================================================================
// László Lovász Theta Number theta(G)
// ============================================================================

// LovaszThetaResult reports Lovász's semidefinite sandwich number theta(G).
type LovaszThetaResult struct {
	Theta                  float64 `json:"theta"`
	SDPResult              Result  `json:"sdp_result"`
	SandwichCertificateOK  bool    `json:"sandwich_certificate_ok"`
}

// ComputeLovaszTheta computes Lovász's theta(G) = max <J, X> s.t. tr(X) = 1,
// X_{uv} + X_{vu} = 0 for all edges {u, v} in E(G), X >= 0 (PSD).
func ComputeLovaszTheta(numVertices int, edges [][2]int) (LovaszThetaResult, error) {
	n := numVertices
	if n <= 0 {
		return LovaszThetaResult{}, errors.New("sdp: LovaszTheta numVertices must be >= 1")
	}
	negJ := make([][]float64, n)
	eye := make([][]float64, n)
	for i := 0; i < n; i++ {
		negJ[i] = make([]float64, n)
		eye[i] = make([]float64, n)
		eye[i][i] = 1.0
		for j := 0; j < n; j++ {
			negJ[i][j] = -1.0
		}
	}
	cons := []Constraint{{A: eye, B: 1.0}}
	type uv struct{ a, b int }
	seen := make(map[uv]bool)
	for _, e := range edges {
		a, b := e[0], e[1]
		if a < 0 || a >= n || b < 0 || b >= n || a == b {
			continue
		}
		if a > b {
			a, b = b, a
		}
		if seen[uv{a, b}] {
			continue
		}
		seen[uv{a, b}] = true
		Ai := make([][]float64, n)
		for r := 0; r < n; r++ {
			Ai[r] = make([]float64, n)
		}
		Ai[a][b] = 0.5
		Ai[b][a] = 0.5
		cons = append(cons, Constraint{A: Ai, B: 0.0})
	}
	res, err := Solve(Problem{
		Dimension:   n,
		C:           negJ,
		Constraints: cons,
		Tolerance:   1e-10,
	})
	if err != nil {
		return LovaszThetaResult{}, err
	}
	theta := -res.PrimalObjective
	return LovaszThetaResult{
		Theta:                 theta,
		SDPResult:             res,
		SandwichCertificateOK: res.Converged && res.PSDConeVerified && res.ZeroDualityGapVerified && theta >= 1.0-1e-7,
	}, nil
}

// BuildPentagonC5MaxCutBenchmark returns the iconic 5-cycle C_5 MAX-CUT benchmark,
// where ExactMaxCut = 4 and the Goemans-Williamson SDP relaxation achieves
// (25 + 5*sqrt(5))/8 = 4.5225424859..., attaining the tight 0.88445 C_5 ratio!
func BuildPentagonC5MaxCutBenchmark() MaxCutRequest {
	return MaxCutRequest{
		NumVertices: 5,
		Edges: []WeightedEdge{
			{U: 0, V: 1, W: 1},
			{U: 1, V: 2, W: 1},
			{U: 2, V: 3, W: 1},
			{U: 3, V: 4, W: 1},
			{U: 4, V: 0, W: 1},
		},
		RoundingTrials: 64,
		Seed:           42,
	}
}

// BuildPetersenMaxCutBenchmark returns the 10-vertex, 15-edge Petersen graph MAX-CUT benchmark
// (ExactMaxCut = 12, SDP relaxation = 12.5).
func BuildPetersenMaxCutBenchmark() MaxCutRequest {
	pairs := [][2]int{
		{0, 1}, {1, 2}, {2, 3}, {3, 4}, {4, 0},
		{0, 5}, {1, 6}, {2, 7}, {3, 8}, {4, 9},
		{5, 7}, {7, 9}, {9, 6}, {6, 8}, {8, 5},
	}
	edges := make([]WeightedEdge, len(pairs))
	for i, p := range pairs {
		edges[i] = WeightedEdge{U: p[0], V: p[1], W: 1.0}
	}
	return MaxCutRequest{NumVertices: 10, Edges: edges, RoundingTrials: 64, Seed: 2026}
}

// ============================================================================
// Dense Symmetric Positive-Definite & Eigenvalue Linear Algebra Helpers
// ============================================================================

func symmetrizeCheck(n int, m [][]float64, name string) ([][]float64, error) {
	if len(m) != n {
		return nil, fmt.Errorf("sdp: %s has %d rows, want %d", name, len(m), n)
	}
	out := make([][]float64, n)
	for i := 0; i < n; i++ {
		if len(m[i]) != n {
			return nil, fmt.Errorf("sdp: %s row %d has length %d, want %d", name, i, len(m[i]), n)
		}
		out[i] = make([]float64, n)
	}
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			out[i][j] = 0.5 * (m[i][j] + m[j][i])
		}
	}
	return out, nil
}

func symmetrize(m [][]float64) [][]float64 {
	n := len(m)
	out := make([][]float64, n)
	for i := 0; i < n; i++ {
		out[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			out[i][j] = 0.5 * (m[i][j] + m[j][i])
		}
	}
	return out
}

func eyeScaled(n int, alpha float64) [][]float64 {
	out := make([][]float64, n)
	for i := 0; i < n; i++ {
		out[i] = make([]float64, n)
		out[i][i] = alpha
	}
	return out
}

func cloneMat(a [][]float64) [][]float64 {
	n := len(a)
	out := make([][]float64, n)
	for i := 0; i < n; i++ {
		out[i] = append([]float64(nil), a[i]...)
	}
	return out
}

func matScale(a [][]float64, s float64) [][]float64 {
	n := len(a)
	out := make([][]float64, n)
	for i := 0; i < n; i++ {
		out[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			out[i][j] = a[i][j] * s
		}
	}
	return out
}

func matAddScaled(a, b [][]float64, s float64) [][]float64 {
	n := len(a)
	out := make([][]float64, n)
	for i := 0; i < n; i++ {
		out[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			out[i][j] = a[i][j] + s*b[i][j]
		}
	}
	return out
}

func matAddScaledInPlace(dst, b [][]float64, s float64) {
	for i := range dst {
		for j := range dst[i] {
			dst[i][j] += s * b[i][j]
		}
	}
}

func matInner(a, b [][]float64) float64 {
	sum := 0.0
	for i := range a {
		for j := range a[i] {
			sum += a[i][j] * b[i][j]
		}
	}
	return sum
}

// matTraceProd computes tr(A * B) = sum_{i,j} A_{ij} * B_{ji}.
func matTraceProd(a, b [][]float64) float64 {
	n := len(a)
	sum := 0.0
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			sum += a[i][j] * b[j][i]
		}
	}
	return sum
}

func matFrobNorm(a [][]float64) float64 {
	return math.Sqrt(matInner(a, a))
}

func vecDot(a, b []float64) float64 {
	s := 0.0
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func matMul(a, b [][]float64) [][]float64 {
	n := len(a)
	out := make([][]float64, n)
	for i := 0; i < n; i++ {
		out[i] = make([]float64, n)
		for k := 0; k < n; k++ {
			aik := a[i][k]
			if aik == 0 {
				continue
			}
			for j := 0; j < n; j++ {
				out[i][j] += aik * b[k][j]
			}
		}
	}
	return out
}

func choleskySPD(a [][]float64, reg float64) ([][]float64, bool) {
	n := len(a)
	l := make([][]float64, n)
	for i := 0; i < n; i++ {
		l[i] = make([]float64, n)
	}
	for i := 0; i < n; i++ {
		for j := 0; j <= i; j++ {
			s := a[i][j]
			if i == j {
				s += reg
			}
			for k := 0; k < j; k++ {
				s -= l[i][k] * l[j][k]
			}
			if i == j {
				if s <= 1e-30 || math.IsNaN(s) {
					return nil, false
				}
				l[i][j] = math.Sqrt(s)
			} else {
				l[i][j] = s / l[j][j]
			}
		}
	}
	return l, true
}

func choleskyClipped(a [][]float64) [][]float64 {
	for _, reg := range []float64{0, 1e-12, 1e-9, 1e-6} {
		if l, ok := choleskySPD(a, reg); ok {
			return l
		}
	}
	return eyeScaled(len(a), 1.0)
}

func solveCholesky(l [][]float64, rhs []float64) []float64 {
	n := len(l)
	z := make([]float64, n)
	for i := 0; i < n; i++ {
		s := rhs[i]
		for k := 0; k < i; k++ {
			s -= l[i][k] * z[k]
		}
		z[i] = s / l[i][i]
	}
	x := make([]float64, n)
	for i := n - 1; i >= 0; i-- {
		s := z[i]
		for k := i + 1; k < n; k++ {
			s -= l[k][i] * x[k]
		}
		x[i] = s / l[i][i]
	}
	return x
}

func solveSPDReg(m [][]float64, rhs []float64) ([]float64, bool) {
	for _, reg := range []float64{0, 1e-13, 1e-10, 1e-7} {
		if l, ok := choleskySPD(m, reg); ok {
			return solveCholesky(l, rhs), true
		}
	}
	return nil, false
}

func invertSPD(a [][]float64) ([][]float64, bool) {
	l, ok := choleskySPD(a, 0)
	if !ok {
		l, ok = choleskySPD(a, 1e-13)
		if !ok {
			return nil, false
		}
	}
	n := len(a)
	inv := make([][]float64, n)
	for i := 0; i < n; i++ {
		inv[i] = make([]float64, n)
	}
	e := make([]float64, n)
	for col := 0; col < n; col++ {
		e[col] = 1.0
		sol := solveCholesky(l, e)
		e[col] = 0.0
		for row := 0; row < n; row++ {
			inv[row][col] = sol[row]
		}
	}
	return symmetrize(inv), true
}

// maxStepToBoundary returns min(1.0, tau * (-1 / lambda_min(L^{-1} dW L^{-T}))) so W + alpha*dW > 0.
func maxStepToBoundary(W, dW [][]float64, tau float64) float64 {
	L, ok := choleskySPD(W, 0)
	if !ok {
		return 0.0
	}
	n := len(W)
	// Compute Linv: solve L * col = e_j
	Linv := make([][]float64, n)
	for i := 0; i < n; i++ {
		Linv[i] = make([]float64, n)
	}
	for j := 0; j < n; j++ {
		for i := j; i < n; i++ {
			s := 0.0
			if i == j {
				s = 1.0
			}
			for k := j; k < i; k++ {
				s -= L[i][k] * Linv[k][j]
			}
			Linv[i][j] = s / L[i][i]
		}
	}
	// S = Linv * dW * Linv^T
	tmp := matMul(Linv, dW)
	LinvT := make([][]float64, n)
	for i := 0; i < n; i++ {
		LinvT[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			LinvT[i][j] = Linv[j][i]
		}
	}
	S := symmetrize(matMul(tmp, LinvT))
	eigs := jacobiEigenvalues(S)
	minEig := 0.0
	for _, ev := range eigs {
		if ev < minEig {
			minEig = ev
		}
	}
	if minEig >= -1e-15 {
		return 1.0
	}
	alphaMax := -1.0 / minEig
	if tau*alphaMax < 1.0 {
		return tau * alphaMax
	}
	return 1.0
}

func jacobiEigenvalues(a [][]float64) []float64 {
	n := len(a)
	d := cloneMat(a)
	for sweep := 0; sweep < 60; sweep++ {
		maxOff := 0.0
		for p := 0; p < n; p++ {
			for q := p + 1; q < n; q++ {
				if math.Abs(d[p][q]) > maxOff {
					maxOff = math.Abs(d[p][q])
				}
			}
		}
		if maxOff < 1e-14 {
			break
		}
		for p := 0; p < n; p++ {
			for q := p + 1; q < n; q++ {
				apq := d[p][q]
				if math.Abs(apq) < 1e-15 {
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
				dpp := d[p][p]
				dqq := d[q][q]
				d[p][p] = dpp - t*apq
				d[q][q] = dqq + t*apq
				d[p][q] = 0.0
				d[q][p] = 0.0
				for r := 0; r < n; r++ {
					if r == p || r == q {
						continue
					}
					drp, drq := d[r][p], d[r][q]
					d[r][p] = c*drp - s*drq
					d[p][r] = d[r][p]
					d[r][q] = s*drp + c*drq
					d[q][r] = d[r][q]
				}
			}
		}
	}
	eigs := make([]float64, n)
	for i := 0; i < n; i++ {
		eigs[i] = d[i][i]
	}
	return eigs
}

func nextUniform01(state *uint64) float64 {
	*state += 0x9E3779B97F4A7C15
	z := *state
	z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
	z = (z ^ (z >> 27)) * 0x94D049BB133111EB
	z = z ^ (z >> 31)
	return (float64(z>>11) + 0.5) / float64(uint64(1)<<53)
}

func nextStandardNormal(state *uint64) float64 {
	u1 := nextUniform01(state)
	u2 := nextUniform01(state)
	return math.Sqrt(-2.0*math.Log(u1)) * math.Cos(2.0*math.Pi*u2)
}
