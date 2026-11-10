package opt

import (
	"fmt"
	"math"
)

// OptADMMLassoReport summarizes a Boyd ADMM Lasso L1 optimization in primitives/opt.
type OptADMMLassoReport struct {
	Dimension                  int       `json:"dimension"`
	Iterations                 int       `json:"iterations"`
	X                          []float64 `json:"x"`
	FinalRho                   float64   `json:"final_rho"`
	InitialObjective           float64   `json:"initial_objective"`
	FinalObjective             float64   `json:"final_objective"`
	PrimalResidualNorm         float64   `json:"primal_residual_norm"`
	DualResidualNorm           float64   `json:"dual_residual_norm"`
	MaxKKTSubgradientViolation float64   `json:"max_kkt_subgradient_violation"`
	NonZeroSupportCount        int       `json:"non_zero_support_count"`
	PrimalDualResidualConverged bool     `json:"primal_dual_residual_converged"`
	SubdifferentialKKTVerified  bool     `json:"subdifferential_kkt_verified"`
	ObjectiveDescentVerified    bool     `json:"objective_descent_verified"`
}

func optSoftThreshold(v, kappa float64) float64 {
	if v > kappa {
		return v - kappa
	}
	if v < -kappa {
		return v + kappa
	}
	return 0.0
}

func optSolveLinearGaussian(mat [][]float64, rhs []float64) ([]float64, error) {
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
			return nil, fmt.Errorf("opt: singular linear system at column %d", col)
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

// SolveLassoADMM solves min_x (1/2)||A x - b||_2^2 + lambda * ||x||_1 inside primitives/opt
// using Boyd's Alternating Direction Method of Multipliers with adaptive penalty scaling.
func SolveLassoADMM(A [][]float64, b []float64, lambda float64, maxIterations int) (OptADMMLassoReport, error) {
	m := len(A)
	if m == 0 || m != len(b) || lambda <= 0 {
		return OptADMMLassoReport{}, fmt.Errorf("opt: invalid Lasso inputs")
	}
	n := len(A[0])
	if n == 0 {
		return OptADMMLassoReport{}, fmt.Errorf("opt: empty columns in A")
	}
	for i := 0; i < m; i++ {
		if len(A[i]) != n {
			return OptADMMLassoReport{}, fmt.Errorf("opt: ragged row %d", i)
		}
	}
	if maxIterations <= 0 {
		maxIterations = 500
	}

	AtA := make([][]float64, n)
	Atb := make([]float64, n)
	for i := 0; i < n; i++ {
		AtA[i] = make([]float64, n)
		for k := 0; k < m; k++ {
			Atb[i] += A[k][i] * b[k]
		}
		for j := 0; j < n; j++ {
			sum := 0.0
			for k := 0; k < m; k++ {
				sum += A[k][i] * A[k][j]
			}
			AtA[i][j] = sum
		}
	}

	evalObj := func(xVec []float64) float64 {
		loss := 0.0
		for i := 0; i < m; i++ {
			ax := 0.0
			for j := 0; j < n; j++ {
				ax += A[i][j] * xVec[j]
			}
			d := ax - b[i]
			loss += 0.5 * d * d
		}
		reg := 0.0
		for j := 0; j < n; j++ {
			reg += math.Abs(xVec[j])
		}
		return loss + lambda*reg
	}

	x := make([]float64, n)
	z := make([]float64, n)
	zPrev := make([]float64, n)
	u := make([]float64, n)
	rho := 1.0
	const absTol = 1e-7
	const relTol = 1e-5

	initObj := evalObj(x)
	sysMat := make([][]float64, n)
	for i := 0; i < n; i++ {
		sysMat[i] = make([]float64, n)
	}
	rhs := make([]float64, n)

	var rNorm, sNorm float64
	converged := false
	iters := 0
	for iter := 1; iter <= maxIterations; iter++ {
		iters = iter
		copy(zPrev, z)
		for i := 0; i < n; i++ {
			for j := 0; j < n; j++ {
				sysMat[i][j] = AtA[i][j]
				if i == j {
					sysMat[i][j] += rho
				}
			}
			rhs[i] = Atb[i] + rho*(z[i]-u[i])
		}
		nextX, err := optSolveLinearGaussian(sysMat, rhs)
		if err != nil {
			return OptADMMLassoReport{}, err
		}
		x = nextX

		xNormSq, zNormSq, rSq, sSq, uNormSq := 0.0, 0.0, 0.0, 0.0, 0.0
		kappa := lambda / rho
		for i := 0; i < n; i++ {
			xNormSq += x[i] * x[i]
			z[i] = optSoftThreshold(x[i]+u[i], kappa)
			zNormSq += z[i] * z[i]
			ri := x[i] - z[i]
			rSq += ri * ri
			u[i] += ri
			si := rho * (z[i] - zPrev[i])
			sSq += si * si
			ui := rho * u[i]
			uNormSq += ui * ui
		}
		rNorm = math.Sqrt(rSq)
		sNorm = math.Sqrt(sSq)
		epsPri := math.Sqrt(float64(n))*absTol + relTol*math.Max(math.Sqrt(xNormSq), math.Sqrt(zNormSq))
		epsDual := math.Sqrt(float64(n))*absTol + relTol*math.Sqrt(uNormSq)
		if rNorm <= epsPri && sNorm <= epsDual {
			converged = true
			break
		}
		if rNorm > 10.0*sNorm {
			rho *= 2.0
			for i := 0; i < n; i++ {
				u[i] *= 0.5
			}
		} else if sNorm > 10.0*rNorm {
			rho *= 0.5
			for i := 0; i < n; i++ {
				u[i] *= 2.0
			}
		}
	}

	outX := append([]float64(nil), z...)
	finalObj := evalObj(outX)
	nnz := 0
	maxViol := 0.0
	for j := 0; j < n; j++ {
		if math.Abs(outX[j]) > 1e-6 {
			nnz++
		}
		gradFj := -Atb[j]
		for c := 0; c < n; c++ {
			gradFj += AtA[j][c] * outX[c]
		}
		if math.Abs(outX[j]) > 1e-5 {
			sgn := 1.0
			if outX[j] < 0 {
				sgn = -1.0
			}
			v := math.Abs(gradFj + lambda*sgn)
			if v > maxViol {
				maxViol = v
			}
		} else {
			v := math.Max(0, math.Abs(gradFj)-lambda)
			if v > maxViol {
				maxViol = v
			}
		}
	}

	return OptADMMLassoReport{
		Dimension:                   n,
		Iterations:                  iters,
		X:                           outX,
		FinalRho:                    rho,
		InitialObjective:            initObj,
		FinalObjective:              finalObj,
		PrimalResidualNorm:          rNorm,
		DualResidualNorm:            sNorm,
		MaxKKTSubgradientViolation:  maxViol,
		NonZeroSupportCount:         nnz,
		PrimalDualResidualConverged: converged,
		SubdifferentialKKTVerified:  maxViol <= 5e-2,
		ObjectiveDescentVerified:    finalObj <= initObj+1e-9,
	}, nil
}
