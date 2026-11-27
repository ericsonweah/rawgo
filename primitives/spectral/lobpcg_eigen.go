package spectral

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/lobpcg
// (Andrew V. Knyazev Locally Optimal Block Preconditioned Conjugate Gradient LOBPCG).

import (
	"errors"
	"math"
)

// LOBPCGReport summarizes generalized symmetric LOBPCG eigenpairs A x = lambda B x in package spectral.
type LOBPCGReport struct {
	Dimension                     int         `json:"dimension"`
	NumEigenpairs                 int         `json:"num_eigenpairs"`
	Iterations                    int         `json:"iterations"`
	Eigenvalues                   []float64   `json:"eigenvalues"`
	Eigenvectors                  [][]float64 `json:"eigenvectors"`
	MaxRelativeResidual           float64     `json:"max_relative_residual"`
	BOrthogonalityFrobeniusDefect float64     `json:"b_orthogonality_frobenius_defect"`
	MonotoneRitzTraceVerified     bool        `json:"monotone_ritz_trace_verified"`
	BOrthogonalityVerified        bool        `json:"b_orthogonality_verified"`
	ResidualConvergenceVerified   bool        `json:"residual_convergence_verified"`
}

// SolveGeneralizedLOBPCG computes the lowest numEigenpairs eigenpairs of symmetric A x = lambda B x
// (with SPD B, or B = I when matrixB is empty) using Knyazev's 3-block LOBPCG with Jacobi preconditioning.
func SolveGeneralizedLOBPCG(matrixA, matrixB [][]float64, numEigenpairs int, tol float64, maxIter int) (LOBPCGReport, error) {
	n := len(matrixA)
	if n == 0 || numEigenpairs <= 0 || numEigenpairs > n {
		return LOBPCGReport{}, errors.New("spectral: invalid LOBPCG dimensions")
	}
	hasB := len(matrixB) > 0
	if hasB && len(matrixB) != n {
		return LOBPCGReport{}, errors.New("spectral: mismatched B dimension in LOBPCG")
	}
	if tol <= 0 {
		tol = 1e-9
	}
	if maxIter <= 0 {
		maxIter = 160
	}
	m := numEigenpairs + 2
	if m > n {
		m = n
	}

	lobDot := func(a, b []float64) float64 {
		var s float64
		for i := range a {
			s += a[i] * b[i]
		}
		return s
	}
	lobMV := func(mat [][]float64, v []float64) []float64 {
		out := make([]float64, n)
		for i := 0; i < n; i++ {
			out[i] = lobDot(mat[i], v)
		}
		return out
	}
	evalB := func(v []float64) []float64 {
		if !hasB {
			cp := make([]float64, n)
			copy(cp, v)
			return cp
		}
		return lobMV(matrixB, v)
	}
	prec := make([]float64, n)
	for i := 0; i < n; i++ {
		d := math.Abs(matrixA[i][i])
		if d < 1e-8 {
			d = 1.0
		}
		prec[i] = 1.0 / d
	}

	var vCols, avCols, bvCols [][]float64
	appendBOrtho := func(cand []float64) bool {
		u := append([]float64(nil), cand...)
		bu := evalB(u)
		rawSq := lobDot(u, bu)
		if rawSq <= 0 {
			return false
		}
		rawN := math.Sqrt(rawSq)
		for pass := 0; pass < 2; pass++ {
			for idx, vj := range vCols {
				pr := lobDot(u, bvCols[idx])
				for i := 0; i < n; i++ {
					u[i] -= pr * vj[i]
				}
			}
			bu = evalB(u)
		}
		sq := lobDot(u, bu)
		if sq <= 1e-24*rawN*rawN || sq <= 1e-28 {
			return false
		}
		inv := 1.0 / math.Sqrt(sq)
		for i := 0; i < n; i++ {
			u[i] *= inv
			bu[i] *= inv
		}
		vCols = append(vCols, u)
		bvCols = append(bvCols, bu)
		avCols = append(avCols, lobMV(matrixA, u))
		return true
	}

	for seed := 0; len(vCols) < m && seed < 4*n+16; seed++ {
		col := make([]float64, n)
		f := float64(seed + 1)
		for i := 0; i < n; i++ {
			t := float64(i+1) / float64(n+1)
			col[i] = math.Sin(f*math.Pi*t) + 0.17*math.Cos((f*1.61803398875)*float64(i+1))
		}
		_ = appendBOrtho(col)
	}
	if len(vCols) < m {
		return LOBPCGReport{}, errors.New("spectral: B matrix is not positive definite")
	}

	project := func() (xO, axO, bxO, pO [][]float64, hasP bool, ritz []float64) {
		d := len(vCols)
		h := make([][]float64, d)
		for i := 0; i < d; i++ {
			h[i] = make([]float64, d)
		}
		for i := 0; i < d; i++ {
			for j := i; j < d; j++ {
				hij := 0.5 * (lobDot(vCols[i], avCols[j]) + lobDot(avCols[i], vCols[j]))
				h[i][j] = hij
				h[j][i] = hij
			}
		}
		evals, evecs := JacobiSymmetricEigen(h, 80, 1e-14)
		xO = make([][]float64, m)
		axO = make([][]float64, m)
		bxO = make([][]float64, m)
		pO = make([][]float64, m)
		ritz = append([]float64(nil), evals[:m]...)

		for col := 0; col < m; col++ {
			xj := make([]float64, n)
			axj := make([]float64, n)
			bxj := make([]float64, n)
			for r := 0; r < d; r++ {
				c := evecs[col][r]
				for i := 0; i < n; i++ {
					xj[i] += c * vCols[r][i]
					axj[i] += c * avCols[r][i]
					bxj[i] += c * bvCols[r][i]
				}
			}
			inv := 1.0 / math.Sqrt(math.Max(1e-30, lobDot(xj, bxj)))
			for i := 0; i < n; i++ {
				xj[i] *= inv
				axj[i] *= inv
				bxj[i] *= inv
			}
			xO[col], axO[col], bxO[col] = xj, axj, bxj
			if d > m {
				pj := make([]float64, n)
				bpj := make([]float64, n)
				for r := m; r < d; r++ {
					c := evecs[col][r]
					for i := 0; i < n; i++ {
						pj[i] += c * vCols[r][i]
						bpj[i] += c * bvCols[r][i]
					}
				}
				if pbn := lobDot(pj, bpj); pbn > 1e-26 {
					pinv := 1.0 / math.Sqrt(pbn)
					for i := 0; i < n; i++ {
						pj[i] *= pinv
					}
					pO[col] = pj
					hasP = true
				}
			}
		}
		return xO, axO, bxO, pO, hasP, ritz
	}

	xCols, axCols, bxCols, pCols, hasP, ritzVals := project()
	var traceHist []float64
	var maxReq float64
	iters := 0

	for it := 0; it <= maxIter; it++ {
		var tr float64
		for j := 0; j < numEigenpairs; j++ {
			tr += ritzVals[j]
		}
		traceHist = append(traceHist, tr)

		rCols := make([][]float64, m)
		maxReq = 0.0
		var active []int
		for j := 0; j < m; j++ {
			rj := make([]float64, n)
			for i := 0; i < n; i++ {
				rj[i] = axCols[j][i] - ritzVals[j]*bxCols[j][i]
			}
			rCols[j] = rj
			denom := math.Sqrt(lobDot(axCols[j], axCols[j])) + math.Abs(ritzVals[j])*math.Sqrt(lobDot(bxCols[j], bxCols[j])) + 1.0
			rr := math.Sqrt(lobDot(rj, rj)) / denom
			if j < numEigenpairs && rr > maxReq {
				maxReq = rr
			}
			if rr > 0.1*tol {
				active = append(active, j)
			}
		}
		if maxReq <= tol || len(active) == 0 || it == maxIter {
			iters = it
			break
		}

		vCols = append([][]float64(nil), xCols...)
		avCols = append([][]float64(nil), axCols...)
		bvCols = append([][]float64(nil), bxCols...)
		for _, j := range active {
			wj := make([]float64, n)
			for i := 0; i < n; i++ {
				wj[i] = prec[i] * rCols[j][i]
			}
			_ = appendBOrtho(wj)
		}
		if hasP {
			for _, j := range active {
				if pCols[j] != nil {
					_ = appendBOrtho(pCols[j])
				}
			}
		}
		xCols, axCols, bxCols, pCols, hasP, ritzVals = project()
	}

	var orthoSq float64
	for i := 0; i < numEigenpairs; i++ {
		for j := 0; j < numEigenpairs; j++ {
			ip := lobDot(xCols[i], bxCols[j])
			if i == j {
				ip -= 1.0
			}
			orthoSq += ip * ip
		}
	}
	orthoDef := math.Sqrt(orthoSq)
	mono := true
	for i := 1; i < len(traceHist); i++ {
		if traceHist[i] > traceHist[i-1]+1e-8*(1.0+math.Abs(traceHist[i-1])) {
			mono = false
		}
	}

	return LOBPCGReport{
		Dimension:                     n,
		NumEigenpairs:                 numEigenpairs,
		Iterations:                    iters,
		Eigenvalues:                   append([]float64(nil), ritzVals[:numEigenpairs]...),
		Eigenvectors:                  xCols[:numEigenpairs],
		MaxRelativeResidual:           maxReq,
		BOrthogonalityFrobeniusDefect: orthoDef,
		MonotoneRitzTraceVerified:     mono,
		BOrthogonalityVerified:        orthoDef <= 1e-10,
		ResidualConvergenceVerified:   maxReq <= 10.0*tol,
	}, nil
}
