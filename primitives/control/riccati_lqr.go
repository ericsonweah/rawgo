package control

import "math"

// ContinuousCARELQRReport summarizes Roberts Hamiltonian Matrix Sign-Function CARE synthesis
// and closed-loop Hurwitz stability inside primitives/control.
type ContinuousCARELQRReport struct {
	StateDim                    int         `json:"state_dim"`
	InputDim                    int         `json:"input_dim"`
	Iterations                  int         `json:"iterations"`
	SolutionX                   [][]float64 `json:"solution_x"`
	OptimalGainK                [][]float64 `json:"optimal_gain_k"`
	ClosedLoopMatrix            [][]float64 `json:"closed_loop_matrix"`
	RiccatiResidualFrobenius    float64     `json:"riccati_residual_frobenius"`
	RiccatiResidualVerified     bool        `json:"riccati_residual_verified"`
	ClosedLoopHurwitzVerified   bool        `json:"closed_loop_hurwitz_verified"`
}

func riccatiFrobNorm(a [][]float64) float64 {
	var s float64
	for i := range a {
		for _, v := range a[i] {
			s += v * v
		}
	}
	return math.Sqrt(s)
}

func riccatiSymmetrize(a [][]float64) [][]float64 {
	n := len(a)
	out := make([][]float64, n)
	for i := 0; i < n; i++ {
		out[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			out[i][j] = 0.5 * (a[i][j] + a[j][i])
		}
	}
	return out
}

// SolveInfiniteHorizonLQRCARE solves the Continuous-Time Algebraic Riccati Equation
// A^T X + X A - X B R^-1 B^T X + Q = 0 via Roberts' scaled Hamiltonian matrix sign iteration
// inside primitives/control (zero sibling imports).
func SolveInfiniteHorizonLQRCARE(a, b, q, r [][]float64) (ContinuousCARELQRReport, error) {
	n := len(a)
	if n == 0 || len(b) != n || len(q) != n || len(r) == 0 {
		return ContinuousCARELQRReport{}, ErrInvalidMatrixDimensions
	}
	m := len(b[0])
	if m == 0 || len(r) != m {
		return ContinuousCARELQRReport{}, ErrInvalidMatrixDimensions
	}
	rSym := riccatiSymmetrize(r)
	qSym := riccatiSymmetrize(q)
	rInv, err := matInvert(rSym)
	if err != nil {
		return ContinuousCARELQRReport{}, err
	}
	bt := matTranspose(b)
	at := matTranspose(a)
	brInv, err := matMul(b, rInv)
	if err != nil {
		return ContinuousCARELQRReport{}, err
	}
	gMat, err := matMul(brInv, bt)
	if err != nil {
		return ContinuousCARELQRReport{}, err
	}
	gMat = riccatiSymmetrize(gMat)

	z := make([][]float64, 2*n)
	for i := 0; i < 2*n; i++ {
		z[i] = make([]float64, 2*n)
	}
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			z[i][j] = a[i][j]
			z[i][n+j] = -gMat[i][j]
			z[n+i][j] = -qSym[i][j]
			z[n+i][n+j] = -at[i][j]
		}
	}

	iters := 0
	for it := 0; it < 50; it++ {
		iters++
		zInv, err := matInvert(z)
		if err != nil {
			return ContinuousCARELQRReport{}, err
		}
		nz := riccatiFrobNorm(z)
		nzi := riccatiFrobNorm(zInv)
		gamma := 1.0
		if nz > 0 && nzi > 0 && math.Abs(nz-nzi)/(1.0+nz) > 1e-2 {
			gamma = math.Sqrt(nzi / nz)
		}
		nextZ := make([][]float64, 2*n)
		diffSq := 0.0
		for i := 0; i < 2*n; i++ {
			nextZ[i] = make([]float64, 2*n)
			for j := 0; j < 2*n; j++ {
				v := 0.5 * (gamma*z[i][j] + zInv[i][j]/gamma)
				d := v - z[i][j]
				diffSq += d * d
				nextZ[i][j] = v
			}
		}
		z = nextZ
		if math.Sqrt(diffSq)/(1.0+riccatiFrobNorm(z)) <= 1e-12 {
			break
		}
	}

	mStack := make([][]float64, 2*n)
	rhsStack := make([][]float64, 2*n)
	for i := 0; i < 2*n; i++ {
		mStack[i] = make([]float64, n)
		rhsStack[i] = make([]float64, n)
	}
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			mStack[i][j] = z[i][n+j]
			mStack[n+i][j] = z[n+i][n+j]
			rhsStack[i][j] = -z[i][j]
			rhsStack[n+i][j] = -z[n+i][j]
		}
		mStack[n+i][i] += 1.0
		rhsStack[i][i] -= 1.0
	}
	mt := matTranspose(mStack)
	mtm, _ := matMul(mt, mStack)
	mtr, _ := matMul(mt, rhsStack)
	mtmInv, err := matInvert(mtm)
	if err != nil {
		return ContinuousCARELQRReport{}, err
	}
	xRaw, _ := matMul(mtmInv, mtr)
	xSol := riccatiSymmetrize(xRaw)

	rInvBt, _ := matMul(rInv, bt)
	gainK, _ := matMul(rInvBt, xSol)
	bk, _ := matMul(b, gainK)
	aCl := matSub(a, bk)

	atx, _ := matMul(at, xSol)
	xa, _ := matMul(xSol, a)
	xg, _ := matMul(xSol, gMat)
	xgx, _ := matMul(xg, xSol)
	resMat := matAdd(matSub(matAdd(atx, xa), xgx), qSym)
	resNorm := riccatiFrobNorm(resMat)

	lyapCert, errLyap := CertifyContinuousLyapunovStability(aCl)
	hurwitzOK := errLyap == nil && lyapCert.HurwitzStable

	return ContinuousCARELQRReport{
		StateDim:                  n,
		InputDim:                  m,
		Iterations:                iters,
		SolutionX:                 xSol,
		OptimalGainK:              gainK,
		ClosedLoopMatrix:          aCl,
		RiccatiResidualFrobenius:  resNorm,
		RiccatiResidualVerified:   resNorm < 1e-9,
		ClosedLoopHurwitzVerified: hurwitzOK,
	}, nil
}
