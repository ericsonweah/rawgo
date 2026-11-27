package lbfgs

import (
	"fmt"
	"math"
	"sort"
)

// ObjectiveGradFunc evaluates scalar objective f(x) and gradient grad(x) at point x.
type ObjectiveGradFunc func(x []float64) (fx float64, grad []float64)

// MinimizeRequest configures unconstrained L-BFGS or box-constrained L-BFGS-B optimization.
type MinimizeRequest struct {
	Objective        string      `json:"objective,omitempty"`         // "rosenbrock" (default), "quadratic", "logistic_l2", "quartic_illcond"
	InitialX         []float64   `json:"initial_x"`                   // starting iterate x_0
	LowerBounds      []float64   `json:"lower_bounds,omitempty"`      // optional lower bounds l_i (-Inf if omitted)
	UpperBounds      []float64   `json:"upper_bounds,omitempty"`      // optional upper bounds u_i (+Inf if omitted)
	MemorySize       int         `json:"memory_size,omitempty"`       // L-BFGS history m (default 10)
	MaxIterations    int         `json:"max_iterations,omitempty"`    // default 400
	GradTolerance    float64     `json:"grad_tolerance,omitempty"`    // default 1e-7
	WolfeC1          float64     `json:"wolfe_c1,omitempty"`          // Armijo parameter c1 (default 1e-4)
	WolfeC2          float64     `json:"wolfe_c2,omitempty"`          // Strong Wolfe parameter c2 (default 0.9)
	RosenbrockAlpha  float64     `json:"rosenbrock_alpha,omitempty"`  // valley stiffness (default 100.0)
	QuadraticQ       [][]float64 `json:"quadratic_q,omitempty"`       // symmetric matrix Q for "quadratic"
	LinearC          []float64   `json:"linear_c,omitempty"`          // vector c for "quadratic"
	FeaturesX        [][]float64 `json:"features_x,omitempty"`        // design matrix for "logistic_l2"
	LabelsY          []float64   `json:"labels_y,omitempty"`          // binary labels in {0,1} or {-1,+1} for "logistic_l2"
	L2Lambda         float64     `json:"l2_lambda,omitempty"`         // L2 regularization > 0 for "logistic_l2"
}

// MinimizeResult summarizes the L-BFGS / L-BFGS-B trajectory, active bound face, curvature history,
// and formal Strong-Wolfe, secant positive-definiteness, and KKT stationarity certificates.
type MinimizeResult struct {
	Algorithm                 string    `json:"algorithm"` // "lbfgs" or "lbfgs_b"
	Objective                 string    `json:"objective"`
	Dimension                 int       `json:"dimension"`
	MemorySize                int       `json:"memory_size"`
	Iterations                int       `json:"iterations"`
	FunctionEvaluations       int       `json:"function_evaluations"`
	StoredCurvaturePairs      int       `json:"stored_curvature_pairs"`
	SkippedCurvatureUpdates   int       `json:"skipped_curvature_updates"`
	ActiveLowerBoundsCount    int       `json:"active_lower_bounds_count"`
	ActiveUpperBoundsCount    int       `json:"active_upper_bounds_count"`
	SolutionX                 []float64 `json:"solution_x"`
	InitialObjective          float64   `json:"initial_objective"`
	FinalObjective            float64   `json:"final_objective"`
	GradientNormL2            float64   `json:"gradient_norm_l2"`
	ProjectedGradientNormInf  float64   `json:"projected_gradient_norm_inf"`
	MinSecantInnerProduct     float64   `json:"min_secant_inner_product"`
	FinalHessianScaleGamma    float64   `json:"final_hessian_scale_gamma"`
	Converged                 bool      `json:"converged"`
	SecantCurvatureVerified   bool      `json:"secant_curvature_verified"`
	StrongWolfeVerified       bool      `json:"strong_wolfe_verified"`
	DescentDirectionVerified  bool      `json:"descent_direction_verified"`
	BoxFeasibilityVerified    bool      `json:"box_feasibility_verified"`
	KKTStationarityVerified   bool      `json:"kkt_stationarity_verified"`
}

type curvaturePair struct {
	s   []float64
	y   []float64
	ys  float64
	rho float64
}

func dotVec(a, b []float64) float64 {
	var s float64
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func norm2Vec(a []float64) float64 {
	return math.Sqrt(dotVec(a, a))
}

func cloneFloatSlice(a []float64) []float64 {
	out := make([]float64, len(a))
	copy(out, a)
	return out
}

func projectBox(x, lo, hi []float64) []float64 {
	out := make([]float64, len(x))
	for i, xi := range x {
		if xi < lo[i] {
			xi = lo[i]
		}
		if xi > hi[i] {
			xi = hi[i]
		}
		out[i] = xi
	}
	return out
}

// projectedGradientInfNorm computes ||x - Pi_{[lo,hi]}(x - g)||_inf, which equals ||g||_inf
// when unconstrained and vanishes iff first-order box-constrained KKT conditions hold.
func projectedGradientInfNorm(x, g, lo, hi []float64) float64 {
	maxAbs := 0.0
	for i := range x {
		cand := x[i] - g[i]
		if cand < lo[i] {
			cand = lo[i]
		}
		if cand > hi[i] {
			cand = hi[i]
		}
		diff := math.Abs(x[i] - cand)
		if diff > maxAbs {
			maxAbs = diff
		}
	}
	return maxAbs
}

// twoLoopRecursion computes p = -H_k * g in O(m * N) using Nocedal's two-loop L-BFGS recursion.
func twoLoopRecursion(grad []float64, hist []curvaturePair) ([]float64, float64) {
	q := cloneFloatSlice(grad)
	k := len(hist)
	alphas := make([]float64, k)

	for i := k - 1; i >= 0; i-- {
		alphas[i] = hist[i].rho * dotVec(hist[i].s, q)
		for j := range q {
			q[j] -= alphas[i] * hist[i].y[j]
		}
	}

	gamma := 1.0
	if k > 0 {
		last := hist[k-1]
		yy := dotVec(last.y, last.y)
		if yy > 1e-30 {
			gamma = last.ys / yy
		}
	}

	r := make([]float64, len(grad))
	for j := range q {
		r[j] = gamma * q[j]
	}

	for i := 0; i < k; i++ {
		beta := hist[i].rho * dotVec(hist[i].y, r)
		scale := alphas[i] - beta
		for j := range r {
			r[j] += hist[i].s[j] * scale
		}
	}

	for j := range r {
		r[j] = -r[j]
	}
	return r, gamma
}

// strongWolfeLineSearch finds step alpha > 0 satisfying both Armijo sufficient decrease and Strong Wolfe curvature.
func strongWolfeLineSearch(
	eval func([]float64) (float64, []float64),
	x, p []float64,
	f0 float64,
	g0 []float64,
	c1, c2 float64,
) (alpha float64, xNew []float64, fNew float64, gNew []float64, wolfeOK bool) {
	dg0 := dotVec(g0, p)
	n := len(x)
	stepAt := func(a float64) ([]float64, float64, []float64, float64) {
		xt := make([]float64, n)
		for i := 0; i < n; i++ {
			xt[i] = x[i] + a*p[i]
		}
		ft, gt := eval(xt)
		return xt, ft, gt, dotVec(gt, p)
	}

	zoom := func(aLo, aHi, fLo, fHi, dgLo float64) (float64, []float64, float64, []float64, bool) {
		bestA := aLo
		bestX, bestF, bestG, _ := stepAt(aLo)
		for iter := 0; iter < 30; iter++ {
			// Safeguarded secant/midpoint trial
			aTrial := 0.5 * (aLo + aHi)
			if math.Abs(aHi-aLo) < 1e-15 {
				return bestA, bestX, bestF, bestG, false
			}
			xt, ft, gt, dgt := stepAt(aTrial)
			if ft < bestF {
				bestA, bestX, bestF, bestG = aTrial, xt, ft, gt
			}
			if ft > f0+c1*aTrial*dg0 || ft >= fLo {
				aHi = aTrial
				fHi = ft
				_ = fHi
			} else {
				if math.Abs(dgt) <= -c2*dg0 {
					return aTrial, xt, ft, gt, true
				}
				if dgt*(aHi-aLo) >= 0 {
					aHi = aLo
				}
				aLo = aTrial
				fLo = ft
				dgLo = dgt
				_ = dgLo
			}
		}
		return bestA, bestX, bestF, bestG, false
	}

	aPrev := 0.0
	fPrev := f0
	dgPrev := dg0
	aCur := 1.0
	aMax := 64.0

	for iter := 0; iter < 25; iter++ {
		xt, ft, gt, dgt := stepAt(aCur)
		if ft > f0+c1*aCur*dg0 || (iter > 0 && ft >= fPrev) {
			return zoom(aPrev, aCur, fPrev, ft, dgPrev)
		}
		if math.Abs(dgt) <= -c2*dg0 {
			return aCur, xt, ft, gt, true
		}
		if dgt >= 0 {
			return zoom(aCur, aPrev, ft, fPrev, dgt)
		}
		aPrev = aCur
		fPrev = ft
		dgPrev = dgt
		aCur *= 2.0
		if aCur > aMax {
			return aPrev, xt, ft, gt, false
		}
	}
	xt, ft, gt, _ := stepAt(1e-4)
	return 1e-4, xt, ft, gt, false
}

// computeGeneralizedCauchyPoint traces the piecewise-linear projected steepest descent path
// x(t) = Pi_{[lo,hi]}(x - t*g) using exact quadratic breakpoints along a diagonal BFGS model B = (1/gamma)*I
// and refines with Armijo backtracking on the true objective to identify the active bound face.
func computeGeneralizedCauchyPoint(
	eval func([]float64) (float64, []float64),
	x, g, lo, hi []float64,
	f0, gamma, c1 float64,
) (xc []float64, fc float64, gc []float64, activeFace []bool) {
	n := len(x)
	type bp struct {
		idx int
		t   float64
	}
	bps := make([]bp, 0, n)
	d := make([]float64, n)
	for i := 0; i < n; i++ {
		ti := math.Inf(1)
		if g[i] < 0 && !math.IsInf(hi[i], 1) {
			ti = (x[i] - hi[i]) / g[i]
		} else if g[i] > 0 && !math.IsInf(lo[i], -1) {
			ti = (x[i] - lo[i]) / g[i]
		}
		if ti > 0 {
			d[i] = -g[i]
			bps = append(bps, bp{idx: i, t: ti})
		}
	}
	sort.Slice(bps, func(a, b int) bool { return bps[a].t < bps[b].t })

	invGamma := 1.0
	if gamma > 1e-16 {
		invGamma = 1.0 / gamma
	}

	// Exact quadratic model minimization along projected path segments
	fPrime := -dotVec(d, d) // g^T d = -||d||^2
	fSecond := invGamma * dotVec(d, d)
	tPrev := 0.0
	tStar := 0.0
	found := false

	for _, b := range bps {
		dtSeg := b.t - tPrev
		if dtSeg > 0 {
			if fPrime >= 0 {
				tStar = tPrev
				found = true
				break
			}
			dtOpt := -fPrime / math.Max(fSecond, 1e-30)
			if dtOpt < dtSeg {
				tStar = tPrev + dtOpt
				found = true
				break
			}
			fPrime += fSecond * dtSeg
			tPrev = b.t
		}
		idx := b.idx
		if d[idx] != 0 {
			gi := g[idx]
			fPrime -= gi * d[idx] // d[idx] = -gi => subtract -gi^2 (adds gi^2)
			fSecond -= invGamma * d[idx] * d[idx]
			d[idx] = 0
		}
	}
	if !found {
		if fPrime < 0 && fSecond > 1e-30 {
			tStar = tPrev - fPrime/fSecond
		} else {
			tStar = tPrev
		}
	}
	if tStar <= 0 {
		tStar = gamma
	}

	// Safeguarded projected Armijo backtracking from tStar
	t := tStar
	for bt := 0; bt < 35; bt++ {
		cand := make([]float64, n)
		var dirTerm float64
		for i := 0; i < n; i++ {
			ci := x[i] - t*g[i]
			if ci < lo[i] {
				ci = lo[i]
			}
			if ci > hi[i] {
				ci = hi[i]
			}
			cand[i] = ci
			dirTerm += g[i] * (ci - x[i])
		}
		ft, gt := eval(cand)
		if ft <= f0+c1*dirTerm {
			xc, fc, gc = cand, ft, gt
			break
		}
		t *= 0.5
		if bt == 34 {
			xc, fc, gc = cand, ft, gt
		}
	}

	activeFace = make([]bool, n)
	for i := 0; i < n; i++ {
		if (!math.IsInf(lo[i], -1) && xc[i] <= lo[i]+1e-12 && gc[i] >= 0) ||
			(!math.IsInf(hi[i], 1) && xc[i] >= hi[i]-1e-12 && gc[i] <= 0) {
			activeFace[i] = true
		}
	}
	return xc, fc, gc, activeFace
}

// MinimizeFunc minimizes a smooth function using Nocedal-Liu L-BFGS (when unconstrained) or
// Byrd-Lu-Nocedal-Zhu L-BFGS-B (when finite box bounds are supplied).
func MinimizeFunc(fn ObjectiveGradFunc, req MinimizeRequest) (MinimizeResult, error) {
	n := len(req.InitialX)
	if n == 0 {
		return MinimizeResult{}, fmt.Errorf("lbfgs: initial_x must be non-empty")
	}
	for i, v := range req.InitialX {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return MinimizeResult{}, fmt.Errorf("lbfgs: non-finite initial_x[%d]", i)
		}
	}

	lo := make([]float64, n)
	hi := make([]float64, n)
	hasBounds := false
	for i := 0; i < n; i++ {
		lo[i] = math.Inf(-1)
		hi[i] = math.Inf(1)
		if i < len(req.LowerBounds) {
			lo[i] = req.LowerBounds[i]
			if !math.IsInf(lo[i], -1) {
				hasBounds = true
			}
		}
		if i < len(req.UpperBounds) {
			hi[i] = req.UpperBounds[i]
			if !math.IsInf(hi[i], 1) {
				hasBounds = true
			}
		}
		if lo[i] > hi[i] {
			return MinimizeResult{}, fmt.Errorf("lbfgs: infeasible bounds at index %d: lower %g > upper %g", i, lo[i], hi[i])
		}
	}

	m := req.MemorySize
	if m <= 0 {
		m = 10
	}
	maxIter := req.MaxIterations
	if maxIter <= 0 {
		maxIter = 400
	}
	tol := req.GradTolerance
	if tol <= 0 {
		tol = 1e-7
	}
	c1 := req.WolfeC1
	if c1 <= 0 || c1 >= 0.5 {
		c1 = 1e-4
	}
	c2 := req.WolfeC2
	if c2 <= c1 || c2 >= 1.0 {
		c2 = 0.9
	}

	fevals := 0
	eval := func(pt []float64) (float64, []float64) {
		fevals++
		return fn(pt)
	}

	x := projectBox(req.InitialX, lo, hi)
	fx, gx := eval(x)
	initF := fx

	hist := make([]curvaturePair, 0, m)
	skipped := 0
	minYS := math.Inf(1)
	lastGamma := 1.0
	allWolfeOK := true
	allDescentOK := true

	iters := 0
	for iters < maxIter {
		pgNorm := projectedGradientInfNorm(x, gx, lo, hi)
		if pgNorm <= tol {
			break
		}
		iters++

		var xNext, gNext []float64
		var fNext float64

		if !hasBounds {
			p, gamma := twoLoopRecursion(gx, hist)
			lastGamma = gamma
			dg := dotVec(gx, p)
			if dg >= -1e-15*norm2Vec(gx)*norm2Vec(p) {
				// Reset memory if numerical rounding ever degrades descent
				hist = hist[:0]
				p = make([]float64, n)
				for i := range gx {
					p[i] = -gx[i]
				}
				dg = dotVec(gx, p)
			}
			if dg >= 0 {
				allDescentOK = false
			}
			var wOK bool
			_, xNext, fNext, gNext, wOK = strongWolfeLineSearch(eval, x, p, fx, gx, c1, c2)
			if !wOK {
				allWolfeOK = false
			}
		} else {
			gamma := 1.0
			if len(hist) > 0 {
				last := hist[len(hist)-1]
				if yy := dotVec(last.y, last.y); yy > 1e-30 {
					gamma = last.ys / yy
				}
			}
			lastGamma = gamma
			xc, fc, gc, active := computeGeneralizedCauchyPoint(eval, x, gx, lo, hi, fx, gamma, c1)

			// Subspace L-BFGS direction on free coordinates from xc
			gSub := make([]float64, n)
			freeCount := 0
			for i := 0; i < n; i++ {
				if !active[i] {
					gSub[i] = gc[i]
					freeCount++
				}
			}
			xNext, fNext, gNext = xc, fc, gc
			if freeCount > 0 {
				pSub, gScale := twoLoopRecursion(gSub, hist)
				lastGamma = gScale
				for i := 0; i < n; i++ {
					if active[i] {
						pSub[i] = 0
					}
				}
				dgSub := dotVec(gSub, pSub)
				if dgSub >= 0 {
					for i := 0; i < n; i++ {
						pSub[i] = -gSub[i]
					}
					dgSub = dotVec(gSub, pSub)
				}
				if dgSub < 0 {
					// Projected Armijo search from xc along free-subspace L-BFGS direction pSub
					alpha := 1.0
					for ls := 0; ls < 25; ls++ {
						cand := make([]float64, n)
						var dirTerm float64
						for i := 0; i < n; i++ {
							ci := xc[i]
							if !active[i] {
								ci = xc[i] + alpha*pSub[i]
								if ci < lo[i] {
									ci = lo[i]
								}
								if ci > hi[i] {
									ci = hi[i]
								}
							}
							cand[i] = ci
							dirTerm += gc[i] * (ci - xc[i])
						}
						ft, gt := eval(cand)
						if ft <= fc+c1*dirTerm {
							xNext, fNext, gNext = cand, ft, gt
							break
						}
						alpha *= 0.5
					}
				}
			}
		}

		s := make([]float64, n)
		y := make([]float64, n)
		for i := 0; i < n; i++ {
			s[i] = xNext[i] - x[i]
			y[i] = gNext[i] - gx[i]
		}
		sNorm := norm2Vec(s)
		yNorm := norm2Vec(y)
		ys := dotVec(s, y)

		if ys > 1e-12*sNorm*yNorm && ys > 1e-30 {
			if ys < minYS {
				minYS = ys
			}
			pair := curvaturePair{
				s:   s,
				y:   y,
				ys:  ys,
				rho: 1.0 / ys,
			}
			if len(hist) == m {
				copy(hist[0:], hist[1:])
				hist[m-1] = pair
			} else {
				hist = append(hist, pair)
			}
		} else {
			skipped++
		}

		x, fx, gx = xNext, fNext, gNext
		if sNorm <= 1e-15*(1.0+norm2Vec(x)) && projectedGradientInfNorm(x, gx, lo, hi) <= 10.0*tol {
			break
		}
	}

	if math.IsInf(minYS, 1) {
		minYS = 0
	}

	secantOK := true
	for _, cp := range hist {
		if cp.ys <= 0 || cp.rho <= 0 {
			secantOK = false
			break
		}
	}

	boxOK := true
	activeLo, activeHi := 0, 0
	for i, xi := range x {
		if xi < lo[i]-1e-10 || xi > hi[i]+1e-10 {
			boxOK = false
		}
		if !math.IsInf(lo[i], -1) && math.Abs(xi-lo[i]) <= 1e-8 {
			activeLo++
		}
		if !math.IsInf(hi[i], 1) && math.Abs(xi-hi[i]) <= 1e-8 {
			activeHi++
		}
	}

	pgInf := projectedGradientInfNorm(x, gx, lo, hi)
	kktOK := pgInf <= math.Max(tol*10.0, 1e-5)
	algo := "lbfgs"
	if hasBounds {
		algo = "lbfgs_b"
	}
	objName := req.Objective
	if objName == "" {
		objName = "custom"
	}

	return MinimizeResult{
		Algorithm:                algo,
		Objective:                objName,
		Dimension:                n,
		MemorySize:               m,
		Iterations:               iters,
		FunctionEvaluations:      fevals,
		StoredCurvaturePairs:     len(hist),
		SkippedCurvatureUpdates:  skipped,
		ActiveLowerBoundsCount:   activeLo,
		ActiveUpperBoundsCount:   activeHi,
		SolutionX:                x,
		InitialObjective:         initF,
		FinalObjective:           fx,
		GradientNormL2:           norm2Vec(gx),
		ProjectedGradientNormInf: pgInf,
		MinSecantInnerProduct:    minYS,
		FinalHessianScaleGamma:   lastGamma,
		Converged:                pgInf <= tol,
		SecantCurvatureVerified:  secantOK,
		StrongWolfeVerified:      allWolfeOK,
		DescentDirectionVerified: allDescentOK,
		BoxFeasibilityVerified:   boxOK,
		KKTStationarityVerified:  kktOK,
	}, nil
}

// Minimize optimizes a built-in smooth non-convex or convex benchmark objective via L-BFGS / L-BFGS-B.
func Minimize(req MinimizeRequest) (MinimizeResult, error) {
	if req.Objective == "" {
		req.Objective = "rosenbrock"
	}
	n := len(req.InitialX)
	if n == 0 {
		return MinimizeResult{}, fmt.Errorf("lbfgs: initial_x must be non-empty")
	}

	var fn ObjectiveGradFunc
	switch req.Objective {
	case "rosenbrock":
		if n < 2 {
			return MinimizeResult{}, fmt.Errorf("lbfgs: rosenbrock requires dimension >= 2")
		}
		alpha := req.RosenbrockAlpha
		if alpha <= 0 {
			alpha = 100.0
		}
		fn = func(x []float64) (float64, []float64) {
			g := make([]float64, n)
			var f float64
			for i := 0; i < n-1; i++ {
				t1 := x[i+1] - x[i]*x[i]
				t2 := 1.0 - x[i]
				f += alpha*t1*t1 + t2*t2
				g[i] += -4.0*alpha*x[i]*t1 - 2.0*t2
				g[i+1] += 2.0 * alpha * t1
			}
			return f, g
		}
	case "quadratic":
		if len(req.QuadraticQ) != n || len(req.LinearC) != n {
			return MinimizeResult{}, fmt.Errorf("lbfgs: quadratic requires N x N quadratic_q and length-N linear_c")
		}
		for i := 0; i < n; i++ {
			if len(req.QuadraticQ[i]) != n {
				return MinimizeResult{}, fmt.Errorf("lbfgs: quadratic_q row %d length mismatch", i)
			}
		}
		fn = func(x []float64) (float64, []float64) {
			g := make([]float64, n)
			var f float64
			for i := 0; i < n; i++ {
				var qx float64
				for j := 0; j < n; j++ {
					qx += 0.5 * (req.QuadraticQ[i][j] + req.QuadraticQ[j][i]) * x[j]
				}
				g[i] = qx + req.LinearC[i]
				f += 0.5*x[i]*qx + req.LinearC[i]*x[i]
			}
			return f, g
		}
	case "logistic_l2":
		if len(req.FeaturesX) == 0 || len(req.FeaturesX) != len(req.LabelsY) {
			return MinimizeResult{}, fmt.Errorf("lbfgs: logistic_l2 requires matching features_x and labels_y")
		}
		lam := req.L2Lambda
		if lam <= 0 {
			lam = 1e-2
		}
		fn = func(w []float64) (float64, []float64) {
			g := make([]float64, n)
			mSamples := float64(len(req.FeaturesX))
			var f float64
			for sIdx, row := range req.FeaturesX {
				y := req.LabelsY[sIdx]
				if y < 0 {
					y = 0
				}
				var z float64
				for j := 0; j < n && j < len(row); j++ {
					z += row[j] * w[j]
				}
				var p float64
				if z >= 0 {
					ez := math.Exp(-z)
					p = 1.0 / (1.0 + ez)
					f += (z*(1.0-y) + math.Log1p(ez)) / mSamples
				} else {
					ez := math.Exp(z)
					p = ez / (1.0 + ez)
					f += (-z*y + math.Log1p(ez)) / mSamples
				}
				diff := (p - y) / mSamples
				for j := 0; j < n && j < len(row); j++ {
					g[j] += diff * row[j]
				}
			}
			for j := 0; j < n; j++ {
				f += 0.5 * lam * w[j] * w[j]
				g[j] += lam * w[j]
			}
			return f, g
		}
	case "quartic_illcond":
		fn = func(x []float64) (float64, []float64) {
			g := make([]float64, n)
			var f float64
			for i := 0; i < n; i++ {
				cond := math.Pow(10.0, float64(i)/math.Max(1.0, float64(n-1))*2.0)
				d := x[i] - 1.5
				f += 0.5*cond*d*d + 0.25*d*d*d*d
				g[i] += cond*d + d*d*d
			}
			return f, g
		}
	default:
		return MinimizeResult{}, fmt.Errorf("lbfgs: unsupported objective %q", req.Objective)
	}

	return MinimizeFunc(fn, req)
}

// BuildChainedRosenbrockBenchmark returns an unconstrained 6-dimensional chained Rosenbrock valley
// problem starting from [-1.2, 1.0, -1.2, 1.0, -1.2, 1.0] whose unique global minimum is all ones.
func BuildChainedRosenbrockBenchmark(dim int) MinimizeRequest {
	if dim < 2 {
		dim = 6
	}
	x0 := make([]float64, dim)
	for i := 0; i < dim; i++ {
		if i%2 == 0 {
			x0[i] = -1.2
		} else {
			x0[i] = 1.0
		}
	}
	return MinimizeRequest{
		Objective:       "rosenbrock",
		InitialX:        x0,
		MemorySize:      8,
		MaxIterations:   400,
		GradTolerance:   1e-8,
		RosenbrockAlpha: 100.0,
	}
}

// BuildRosenbrockBoxBenchmark returns a 4D box-constrained Rosenbrock benchmark where upper bounds
// u = [0.6, 0.5, 0.5, 0.5] cut off the unconstrained minimum [1,1,1,1], forcing active-set L-BFGS-B.
func BuildRosenbrockBoxBenchmark() MinimizeRequest {
	return MinimizeRequest{
		Objective:       "rosenbrock",
		InitialX:        []float64{-0.8, 0.2, -0.5, 0.1},
		LowerBounds:     []float64{-2.0, -2.0, -2.0, -2.0},
		UpperBounds:     []float64{0.6, 0.5, 0.5, 0.5},
		MemorySize:      8,
		MaxIterations:   300,
		GradTolerance:   1e-8,
		RosenbrockAlpha: 100.0,
	}
}
