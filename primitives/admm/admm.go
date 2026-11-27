package admm

import (
	"fmt"
	"math"
)

// ADMMRequest configures an Alternating Direction Method of Multipliers (ADMM) solve:
//   Mode "lasso": min_x (1/2)||A x - b||_2^2 + lambda * ||x||_1   (s.t. x - z = 0)
//   Mode "tv":    min_x (1/2)||x - b||_2^2   + lambda * ||D x||_1 (s.t. D x - z = 0, where (Dx)_i = x_{i+1} - x_i)
type ADMMRequest struct {
	Mode          string      `json:"mode"`           // "lasso" (default) or "tv"
	A             [][]float64 `json:"a,omitempty"`    // M x N design matrix (required for "lasso"; defaults to I for "tv")
	B             []float64   `json:"b"`              // Observation vector (length M for "lasso", length N for "tv")
	Lambda        float64     `json:"lambda"`         // L1 / TV regularization weight > 0
	Rho           float64     `json:"rho,omitempty"`  // Initial augmented Lagrangian penalty parameter > 0 (default 1.0)
	MaxIterations int         `json:"max_iterations"` // Default 500
	AbsTol        float64     `json:"abs_tol"`        // Default 1e-6
	RelTol        float64     `json:"rel_tol"`        // Default 1e-4
}

// ADMMResult reports the primal solution x, consensus/difference variable z, scaled dual u,
// primal/dual residuals, objective value, and KKT subdifferential optimality verifications.
type ADMMResult struct {
	Mode                              string    `json:"mode"`
	Dimension                         int       `json:"dimension"`
	Iterations                        int       `json:"iterations"`
	X                                 []float64 `json:"x"`
	Z                                 []float64 `json:"z"`
	DualU                             []float64 `json:"dual_u"`
	FinalRho                          float64   `json:"final_rho"`
	InitialObjective                  float64   `json:"initial_objective"`
	FinalObjective                    float64   `json:"final_objective"`
	PrimalResidualNorm                float64   `json:"primal_residual_norm"`
	DualResidualNorm                  float64   `json:"dual_residual_norm"`
	MaxKKTSubgradientViolation        float64   `json:"max_kkt_subgradient_violation"`
	NonZeroSupportCount               int       `json:"non_zero_support_count"`
	InitialTotalVariation             float64   `json:"initial_total_variation"`
	FinalTotalVariation               float64   `json:"final_total_variation"`
	PrimalDualResidualConverged       bool      `json:"primal_dual_residual_converged"`
	SubdifferentialKKTVerified        bool      `json:"subdifferential_kkt_verified"`
	ObjectiveDescentVerified          bool      `json:"objective_descent_verified"`
	SparsityOrTVRegularizationVerified bool     `json:"sparsity_or_tv_regularization_verified"`
}

func softThreshold(v, kappa float64) float64 {
	if v > kappa {
		return v - kappa
	}
	if v < -kappa {
		return v + kappa
	}
	return 0.0
}

func solveLinearSystemGaussian(mat [][]float64, rhs []float64) ([]float64, error) {
	n := len(rhs)
	aug := make([][]float64, n)
	for i := 0; i < n; i++ {
		aug[i] = make([]float64, n+1)
		copy(aug[i][:n], mat[i])
		aug[i][n] = rhs[i]
	}
	for col := 0; col < n; col++ {
		pivot := col
		maxAbs := math.Abs(aug[col][col])
		for row := col + 1; row < n; row++ {
			if a := math.Abs(aug[row][col]); a > maxAbs {
				maxAbs = a
				pivot = row
			}
		}
		if maxAbs < 1e-14 {
			return nil, fmt.Errorf("admm: singular linear system at column %d", col)
		}
		if pivot != col {
			aug[col], aug[pivot] = aug[pivot], aug[col]
		}
		diag := aug[col][col]
		for j := col; j <= n; j++ {
			aug[col][j] /= diag
		}
		for row := 0; row < n; row++ {
			if row == col {
				continue
			}
			f := aug[row][col]
			if f == 0 {
				continue
			}
			for j := col; j <= n; j++ {
				aug[row][j] -= f * aug[col][j]
			}
		}
	}
	sol := make([]float64, n)
	for i := 0; i < n; i++ {
		sol[i] = aug[i][n]
	}
	return sol, nil
}

// SolveADMM executes Boyd's Alternating Direction Method of Multipliers with adaptive penalty scaling.
func SolveADMM(req ADMMRequest) (ADMMResult, error) {
	mode := req.Mode
	if mode == "" {
		mode = "lasso"
	}
	if mode != "lasso" && mode != "tv" {
		return ADMMResult{}, fmt.Errorf("admm: unsupported mode %q (want lasso or tv)", mode)
	}
	if req.Lambda <= 0 || math.IsNaN(req.Lambda) {
		return ADMMResult{}, fmt.Errorf("admm: lambda must be > 0")
	}
	if len(req.B) < 2 {
		return ADMMResult{}, fmt.Errorf("admm: observation vector b must have length >= 2")
	}
	rho := req.Rho
	if rho <= 0 {
		rho = 1.0
	}
	maxIter := req.MaxIterations
	if maxIter <= 0 {
		maxIter = 500
	}
	absTol := req.AbsTol
	if absTol <= 0 {
		absTol = 1e-6
	}
	relTol := req.RelTol
	if relTol <= 0 {
		relTol = 1e-4
	}

	var m, n, p int
	var A [][]float64
	var D [][]float64
	b := req.B

	if mode == "lasso" {
		m = len(req.A)
		if m == 0 || m != len(b) {
			return ADMMResult{}, fmt.Errorf("admm: lasso mode requires matrix A with len(A)==len(b)")
		}
		n = len(req.A[0])
		if n < 1 {
			return ADMMResult{}, fmt.Errorf("admm: matrix A must have >= 1 column")
		}
		for i := 0; i < m; i++ {
			if len(req.A[i]) != n {
				return ADMMResult{}, fmt.Errorf("admm: ragged matrix A at row %d", i)
			}
		}
		A = req.A
		p = n
		D = make([][]float64, n)
		for i := 0; i < n; i++ {
			D[i] = make([]float64, n)
			D[i][i] = 1.0
		}
	} else {
		// mode == "tv": A = I_n, D is (n-1) x n forward difference matrix
		n = len(b)
		m = n
		p = n - 1
		A = make([][]float64, n)
		for i := 0; i < n; i++ {
			A[i] = make([]float64, n)
			A[i][i] = 1.0
		}
		D = make([][]float64, p)
		for i := 0; i < p; i++ {
			D[i] = make([]float64, n)
			D[i][i] = -1.0
			D[i][i+1] = 1.0
		}
	}

	// Precompute AtA (n x n), DtD (n x n), and Atb (n)
	AtA := make([][]float64, n)
	DtD := make([][]float64, n)
	Atb := make([]float64, n)
	for i := 0; i < n; i++ {
		AtA[i] = make([]float64, n)
		DtD[i] = make([]float64, n)
		for k := 0; k < m; k++ {
			Atb[i] += A[k][i] * b[k]
		}
		for j := 0; j < n; j++ {
			sumA := 0.0
			for k := 0; k < m; k++ {
				sumA += A[k][i] * A[k][j]
			}
			AtA[i][j] = sumA

			sumD := 0.0
			for k := 0; k < p; k++ {
				sumD += D[k][i] * D[k][j]
			}
			DtD[i][j] = sumD
		}
	}

	evalObjective := func(xVec []float64) float64 {
		loss := 0.0
		for i := 0; i < m; i++ {
			ax := 0.0
			for j := 0; j < n; j++ {
				ax += A[i][j] * xVec[j]
			}
			diff := ax - b[i]
			loss += 0.5 * diff * diff
		}
		reg := 0.0
		for k := 0; k < p; k++ {
			dx := 0.0
			for j := 0; j < n; j++ {
				dx += D[k][j] * xVec[j]
			}
			reg += math.Abs(dx)
		}
		return loss + req.Lambda*reg
	}

	evalTV := func(vec []float64) float64 {
		tv := 0.0
		for i := 0; i+1 < len(vec); i++ {
			tv += math.Abs(vec[i+1] - vec[i])
		}
		return tv
	}

	x := make([]float64, n)
	z := make([]float64, p)
	zPrev := make([]float64, p)
	u := make([]float64, p)
	Dx := make([]float64, p)

	initialObj := evalObjective(x)
	initialTV := evalTV(b)

	var rNorm, sNorm float64
	converged := false
	itersUsed := 0

	sysMat := make([][]float64, n)
	for i := 0; i < n; i++ {
		sysMat[i] = make([]float64, n)
	}
	rhs := make([]float64, n)

	for iter := 1; iter <= maxIter; iter++ {
		itersUsed = iter
		copy(zPrev, z)

		// 1. x-update: solve (AtA + rho * DtD) x = Atb + rho * D^T (z - u)
		for i := 0; i < n; i++ {
			for j := 0; j < n; j++ {
				sysMat[i][j] = AtA[i][j] + rho*DtD[i][j]
			}
			dtzu := 0.0
			for k := 0; k < p; k++ {
				dtzu += D[k][i] * (z[k] - u[k])
			}
			rhs[i] = Atb[i] + rho*dtzu
		}
		nextX, err := solveLinearSystemGaussian(sysMat, rhs)
		if err != nil {
			return ADMMResult{}, err
		}
		x = nextX

		// Compute Dx = D * x
		dxNormSq := 0.0
		zNormSq := 0.0
		for k := 0; k < p; k++ {
			sum := 0.0
			for j := 0; j < n; j++ {
				sum += D[k][j] * x[j]
			}
			Dx[k] = sum
			dxNormSq += sum * sum
		}

		// 2. z-update with over-relaxation alpha = 1.0: z = S_{lambda/rho}(Dx + u)
		kappa := req.Lambda / rho
		for k := 0; k < p; k++ {
			z[k] = softThreshold(Dx[k]+u[k], kappa)
			zNormSq += z[k] * z[k]
		}

		// 3. u-update: u = u + Dx - z, and primal residual r = Dx - z
		rSq := 0.0
		for k := 0; k < p; k++ {
			rk := Dx[k] - z[k]
			rSq += rk * rk
			u[k] += rk
		}
		rNorm = math.Sqrt(rSq)

		// Dual residual s = rho * D^T (z - zPrev)
		sSq := 0.0
		dtuNormSq := 0.0
		for i := 0; i < n; i++ {
			si := 0.0
			ui := 0.0
			for k := 0; k < p; k++ {
				si += rho * D[k][i] * (z[k] - zPrev[k])
				ui += rho * D[k][i] * u[k]
			}
			sSq += si * si
			dtuNormSq += ui * ui
		}
		sNorm = math.Sqrt(sSq)

		epsPri := math.Sqrt(float64(p))*absTol + relTol*math.Max(math.Sqrt(dxNormSq), math.Sqrt(zNormSq))
		epsDual := math.Sqrt(float64(n))*absTol + relTol*math.Sqrt(dtuNormSq)

		if rNorm <= epsPri && sNorm <= epsDual {
			converged = true
			break
		}

		// Boyd's adaptive penalty parameter update
		if rNorm > 10.0*sNorm {
			rho *= 2.0
			for k := 0; k < p; k++ {
				u[k] *= 0.5
			}
		} else if sNorm > 10.0*rNorm {
			rho *= 0.5
			for k := 0; k < p; k++ {
				u[k] *= 2.0
			}
		}
	}

	// Polish x onto exact consensus z when in Lasso mode so small thresholding noise is zeroed
	outX := make([]float64, n)
	if mode == "lasso" {
		copy(outX, z)
	} else {
		copy(outX, x)
	}
	finalObj := evalObjective(outX)
	finalTV := evalTV(outX)

	// Count non-zero support of z
	nnz := 0
	for k := 0; k < p; k++ {
		if math.Abs(z[k]) > 1e-6 {
			nnz++
		}
	}

	// Verify KKT subdifferential optimality:
	// Grad f(x) = A^T (A x - b).
	// By ADMM stationarity: A^T (A x - b) + D^T y = 0 where y_k = rho * u_k, and y_k \in \lambda \partial |z_k|.
	// Specifically, |y_k| <= \lambda + tol, and if |z_k| > 1e-5 then |y_k - \lambda sign(z_k)| <= tol.
	maxKKTViol := 0.0
	for i := 0; i < n; i++ {
		// Check primal stationarity residual: (AtA x - Atb)_i + (D^T (rho * u))_i
		gradFi := -Atb[i]
		for j := 0; j < n; j++ {
			gradFi += AtA[i][j] * x[j]
		}
		dty := 0.0
		for k := 0; k < p; k++ {
			dty += D[k][i] * (rho * u[k])
		}
		viol := math.Abs(gradFi + dty)
		if viol > maxKKTViol {
			maxKKTViol = viol
		}
	}
	if mode == "lasso" {
		for j := 0; j < n; j++ {
			gradFj := -Atb[j]
			for c := 0; c < n; c++ {
				gradFj += AtA[j][c] * outX[c]
			}
			if math.Abs(outX[j]) > 1e-5 {
				sgn := 1.0
				if outX[j] < 0 {
					sgn = -1.0
				}
				v := math.Abs(gradFj + req.Lambda*sgn)
				if v > maxKKTViol {
					maxKKTViol = v
				}
			} else {
				v := math.Max(0, math.Abs(gradFj)-req.Lambda)
				if v > maxKKTViol {
					maxKKTViol = v
				}
			}
		}
	}

	kktOK := maxKKTViol <= 5e-2
	descentOK := finalObj <= initialObj+1e-9
	regOK := false
	if mode == "lasso" {
		regOK = nnz < n
	} else {
		regOK = finalTV < initialTV
	}

	return ADMMResult{
		Mode:                              mode,
		Dimension:                         n,
		Iterations:                        itersUsed,
		X:                                 outX,
		Z:                                 z,
		DualU:                             u,
		FinalRho:                          rho,
		InitialObjective:                  initialObj,
		FinalObjective:                    finalObj,
		PrimalResidualNorm:                rNorm,
		DualResidualNorm:                  sNorm,
		MaxKKTSubgradientViolation:        maxKKTViol,
		NonZeroSupportCount:               nnz,
		InitialTotalVariation:             initialTV,
		FinalTotalVariation:               finalTV,
		PrimalDualResidualConverged:       converged,
		SubdifferentialKKTVerified:        kktOK,
		ObjectiveDescentVerified:          descentOK,
		SparsityOrTVRegularizationVerified: regOK,
	}, nil
}
