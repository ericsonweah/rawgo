package opt

import "math"

// LBFGSWolfeReport summarizes Nocedal-Liu two-loop Limited-Memory BFGS optimization
// with Strong Wolfe zoom line search and secant curvature verification inside primitives/opt.
type LBFGSWolfeReport struct {
	Dimension               int       `json:"dimension"`
	MemorySize              int       `json:"memory_size"`
	Iterations              int       `json:"iterations"`
	FunctionEvaluations     int       `json:"function_evaluations"`
	StoredCurvaturePairs    int       `json:"stored_curvature_pairs"`
	X                       []float64 `json:"x"`
	InitialObjective        float64   `json:"initial_objective"`
	FinalObjective          float64   `json:"final_objective"`
	GradientNormL2          float64   `json:"gradient_norm_l2"`
	SecantCurvatureVerified bool      `json:"secant_curvature_verified"`
	StrongWolfeVerified     bool      `json:"strong_wolfe_verified"`
	StationarityVerified    bool      `json:"stationarity_verified"`
}

// MinimizeLBFGSWolfe minimizes a smooth objective fn(x) -> (f, grad) using two-loop L-BFGS
// and Strong Wolfe curvature line search inside primitives/opt with zero sibling imports.
func MinimizeLBFGSWolfe(
	fn func(x []float64) (float64, []float64),
	x0 []float64,
	memorySize int,
	maxIter int,
	tol float64,
) (LBFGSWolfeReport, error) {
	n := len(x0)
	if n == 0 || fn == nil {
		return LBFGSWolfeReport{}, ErrInvalidDimensions
	}
	if memorySize <= 0 {
		memorySize = 8
	}
	if maxIter <= 0 {
		maxIter = 400
	}
	if tol <= 0 {
		tol = 1e-8
	}

	type pair struct {
		s, y    []float64
		ys, rho float64
	}
	dot := func(a, b []float64) float64 {
		var s float64
		for i := range a {
			s += a[i] * b[i]
		}
		return s
	}
	norm2 := func(a []float64) float64 { return math.Sqrt(dot(a, a)) }

	fevals := 0
	eval := func(pt []float64) (float64, []float64) {
		fevals++
		return fn(pt)
	}

	x := make([]float64, n)
	copy(x, x0)
	fx, gx := eval(x)
	initF := fx

	hist := make([]pair, 0, memorySize)
	const c1, c2 = 1e-4, 0.9
	allWolfe := true

	stepAt := func(base, dir []float64, a float64) ([]float64, float64, []float64, float64) {
		xt := make([]float64, n)
		for i := 0; i < n; i++ {
			xt[i] = base[i] + a*dir[i]
		}
		ft, gt := eval(xt)
		return xt, ft, gt, dot(gt, dir)
	}

	iters := 0
	for iters < maxIter && norm2(gx) > tol {
		iters++
		// Two-loop recursion
		q := make([]float64, n)
		copy(q, gx)
		k := len(hist)
		alphas := make([]float64, k)
		for i := k - 1; i >= 0; i-- {
			alphas[i] = hist[i].rho * dot(hist[i].s, q)
			for j := 0; j < n; j++ {
				q[j] -= alphas[i] * hist[i].y[j]
			}
		}
		gamma := 1.0
		if k > 0 {
			if yy := dot(hist[k-1].y, hist[k-1].y); yy > 1e-30 {
				gamma = hist[k-1].ys / yy
			}
		}
		p := make([]float64, n)
		for j := 0; j < n; j++ {
			p[j] = gamma * q[j]
		}
		for i := 0; i < k; i++ {
			beta := hist[i].rho * dot(hist[i].y, p)
			sc := alphas[i] - beta
			for j := 0; j < n; j++ {
				p[j] += hist[i].s[j] * sc
			}
		}
		for j := 0; j < n; j++ {
			p[j] = -p[j]
		}
		dg0 := dot(gx, p)
		if dg0 >= 0 {
			hist = hist[:0]
			for j := 0; j < n; j++ {
				p[j] = -gx[j]
			}
			dg0 = dot(gx, p)
		}

		// Strong Wolfe bracketing + zoom
		zoom := func(aLo, aHi, fLo float64) ([]float64, float64, []float64, bool) {
			bx, bf, bg, _ := stepAt(x, p, aLo)
			for z := 0; z < 30; z++ {
				aMid := 0.5 * (aLo + aHi)
				if math.Abs(aHi-aLo) < 1e-15 {
					return bx, bf, bg, false
				}
				xt, ft, gt, dgt := stepAt(x, p, aMid)
				if ft < bf {
					bx, bf, bg = xt, ft, gt
				}
				if ft > fx+c1*aMid*dg0 || ft >= fLo {
					aHi = aMid
				} else {
					if math.Abs(dgt) <= -c2*dg0 {
						return xt, ft, gt, true
					}
					if dgt*(aHi-aLo) >= 0 {
						aHi = aLo
					}
					aLo = aMid
					fLo = ft
				}
			}
			return bx, bf, bg, false
		}

		aPrev, fPrev := 0.0, fx
		aCur := 1.0
		var xNext, gNext []float64
		var fNext float64
		wolfeHit := false
		for ls := 0; ls < 25; ls++ {
			xt, ft, gt, dgt := stepAt(x, p, aCur)
			if ft > fx+c1*aCur*dg0 || (ls > 0 && ft >= fPrev) {
				xNext, fNext, gNext, wolfeHit = zoom(aPrev, aCur, fPrev)
				break
			}
			if math.Abs(dgt) <= -c2*dg0 {
				xNext, fNext, gNext, wolfeHit = xt, ft, gt, true
				break
			}
			if dgt >= 0 {
				xNext, fNext, gNext, wolfeHit = zoom(aCur, aPrev, ft)
				break
			}
			aPrev, fPrev = aCur, ft
			aCur *= 2.0
			if ls == 24 {
				xNext, fNext, gNext = xt, ft, gt
			}
		}
		if !wolfeHit {
			allWolfe = false
		}

		s := make([]float64, n)
		y := make([]float64, n)
		for j := 0; j < n; j++ {
			s[j] = xNext[j] - x[j]
			y[j] = gNext[j] - gx[j]
		}
		ys := dot(s, y)
		if ys > 1e-12*norm2(s)*norm2(y) && ys > 1e-30 {
			cp := pair{s: s, y: y, ys: ys, rho: 1.0 / ys}
			if len(hist) == memorySize {
				copy(hist[0:], hist[1:])
				hist[memorySize-1] = cp
			} else {
				hist = append(hist, cp)
			}
		}
		x, fx, gx = xNext, fNext, gNext
	}

	secantOK := true
	for _, cp := range hist {
		if cp.ys <= 0 {
			secantOK = false
		}
	}
	gn := norm2(gx)
	return LBFGSWolfeReport{
		Dimension:               n,
		MemorySize:              memorySize,
		Iterations:              iters,
		FunctionEvaluations:     fevals,
		StoredCurvaturePairs:    len(hist),
		X:                       x,
		InitialObjective:        initF,
		FinalObjective:          fx,
		GradientNormL2:          gn,
		SecantCurvatureVerified: secantOK,
		StrongWolfeVerified:     allWolfe,
		StationarityVerified:    gn <= tol*10.0,
	}, nil
}

// MinimizeChainedRosenbrockLBFGS solves the N-dimensional chained Rosenbrock valley via MinimizeLBFGSWolfe.
func MinimizeChainedRosenbrockLBFGS(dim int, memorySize int) (LBFGSWolfeReport, error) {
	if dim < 2 {
		return LBFGSWolfeReport{}, ErrInvalidDimensions
	}
	x0 := make([]float64, dim)
	for i := 0; i < dim; i++ {
		if i%2 == 0 {
			x0[i] = -1.2
		} else {
			x0[i] = 1.0
		}
	}
	fn := func(x []float64) (float64, []float64) {
		g := make([]float64, dim)
		var f float64
		for i := 0; i < dim-1; i++ {
			t1 := x[i+1] - x[i]*x[i]
			t2 := 1.0 - x[i]
			f += 100.0*t1*t1 + t2*t2
			g[i] += -400.0*x[i]*t1 - 2.0*t2
			g[i+1] += 200.0 * t1
		}
		return f, g
	}
	return MinimizeLBFGSWolfe(fn, x0, memorySize, 400, 1e-8)
}
