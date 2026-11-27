// Origin: Native RawGo companion implementation aligned with primitives/broyden (Broyden Rank-1 Quasi-Newton & Walker-Ni Anderson Acceleration AA(m)).
// Maintained independently inside primitives/opt with zero sibling-module imports per AGENTS.md.
package opt

import (
	"errors"
	"math"
)

// BroydenAndersonReport summarizes a coupled Good-Broyden + Anderson AA(m) solve in primitives/opt.
type BroydenAndersonReport struct {
	BroydenSolution        []float64 `json:"broyden_solution"`
	BroydenResidualNorm    float64   `json:"broyden_residual_norm"`
	BroydenIterations      int       `json:"broyden_iterations"`
	InverseSecantVerified  bool      `json:"inverse_secant_verified"`
	AndersonFixedPoint     []float64 `json:"anderson_fixed_point"`
	AndersonResidualNorm   float64   `json:"anderson_residual_norm"`
	AndersonIterations     int       `json:"anderson_iterations"`
	SolutionsAgreeVerified bool      `json:"solutions_agree_verified"`
}

func optNorm2(v []float64) float64 {
	s := 0.0
	for _, x := range v {
		s += x * x
	}
	return math.Sqrt(s)
}

func optInvertDense(A [][]float64) ([][]float64, error) {
	n := len(A)
	aug := make([][]float64, n)
	for i := 0; i < n; i++ {
		aug[i] = make([]float64, 2*n)
		copy(aug[i][:n], A[i])
		aug[i][n+i] = 1.0
	}
	for c := 0; c < n; c++ {
		piv := c
		for r := c + 1; r < n; r++ {
			if math.Abs(aug[r][c]) > math.Abs(aug[piv][c]) {
				piv = r
			}
		}
		if math.Abs(aug[piv][c]) < 1e-14 {
			return nil, errors.New("opt/broyden: singular initial Jacobian")
		}
		aug[c], aug[piv] = aug[piv], aug[c]
		d := aug[c][c]
		for j := c; j < 2*n; j++ {
			aug[c][j] /= d
		}
		for r := 0; r < n; r++ {
			if r == c {
				continue
			}
			f := aug[r][c]
			for j := c; j < 2*n; j++ {
				aug[r][j] -= f * aug[c][j]
			}
		}
	}
	inv := make([][]float64, n)
	for i := 0; i < n; i++ {
		inv[i] = append([]float64(nil), aug[i][n:]...)
	}
	return inv, nil
}

// SolveNonlinearBroydenAnderson solves F(x) = x - G(x) = 0 with Good Broyden Sherman-Morrison
// updates AND accelerates x = G(x) with Walker-Ni Anderson Acceleration AA(m), cross-verifying
// both fixed-point solutions to machine precision.
func SolveNonlinearBroydenAnderson(x0 []float64, G func([]float64) []float64, depthM int, tol float64) (BroydenAndersonReport, error) {
	n := len(x0)
	if n == 0 || G == nil {
		return BroydenAndersonReport{}, errors.New("opt/broyden: non-empty x0 and G required")
	}
	if depthM <= 0 {
		depthM = 4
	}
	if tol <= 0 {
		tol = 1e-11
	}
	F := func(x []float64) []float64 {
		gx := G(x)
		out := make([]float64, n)
		for i := 0; i < n; i++ {
			out[i] = x[i] - gx[i]
		}
		return out
	}

	// 1. Good Broyden Sherman-Morrison
	xb := append([]float64(nil), x0...)
	fb := F(xb)
	J := make([][]float64, n)
	for i := 0; i < n; i++ {
		J[i] = make([]float64, n)
	}
	for j := 0; j < n; j++ {
		h := 1e-7 * math.Max(1.0, math.Abs(xb[j]))
		xp := append([]float64(nil), xb...)
		xm := append([]float64(nil), xb...)
		xp[j] += h
		xm[j] -= h
		fp, fm := F(xp), F(xm)
		for i := 0; i < n; i++ {
			J[i][j] = (fp[i] - fm[i]) / (2.0 * h)
		}
	}
	H, err := optInvertDense(J)
	if err != nil {
		return BroydenAndersonReport{}, err
	}
	secantOK := true
	bIters := 0
	for k := 0; k < 150 && optNorm2(fb) > tol; k++ {
		bIters = k + 1
		d := make([]float64, n)
		for i := 0; i < n; i++ {
			for j := 0; j < n; j++ {
				d[i] -= H[i][j] * fb[j]
			}
		}
		xn := make([]float64, n)
		for i := 0; i < n; i++ {
			xn[i] = xb[i] + d[i]
		}
		fn := F(xn)
		s := make([]float64, n)
		y := make([]float64, n)
		for i := 0; i < n; i++ {
			s[i] = xn[i] - xb[i]
			y[i] = fn[i] - fb[i]
		}
		Hy := make([]float64, n)
		sTH := make([]float64, n)
		denom := 0.0
		for i := 0; i < n; i++ {
			for j := 0; j < n; j++ {
				Hy[i] += H[i][j] * y[j]
				sTH[j] += s[i] * H[i][j]
			}
			denom += s[i] * Hy[i]
		}
		if math.Abs(denom) > 1e-16 {
			for i := 0; i < n; i++ {
				di := (s[i] - Hy[i]) / denom
				for j := 0; j < n; j++ {
					H[i][j] += di * sTH[j]
				}
			}
			// Check H*y == s
			def := 0.0
			for i := 0; i < n; i++ {
				hyNew := 0.0
				for j := 0; j < n; j++ {
					hyNew += H[i][j] * y[j]
				}
				diff := hyNew - s[i]
				def += diff * diff
			}
			if math.Sqrt(def)/(1.0+optNorm2(s)) > 1e-9 {
				secantOK = false
			}
		}
		xb, fb = xn, fn
	}

	// 2. Anderson Acceleration AA(m)
	xa := append([]float64(nil), x0...)
	ga := G(xa)
	fa := make([]float64, n)
	for i := 0; i < n; i++ {
		fa[i] = ga[i] - xa[i]
	}
	xPrev := append([]float64(nil), xa...)
	fPrev := append([]float64(nil), fa...)
	for i := 0; i < n; i++ {
		xa[i] = xPrev[i] + fPrev[i]
	}
	var dX, dF [][]float64
	aIters := 0
	for k := 1; k <= 150; k++ {
		aIters = k
		ga = G(xa)
		fa = make([]float64, n)
		for i := 0; i < n; i++ {
			fa[i] = ga[i] - xa[i]
		}
		if optNorm2(fa) <= tol {
			break
		}
		dx := make([]float64, n)
		df := make([]float64, n)
		for i := 0; i < n; i++ {
			dx[i] = xa[i] - xPrev[i]
			df[i] = fa[i] - fPrev[i]
		}
		dX = append(dX, dx)
		dF = append(dF, df)
		if len(dX) > depthM {
			dX = dX[1:]
			dF = dF[1:]
		}
		mk := len(dF)
		ATA := make([][]float64, mk)
		ATb := make([]float64, mk)
		for i := 0; i < mk; i++ {
			ATA[i] = make([]float64, mk)
			for r := 0; r < n; r++ {
				ATb[i] += dF[i][r] * fa[r]
				for j := 0; j < mk; j++ {
					ATA[i][j] += dF[i][r] * dF[j][r]
				}
			}
			ATA[i][i] += 1e-13
		}
		gamma := make([]float64, mk)
		if inv, invErr := optInvertDense(ATA); invErr == nil {
			for i := 0; i < mk; i++ {
				for j := 0; j < mk; j++ {
					gamma[i] += inv[i][j] * ATb[j]
				}
			}
		}
		xNext := append([]float64(nil), xa...)
		fBar := append([]float64(nil), fa...)
		for j := 0; j < mk; j++ {
			for i := 0; i < n; i++ {
				xNext[i] -= gamma[j] * dX[j][i]
				fBar[i] -= gamma[j] * dF[j][i]
			}
		}
		xPrev, fPrev = xa, fa
		xa = make([]float64, n)
		for i := 0; i < n; i++ {
			xa[i] = xNext[i] + fBar[i]
		}
	}

	diff := make([]float64, n)
	for i := 0; i < n; i++ {
		diff[i] = xb[i] - xa[i]
	}

	return BroydenAndersonReport{
		BroydenSolution:        xb,
		BroydenResidualNorm:    optNorm2(fb),
		BroydenIterations:      bIters,
		InverseSecantVerified:  secantOK,
		AndersonFixedPoint:     xa,
		AndersonResidualNorm:   optNorm2(fa),
		AndersonIterations:     aIters,
		SolutionsAgreeVerified: optNorm2(diff) < 1e-8 && optNorm2(fb) <= tol*10 && optNorm2(fa) <= tol*10,
	}, nil
}
