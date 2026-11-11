// Package broyden implements Charles G. Broyden's Rank-1 Quasi-Newton methods ("good"
// Sherman-Morrison and "bad" direct inverse-secant updates with Armijo merit backtracking)
// and Walker-Ni Type-II Anderson Acceleration AA(m) via Householder QR least-squares
// for nonlinear equations F(x) = 0 and fixed-point maps x = G(x).
package broyden

import (
	"errors"
	"fmt"
	"math"
)

// Method selects the rank-1 inverse-Jacobian update formula.
type Method string

const (
	MethodGoodBroyden Method = "good" // Sherman-Morrison inverse of min ||B_{k+1} - B_k||_F s.t. B_{k+1} s = y
	MethodBadBroyden  Method = "bad"  // Direct min ||H_{k+1} - H_k||_F s.t. H_{k+1} y = s
)

// SystemRequest configures a Broyden Rank-1 Quasi-Newton solve of F(x) = 0.
type SystemRequest struct {
	Name    string                      `json:"name,omitempty"`
	X0      []float64                   `json:"x0"`
	F       func(x []float64) []float64 `json:"-"`
	Method  Method                      `json:"method,omitempty"`
	Tol     float64                     `json:"tol,omitempty"`
	MaxIter int                         `json:"max_iter,omitempty"`
}

// SystemResult reports the converged root, residual trajectory, function evaluations,
// and Sherman-Morrison inverse-secant identity verification ||H_{k+1} y_k - s_k||_2.
type SystemResult struct {
	Name                  string    `json:"name,omitempty"`
	Method                Method    `json:"method"`
	Dimension             int       `json:"dimension"`
	Solution              []float64 `json:"solution"`
	Residual              []float64 `json:"residual"`
	InitialResidualNorm   float64   `json:"initial_residual_norm"`
	FinalResidualNorm     float64   `json:"final_residual_norm"`
	ResidualHistory       []float64 `json:"residual_history"`
	Iterations            int       `json:"iterations"`
	FuncEvals             int       `json:"func_evals"`
	MaxSecantDefect       float64   `json:"max_secant_defect"`
	Converged             bool      `json:"converged"`
	InverseSecantVerified bool      `json:"inverse_secant_verified"`
	CertificateVerified   bool      `json:"certificate_verified"`
}

// AndersonRequest configures Walker-Ni Type-II Anderson Acceleration AA(m) on x = G(x).
type AndersonRequest struct {
	Name    string                      `json:"name,omitempty"`
	X0      []float64                   `json:"x0"`
	G       func(x []float64) []float64 `json:"-"`
	DepthM  int                         `json:"depth_m,omitempty"`
	Beta    float64                     `json:"beta,omitempty"`
	Tol     float64                     `json:"tol,omitempty"`
	MaxIter int                         `json:"max_iter,omitempty"`
}

// AndersonResult reports the accelerated fixed point x* = G(x*) and convergence diagnostics.
type AndersonResult struct {
	Name                string    `json:"name,omitempty"`
	Dimension           int       `json:"dimension"`
	DepthM              int       `json:"depth_m"`
	FixedPoint          []float64 `json:"fixed_point"`
	InitialResidualNorm float64   `json:"initial_residual_norm"`
	FinalResidualNorm   float64   `json:"final_residual_norm"`
	ResidualHistory     []float64 `json:"residual_history"`
	Iterations          int       `json:"iterations"`
	MapEvals            int       `json:"map_evals"`
	Converged           bool      `json:"converged"`
	CertificateVerified bool      `json:"certificate_verified"`
}

func vecNorm2(v []float64) float64 {
	sum := 0.0
	for _, x := range v {
		sum += x * x
	}
	return math.Sqrt(sum)
}

func dotProd(a, b []float64) float64 {
	s := 0.0
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func matVec(H [][]float64, v []float64) []float64 {
	n := len(H)
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		s := 0.0
		row := H[i]
		for j := 0; j < len(v); j++ {
			s += row[j] * v[j]
		}
		out[i] = s
	}
	return out
}

func invertDenseGaussian(A [][]float64) ([][]float64, error) {
	n := len(A)
	aug := make([][]float64, n)
	for i := 0; i < n; i++ {
		aug[i] = make([]float64, 2*n)
		copy(aug[i][:n], A[i])
		aug[i][n+i] = 1.0
	}
	for col := 0; col < n; col++ {
		piv := col
		maxAbs := math.Abs(aug[col][col])
		for r := col + 1; r < n; r++ {
			if a := math.Abs(aug[r][col]); a > maxAbs {
				maxAbs = a
				piv = r
			}
		}
		if maxAbs < 1e-14 {
			return nil, fmt.Errorf("broyden: singular initial Jacobian at column %d", col)
		}
		if piv != col {
			aug[col], aug[piv] = aug[piv], aug[col]
		}
		diag := aug[col][col]
		for j := col; j < 2*n; j++ {
			aug[col][j] /= diag
		}
		for r := 0; r < n; r++ {
			if r == col {
				continue
			}
			fac := aug[r][col]
			if fac == 0 {
				continue
			}
			for j := col; j < 2*n; j++ {
				aug[r][j] -= fac * aug[col][j]
			}
		}
	}
	inv := make([][]float64, n)
	for i := 0; i < n; i++ {
		inv[i] = append([]float64(nil), aug[i][n:]...)
	}
	return inv, nil
}

// SolveNonlinearSystem solves F(x) = 0 using Good or Bad Broyden Rank-1 inverse-Jacobian updates
// with Armijo backtracking and verifies the inverse-secant identity H_{k+1} y_k = s_k at every rank-1 step.
func SolveNonlinearSystem(req SystemRequest) (SystemResult, error) {
	n := len(req.X0)
	if n == 0 {
		return SystemResult{}, errors.New("broyden: x0 must be non-empty")
	}
	if req.F == nil {
		return SystemResult{}, errors.New("broyden: residual function F is required")
	}
	method := req.Method
	if method == "" {
		method = MethodGoodBroyden
	}
	if method != MethodGoodBroyden && method != MethodBadBroyden {
		return SystemResult{}, fmt.Errorf("broyden: unsupported method %q", method)
	}
	tol := req.Tol
	if tol <= 0 {
		tol = 1e-11
	}
	maxIter := req.MaxIter
	if maxIter <= 0 {
		maxIter = 200
	}

	funcEvals := 0
	evalF := func(x []float64) []float64 {
		funcEvals++
		return req.F(x)
	}

	x := append([]float64(nil), req.X0...)
	fx := evalF(x)
	if len(fx) != n {
		return SystemResult{}, fmt.Errorf("broyden: F(x0) returned length %d, want %d", len(fx), n)
	}

	initNorm := vecNorm2(fx)
	hist := []float64{initNorm}
	if initNorm <= tol {
		return SystemResult{
			Name:                  req.Name,
			Method:                method,
			Dimension:             n,
			Solution:              x,
			Residual:              fx,
			InitialResidualNorm:   initNorm,
			FinalResidualNorm:     initNorm,
			ResidualHistory:       hist,
			Iterations:            0,
			FuncEvals:             funcEvals,
			Converged:             true,
			InverseSecantVerified: true,
			CertificateVerified:   true,
		}, nil
	}

	buildFDInverse := func(at []float64) ([][]float64, error) {
		J := make([][]float64, n)
		for i := 0; i < n; i++ {
			J[i] = make([]float64, n)
		}
		xp := append([]float64(nil), at...)
		xm := append([]float64(nil), at...)
		for j := 0; j < n; j++ {
			h := 1e-7 * math.Max(1.0, math.Abs(at[j]))
			xp[j] = at[j] + h
			xm[j] = at[j] - h
			fp := evalF(xp)
			fm := evalF(xm)
			xp[j] = at[j]
			xm[j] = at[j]
			inv2h := 0.5 / h
			for i := 0; i < n; i++ {
				J[i][j] = (fp[i] - fm[i]) * inv2h
			}
		}
		return invertDenseGaussian(J)
	}

	H, err := buildFDInverse(x)
	if err != nil {
		return SystemResult{}, err
	}

	maxSecantDefect := 0.0
	secantAllOK := true
	converged := false
	iters := 0

	for k := 0; k < maxIter; k++ {
		iters = k + 1
		// Quasi-Newton search direction d = -H * fx
		Hfx := matVec(H, fx)
		d := make([]float64, n)
		for i := 0; i < n; i++ {
			d[i] = -Hfx[i]
		}

		curNorm := vecNorm2(fx)
		alpha := 1.0
		accepted := false
		var xNext, fNext []float64
		var nextNorm float64

		for ls := 0; ls < 12; ls++ {
			cand := make([]float64, n)
			for i := 0; i < n; i++ {
				cand[i] = x[i] + alpha*d[i]
			}
			fCand := evalF(cand)
			candNorm := vecNorm2(fCand)
			// Accept full step when monotonically decreasing or mild nonmonotone quasi-Newton step
			if candNorm <= (1.0-1e-4*alpha)*curNorm || (ls == 0 && candNorm <= 1.25*curNorm) {
				xNext, fNext, nextNorm = cand, fCand, candNorm
				accepted = true
				break
			}
			alpha *= 0.5
		}

		if !accepted {
			// Refresh inverse Jacobian via centered finite differences and retry steepest Newton step
			if Href, rErr := buildFDInverse(x); rErr == nil {
				H = Href
				Hfx = matVec(H, fx)
				cand := make([]float64, n)
				for i := 0; i < n; i++ {
					cand[i] = x[i] - Hfx[i]
				}
				fCand := evalF(cand)
				xNext, fNext, nextNorm = cand, fCand, vecNorm2(fCand)
			} else {
				break
			}
		}

		s := make([]float64, n)
		y := make([]float64, n)
		for i := 0; i < n; i++ {
			s[i] = xNext[i] - x[i]
			y[i] = fNext[i] - fx[i]
		}

		x = xNext
		fx = fNext
		hist = append(hist, nextNorm)

		if nextNorm <= tol {
			converged = true
			break
		}

		// Rank-1 Inverse-Jacobian update
		Hy := matVec(H, y)
		diff := make([]float64, n) // s - H y
		for i := 0; i < n; i++ {
			diff[i] = s[i] - Hy[i]
		}

		updated := false
		if method == MethodGoodBroyden {
			// denom = s^T H y, rowVec = s^T H
			sTH := make([]float64, n)
			for j := 0; j < n; j++ {
				acc := 0.0
				for i := 0; i < n; i++ {
					acc += s[i] * H[i][j]
				}
				sTH[j] = acc
			}
			denom := dotProd(s, Hy)
			if math.Abs(denom) > 1e-14*vecNorm2(s)*vecNorm2(Hy) && math.Abs(denom) > 1e-18 {
				invDen := 1.0 / denom
				for i := 0; i < n; i++ {
					di := diff[i] * invDen
					for j := 0; j < n; j++ {
						H[i][j] += di * sTH[j]
					}
				}
				updated = true
			}
		} else {
			// Bad Broyden: denom = y^T y
			denom := dotProd(y, y)
			if denom > 1e-24 {
				invDen := 1.0 / denom
				for i := 0; i < n; i++ {
					di := diff[i] * invDen
					for j := 0; j < n; j++ {
						H[i][j] += di * y[j]
					}
				}
				updated = true
			}
		}

		if updated {
			// Verify exact inverse secant condition: H_{k+1} * y == s
			HyNew := matVec(H, y)
			errVec := make([]float64, n)
			for i := 0; i < n; i++ {
				errVec[i] = HyNew[i] - s[i]
			}
			defect := vecNorm2(errVec) / (1.0 + vecNorm2(s))
			if defect > maxSecantDefect {
				maxSecantDefect = defect
			}
			if defect > 1e-9 {
				secantAllOK = false
			}
		}
	}

	// Independent residual check at returned x
	fVerify := req.F(x)
	finalNorm := vecNorm2(fVerify)
	certOK := converged && secantAllOK && finalNorm <= tol*10.0

	return SystemResult{
		Name:                  req.Name,
		Method:                method,
		Dimension:             n,
		Solution:              x,
		Residual:              fVerify,
		InitialResidualNorm:   initNorm,
		FinalResidualNorm:     finalNorm,
		ResidualHistory:       hist,
		Iterations:            iters,
		FuncEvals:             funcEvals,
		MaxSecantDefect:       maxSecantDefect,
		Converged:             converged,
		InverseSecantVerified: secantAllOK,
		CertificateVerified:   certOK,
	}, nil
}

// solveLeastSquaresQR solves min_gamma ||A * gamma - b||_2 via Householder QR (A is n x mCol, n >= mCol).
func solveLeastSquaresQR(A [][]float64, b []float64) []float64 {
	n := len(A)
	if n == 0 || len(A[0]) == 0 {
		return nil
	}
	m := len(A[0])
	// If m > n, fall back to damped normal equations (A^T A + reg I) gamma = A^T b
	if m > n {
		ATA := make([][]float64, m)
		ATb := make([]float64, m)
		for i := 0; i < m; i++ {
			ATA[i] = make([]float64, m)
			for k := 0; k < n; k++ {
				ATb[i] += A[k][i] * b[k]
				for j := 0; j < m; j++ {
					ATA[i][j] += A[k][i] * A[k][j]
				}
			}
			ATA[i][i] += 1e-12
		}
		inv, err := invertDenseGaussian(ATA)
		if err != nil {
			return make([]float64, m)
		}
		return matVec(inv, ATb)
	}

	R := make([][]float64, n)
	for i := 0; i < n; i++ {
		R[i] = append([]float64(nil), A[i]...)
	}
	rhs := append([]float64(nil), b...)

	for k := 0; k < m; k++ {
		normX := 0.0
		for i := k; i < n; i++ {
			normX += R[i][k] * R[i][k]
		}
		normX = math.Sqrt(normX)
		if normX < 1e-15 {
			continue
		}
		alpha := -normX
		if R[k][k] < 0 {
			alpha = normX
		}
		v := make([]float64, n-k)
		v[0] = R[k][k] - alpha
		for i := k + 1; i < n; i++ {
			v[i-k] = R[i][k]
		}
		vNorm2 := dotProd(v, v)
		if vNorm2 < 1e-30 {
			continue
		}
		for j := k; j < m; j++ {
			dot := 0.0
			for i := k; i < n; i++ {
				dot += v[i-k] * R[i][j]
			}
			scale := 2.0 * dot / vNorm2
			for i := k; i < n; i++ {
				R[i][j] -= scale * v[i-k]
			}
		}
		dotB := 0.0
		for i := k; i < n; i++ {
			dotB += v[i-k] * rhs[i]
		}
		scaleB := 2.0 * dotB / vNorm2
		for i := k; i < n; i++ {
			rhs[i] -= scaleB * v[i-k]
		}
	}

	gamma := make([]float64, m)
	for i := m - 1; i >= 0; i-- {
		s := rhs[i]
		for j := i + 1; j < m; j++ {
			s -= R[i][j] * gamma[j]
		}
		if math.Abs(R[i][i]) > 1e-13 {
			gamma[i] = s / R[i][i]
		}
	}
	return gamma
}

// SolveAndersonFixedPoint accelerates fixed-point iteration x = G(x) via Walker-Ni Type-II
// Anderson Acceleration AA(m) with Householder QR residual projection.
func SolveAndersonFixedPoint(req AndersonRequest) (AndersonResult, error) {
	n := len(req.X0)
	if n == 0 {
		return AndersonResult{}, errors.New("broyden: x0 must be non-empty")
	}
	if req.G == nil {
		return AndersonResult{}, errors.New("broyden: fixed-point map G is required")
	}
	depth := req.DepthM
	if depth <= 0 {
		depth = 5
	}
	beta := req.Beta
	if beta <= 0 {
		beta = 1.0
	}
	tol := req.Tol
	if tol <= 0 {
		tol = 1e-11
	}
	maxIter := req.MaxIter
	if maxIter <= 0 {
		maxIter = 200
	}

	mapEvals := 0
	evalG := func(x []float64) []float64 {
		mapEvals++
		return req.G(x)
	}

	x := append([]float64(nil), req.X0...)
	gx := evalG(x)
	if len(gx) != n {
		return AndersonResult{}, fmt.Errorf("broyden: G(x0) returned length %d, want %d", len(gx), n)
	}
	f := make([]float64, n)
	for i := 0; i < n; i++ {
		f[i] = gx[i] - x[i]
	}
	initNorm := vecNorm2(f)
	hist := []float64{initNorm}
	if initNorm <= tol {
		return AndersonResult{
			Name:                req.Name,
			Dimension:           n,
			DepthM:              depth,
			FixedPoint:          x,
			InitialResidualNorm: initNorm,
			FinalResidualNorm:   initNorm,
			ResidualHistory:     hist,
			Iterations:          0,
			MapEvals:            mapEvals,
			Converged:           true,
			CertificateVerified: true,
		}, nil
	}

	var dXCols [][]float64
	var dFCols [][]float64
	xPrev := append([]float64(nil), x...)
	fPrev := append([]float64(nil), f...)

	// Picard step k=0
	x = make([]float64, n)
	for i := 0; i < n; i++ {
		x[i] = xPrev[i] + beta*fPrev[i]
	}

	converged := false
	iters := 0
	for k := 1; k <= maxIter; k++ {
		iters = k
		gx = evalG(x)
		f = make([]float64, n)
		for i := 0; i < n; i++ {
			f[i] = gx[i] - x[i]
		}
		resNorm := vecNorm2(f)
		hist = append(hist, resNorm)
		if resNorm <= tol {
			converged = true
			break
		}

		dx := make([]float64, n)
		df := make([]float64, n)
		for i := 0; i < n; i++ {
			dx[i] = x[i] - xPrev[i]
			df[i] = f[i] - fPrev[i]
		}
		dXCols = append(dXCols, dx)
		dFCols = append(dFCols, df)
		if len(dXCols) > depth {
			dXCols = dXCols[1:]
			dFCols = dFCols[1:]
		}

		mk := len(dFCols)
		A := make([][]float64, n)
		for i := 0; i < n; i++ {
			A[i] = make([]float64, mk)
			for j := 0; j < mk; j++ {
				A[i][j] = dFCols[j][i]
			}
		}
		gamma := solveLeastSquaresQR(A, f)

		xBar := append([]float64(nil), x...)
		fBar := append([]float64(nil), f...)
		for j := 0; j < mk; j++ {
			gj := gamma[j]
			for i := 0; i < n; i++ {
				xBar[i] -= gj * dXCols[j][i]
				fBar[i] -= gj * dFCols[j][i]
			}
		}

		xPrev = x
		fPrev = f
		x = make([]float64, n)
		for i := 0; i < n; i++ {
			x[i] = xBar[i] + beta*fBar[i]
		}
	}

	gVerify := req.G(x)
	finalDiff := make([]float64, n)
	for i := 0; i < n; i++ {
		finalDiff[i] = gVerify[i] - x[i]
	}
	finalNorm := vecNorm2(finalDiff)

	return AndersonResult{
		Name:                req.Name,
		Dimension:           n,
		DepthM:              depth,
		FixedPoint:          x,
		InitialResidualNorm: initNorm,
		FinalResidualNorm:   finalNorm,
		ResidualHistory:     hist,
		Iterations:          iters,
		MapEvals:            mapEvals,
		Converged:           converged,
		CertificateVerified: converged && finalNorm <= tol*10.0,
	}, nil
}

// BuildBroydenTridiagonalNonlinearBenchmark constructs C. G. Broyden's classic 1965
// nonlinear tridiagonal boundary-value problem: (3 - 2*x_i)*x_i - x_{i-1} - 2*x_{i+1} + 1 = 0.
func BuildBroydenTridiagonalNonlinearBenchmark(n int) SystemRequest {
	if n <= 0 {
		n = 12
	}
	x0 := make([]float64, n)
	for i := range x0 {
		x0[i] = -1.0
	}
	return SystemRequest{
		Name:   fmt.Sprintf("broyden-1965-tridiagonal-%dd", n),
		X0:     x0,
		Method: MethodGoodBroyden,
		Tol:    1e-12,
		F: func(x []float64) []float64 {
			out := make([]float64, len(x))
			for i := range x {
				xm := 0.0
				if i > 0 {
					xm = x[i-1]
				}
				xp := 0.0
				if i+1 < len(x) {
					xp = x[i+1]
				}
				out[i] = (3.0-2.0*x[i])*x[i] - xm - 2.0*xp + 1.0
			}
			return out
		},
	}
}

// BuildChandrasekharRadiativeHFunctionAndersonBenchmark constructs the discrete Chandrasekhar
// radiative-transfer H-equation fixed-point benchmark H_i = 1 / (1 - (c/(2N)) sum_j mu_i H_j / (mu_i + mu_j)).
func BuildChandrasekharRadiativeHFunctionAndersonBenchmark(n int, c float64) AndersonRequest {
	if n <= 0 {
		n = 16
	}
	if c <= 0 || c >= 1.0 {
		c = 0.9
	}
	mu := make([]float64, n)
	x0 := make([]float64, n)
	for i := 0; i < n; i++ {
		mu[i] = (float64(i) + 0.5) / float64(n)
		x0[i] = 1.0
	}
	coeff := c / (2.0 * float64(n))
	return AndersonRequest{
		Name:   fmt.Sprintf("chandrasekhar-h-equation-n%d", n),
		X0:     x0,
		DepthM: 5,
		Beta:   1.0,
		Tol:    1e-12,
		G: func(h []float64) []float64 {
			out := make([]float64, n)
			for i := 0; i < n; i++ {
				sum := 0.0
				mui := mu[i]
				for j := 0; j < n; j++ {
					sum += (mui * h[j]) / (mui + mu[j])
				}
				out[i] = 1.0 / (1.0 - coeff*sum)
			}
			return out
		},
	}
}
