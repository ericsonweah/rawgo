package opt

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/fista
// (Beck & Teboulle FISTA O(1/k^2) Nesterov proximal gradient with O'Donoghue-Candes restart).

import "math"

// FISTACompositeReport summarizes composite proximal-gradient minimization in primitives/opt.
type FISTACompositeReport struct {
	Dimension                       int       `json:"dimension"`
	Iterations                      int       `json:"iterations"`
	AdaptiveRestarts                int       `json:"adaptive_restarts"`
	FinalObjective                  float64   `json:"final_objective"`
	ProximalGradientNorm            float64   `json:"proximal_gradient_norm"`
	SubdifferentialKKTDefect        float64   `json:"subdifferential_kkt_defect"`
	Solution                        []float64 `json:"solution"`
	QuadraticMajorantVerified       bool      `json:"quadratic_majorant_verified"`
	SubdifferentialKKTVerified      bool      `json:"subdifferential_kkt_verified"`
}

// SolveCompositeFISTA minimizes (1/2)||A*x - b||_2^2 + lambda*||x||_1 using Beck-Teboulle FISTA
// with backtracking quadratic majorization and O'Donoghue-Candes adaptive gradient restart.
func SolveCompositeFISTA(a [][]float64, b []float64, lambda float64, maxIter int, tol float64) (FISTACompositeReport, error) {
	m := len(a)
	if m == 0 || len(b) != m {
		return FISTACompositeReport{}, ErrInvalidDimensions
	}
	n := len(a[0])
	if n == 0 {
		return FISTACompositeReport{}, ErrInvalidDimensions
	}
	for i := 0; i < m; i++ {
		if len(a[i]) != n {
			return FISTACompositeReport{}, ErrInvalidDimensions
		}
	}
	if lambda < 0 {
		lambda = 0
	}
	if maxIter <= 0 {
		maxIter = 1500
	}
	if tol <= 0 {
		tol = 1e-10
	}

	evalSmooth := func(x []float64) (float64, []float64) {
		g := make([]float64, n)
		var f float64
		for i := 0; i < m; i++ {
			var ax float64
			for j := 0; j < n; j++ {
				ax += a[i][j] * x[j]
			}
			r := ax - b[i]
			f += 0.5 * r * r
			for j := 0; j < n; j++ {
				g[j] += a[i][j] * r
			}
		}
		return f, g
	}
	softProx := func(v []float64, step float64) []float64 {
		out := make([]float64, n)
		th := lambda * step
		for j, val := range v {
			if val > th {
				out[j] = val - th
			} else if val < -th {
				out[j] = val + th
			}
		}
		return out
	}
	l1Norm := func(x []float64) float64 {
		var s float64
		for _, v := range x {
			s += math.Abs(v)
		}
		return lambda * s
	}

	L := 1.0
	x := make([]float64, n)
	y := make([]float64, n)
	t := 1.0
	restarts := 0
	majOK := true
	iters := 0

	for iter := 1; iter <= maxIter; iter++ {
		iters = iter
		fy, gy := evalSmooth(y)
		var z []float64
		var fz float64
		for bt := 0; bt < 80; bt++ {
			invL := 1.0 / L
			v := make([]float64, n)
			for j := 0; j < n; j++ {
				v[j] = y[j] - invL*gy[j]
			}
			z = softProx(v, invL)
			fz, _ = evalSmooth(z)
			var lin, sq float64
			for j := 0; j < n; j++ {
				d := z[j] - y[j]
				lin += gy[j] * d
				sq += d * d
			}
			if fz <= fy+lin+0.5*L*sq+1e-13*(1.0+math.Abs(fy)+math.Abs(fz)) {
				break
			}
			L *= 1.8
			if bt == 79 {
				majOK = false
			}
		}

		var dot float64
		for j := 0; j < n; j++ {
			dot += (y[j] - z[j]) * (z[j] - x[j])
		}
		if dot > 0 {
			t = 1.0
			copy(y, z)
			restarts++
		} else {
			tNext := 0.5 * (1.0 + math.Sqrt(1.0+4.0*t*t))
			beta := (t - 1.0) / tNext
			for j := 0; j < n; j++ {
				y[j] = z[j] + beta*(z[j]-x[j])
			}
			t = tNext
		}
		x = z

		_, gx := evalSmooth(x)
		invL := 1.0 / L
		v := make([]float64, n)
		for j := 0; j < n; j++ {
			v[j] = x[j] - invL*gx[j]
		}
		p := softProx(v, invL)
		var pgSq float64
		for j := 0; j < n; j++ {
			g := L * (x[j] - p[j])
			pgSq += g * g
		}
		if math.Sqrt(pgSq) <= tol {
			break
		}
	}

	fx, gx := evalSmooth(x)
	invL := 1.0 / L
	v := make([]float64, n)
	for j := 0; j < n; j++ {
		v[j] = x[j] - invL*gx[j]
	}
	p := softProx(v, invL)
	var pgSq, maxKKT float64
	for j := 0; j < n; j++ {
		g := L * (x[j] - p[j])
		pgSq += g * g
		var def float64
		if math.Abs(x[j]) > 1e-8 {
			sgn := 1.0
			if x[j] < 0 {
				sgn = -1.0
			}
			def = math.Abs(gx[j] + lambda*sgn)
		} else if math.Abs(gx[j]) > lambda {
			def = math.Abs(gx[j]) - lambda
		}
		if def > maxKKT {
			maxKKT = def
		}
	}

	return FISTACompositeReport{
		Dimension:                  n,
		Iterations:                 iters,
		AdaptiveRestarts:           restarts,
		FinalObjective:             fx + l1Norm(x),
		ProximalGradientNorm:       math.Sqrt(pgSq),
		SubdifferentialKKTDefect:   maxKKT,
		Solution:                   x,
		QuadraticMajorantVerified:  majOK,
		SubdifferentialKKTVerified: maxKKT <= math.Max(1e-7, 25.0*tol),
	}, nil
}
