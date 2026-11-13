package opt

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/trustregion
// (Trond Steihaug & Philippe Toint Krylov Conjugate-Gradient Trust-Region Newton-CG nonconvex optimizer).

import "math"

// TrustRegionSteihaugReport summarizes second-order Steihaug-Toint TR-NCG optimization in primitives/opt.
type TrustRegionSteihaugReport struct {
	Dimension                    int       `json:"dimension"`
	Iterations                   int       `json:"iterations"`
	AcceptedSteps                int       `json:"accepted_steps"`
	NegativeCurvatureEscapes     int       `json:"negative_curvature_escapes"`
	KrylovCGIterations           int       `json:"krylov_cg_iterations"`
	FinalObjective               float64   `json:"final_objective"`
	FinalGradNorm                float64   `json:"final_grad_norm"`
	FinalMinHessianEigenvalue    float64   `json:"final_min_hessian_eigenvalue"`
	Solution                     []float64 `json:"solution"`
	TrustRegionBoundVerified     bool      `json:"trust_region_bound_verified"`
	FirstOrderStationaryVerified bool      `json:"first_order_stationary_verified"`
	SecondOrderCurvatureVerified bool      `json:"second_order_curvature_verified"`
}

// MinimizeSteihaugTrustRegion minimizes smooth (possibly nonconvex/saddle-ridden) f(x) using
// Steihaug-Toint Truncated Conjugate-Gradient Trust-Region Newton-CG with directional finite-difference H*v.
func MinimizeSteihaugTrustRegion(
	eval func([]float64) float64,
	grad func([]float64) []float64,
	initialX []float64,
	initialRadius float64,
	gradTol float64,
	maxIter int,
) (TrustRegionSteihaugReport, error) {
	n := len(initialX)
	if eval == nil || grad == nil || n == 0 {
		return TrustRegionSteihaugReport{}, ErrInvalidDimensions
	}
	delta := initialRadius
	if delta <= 0 {
		delta = 1.0
	}
	maxDelta := math.Max(100.0, 10.0*delta)
	if gradTol <= 0 {
		gradTol = 1e-10
	}
	curvTol := 1e-7
	if maxIter <= 0 {
		maxIter = 300
	}

	dotP := func(a, b []float64) float64 {
		var s float64
		for i := range a {
			s += a[i] * b[i]
		}
		return s
	}
	nrm := func(a []float64) float64 { return math.Sqrt(dotP(a, a)) }

	hessVec := func(x, v []float64) []float64 {
		nv := nrm(v)
		if nv <= 1e-30 {
			return make([]float64, n)
		}
		eps := 1e-7 * (1.0 + nrm(x)) / nv
		xp := make([]float64, n)
		xm := make([]float64, n)
		for i := 0; i < n; i++ {
			xp[i] = x[i] + eps*v[i]
			xm[i] = x[i] - eps*v[i]
		}
		gp := grad(xp)
		gm := grad(xm)
		out := make([]float64, n)
		inv2 := 1.0 / (2.0 * eps)
		for i := 0; i < n; i++ {
			out[i] = (gp[i] - gm[i]) * inv2
		}
		return out
	}

	minEigAt := func(x []float64) (float64, []float64) {
		h := make([][]float64, n)
		for i := 0; i < n; i++ {
			h[i] = make([]float64, n)
		}
		e := make([]float64, n)
		for col := 0; col < n; col++ {
			e[col] = 1.0
			hv := hessVec(x, e)
			e[col] = 0.0
			for r := 0; r < n; r++ {
				h[r][col] = hv[r]
			}
		}
		bMat, evals := cmaJacobiEigen(h)
		vec := make([]float64, n)
		for r := 0; r < n; r++ {
			vec[r] = bMat[r][0]
		}
		return evals[0], vec
	}

	x := append([]float64(nil), initialX...)
	fx := eval(x)
	gx := grad(x)
	iters, accepted, escapes, cgIters := 0, 0, 0, 0
	boundOK := true

	for iter := 1; iter <= maxIter; iter++ {
		gn := nrm(gx)
		var pStep []float64
		hitBnd := false

		if gn <= gradTol {
			me, mv := minEigAt(x)
			if me >= -curvTol {
				break
			}
			sgn := 1.0
			if dotP(gx, mv) > 0 {
				sgn = -1.0
			}
			pStep = make([]float64, n)
			for i := 0; i < n; i++ {
				pStep[i] = sgn * delta * mv[i]
			}
			escapes++
			hitBnd = true
		} else {
			z := make([]float64, n)
			hz := make([]float64, n)
			r := append([]float64(nil), gx...)
			d := make([]float64, n)
			for i := 0; i < n; i++ {
				d[i] = -gx[i]
			}
			rr := dotP(r, r)
			cgStop := math.Min(0.5, math.Sqrt(gn)) * gn

			for j := 0; j < 2*n; j++ {
				cgIters++
				hd := hessVec(x, d)
				kap := dotP(d, hd)
				if kap <= 0 {
					dd := dotP(d, d)
					zd := dotP(z, d)
					zz := dotP(z, z)
					rt := math.Sqrt(math.Max(0, zd*zd+dd*(delta*delta-zz)))
					t1 := (-zd + rt) / dd
					t2 := (-zd - rt) / dd
					mVal := func(tau float64) float64 {
						var gp, php float64
						for k := 0; k < n; k++ {
							pk := z[k] + tau*d[k]
							gp += gx[k] * pk
							php += pk * (hz[k] + tau*hd[k])
						}
						return gp + 0.5*php
					}
					tau := t1
					if mVal(t2) < mVal(t1) {
						tau = t2
					}
					pStep = make([]float64, n)
					for i := 0; i < n; i++ {
						pStep[i] = z[i] + tau*d[i]
					}
					escapes++
					hitBnd = true
					break
				}
				alpha := rr / kap
				zNext := make([]float64, n)
				for i := 0; i < n; i++ {
					zNext[i] = z[i] + alpha*d[i]
				}
				if nrm(zNext) >= delta {
					dd := dotP(d, d)
					zd := dotP(z, d)
					zz := dotP(z, z)
					tau := (-zd + math.Sqrt(math.Max(0, zd*zd+dd*(delta*delta-zz)))) / dd
					pStep = make([]float64, n)
					for i := 0; i < n; i++ {
						pStep[i] = z[i] + tau*d[i]
					}
					hitBnd = true
					break
				}
				z = zNext
				for i := 0; i < n; i++ {
					hz[i] += alpha * hd[i]
					r[i] += alpha * hd[i]
				}
				rrNew := dotP(r, r)
				if math.Sqrt(rrNew) <= cgStop {
					pStep = z
					break
				}
				beta := rrNew / rr
				for i := 0; i < n; i++ {
					d[i] = -r[i] + beta*d[i]
				}
				rr = rrNew
				if j == 2*n-1 {
					pStep = z
				}
			}
		}

		iters = iter
		pn := nrm(pStep)
		if pn > delta*(1.0+1e-9) {
			boundOK = false
		}
		hp := hessVec(x, pStep)
		pred := -dotP(gx, pStep) - 0.5*dotP(pStep, hp)
		xc := make([]float64, n)
		for i := 0; i < n; i++ {
			xc[i] = x[i] + pStep[i]
		}
		fc := eval(xc)
		rho := 0.0
		if pred > 1e-30 {
			rho = (fx - fc) / pred
		}
		if rho < 0.25 {
			delta *= 0.25
		} else if rho > 0.75 && (hitBnd || pn >= 0.95*delta) {
			delta = math.Min(2.0*delta, maxDelta)
		}
		if rho > 0.1 && fc <= fx {
			x = xc
			fx = fc
			gx = grad(x)
			accepted++
		}
		if delta <= 1e-15*(1.0+nrm(x)) {
			break
		}
	}

	fg := nrm(gx)
	minEig, _ := minEigAt(x)
	return TrustRegionSteihaugReport{
		Dimension:                    n,
		Iterations:                   iters,
		AcceptedSteps:                accepted,
		NegativeCurvatureEscapes:     escapes,
		KrylovCGIterations:           cgIters,
		FinalObjective:               fx,
		FinalGradNorm:                fg,
		FinalMinHessianEigenvalue:    minEig,
		Solution:                     x,
		TrustRegionBoundVerified:     boundOK,
		FirstOrderStationaryVerified: fg <= math.Max(1e-8, 10.0*gradTol),
		SecondOrderCurvatureVerified: minEig >= -curvTol,
	}, nil
}
