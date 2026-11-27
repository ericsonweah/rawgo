package opt

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/pdhg
// (Chambolle & Pock 2011 Primal-Dual Hybrid Gradient with adaptive residual balancing & ergodic gap).

import "math"

// PDHGChambolleReport summarizes 2D Isotropic ROF-TV or L1-TV Chambolle-Pock PDHG optimization in package opt.
type PDHGChambolleReport struct {
	Height                    int         `json:"height"`
	Width                     int         `json:"width"`
	L1DataFidelity            bool        `json:"l1_data_fidelity"`
	OperatorNormK             float64     `json:"operator_norm_k"`
	TauSigmaNormSqProduct     float64     `json:"tau_sigma_norm_sq_product"`
	Iterations                int         `json:"iterations"`
	FinalPrimalObjective      float64     `json:"final_primal_objective"`
	FinalDualObjective        float64     `json:"final_dual_objective"`
	FinalPrimalDualGap        float64     `json:"final_primal_dual_gap"`
	PrimalKKTResidual         float64     `json:"primal_kkt_residual"`
	DualKKTResidual           float64     `json:"dual_kkt_residual"`
	DenoisedImage             [][]float64 `json:"denoised_image"`
	StepSizeStabilityVerified bool        `json:"step_size_stability_verified"`
	PrimalDualGapVerified     bool        `json:"primal_dual_gap_verified"`
	KKTSaddlePointVerified    bool        `json:"kkt_saddle_point_verified"`
}

// SolveChambollePockPDHG solves 2D Isotropic Total-Variation denoising via Chambolle-Pock PDHG:
//   - l1DataFidelity == false: Rudin-Osher-Fatemi (ROF)  min_x 0.5*||x - b||_2^2 + lambda * ||grad x||_{2,1}
//   - l1DataFidelity == true:  Outlier-robust L1-TV      min_x ||x - b||_1       + lambda * ||grad x||_{2,1}
func SolveChambollePockPDHG(image2D [][]float64, lambda float64, l1DataFidelity bool, maxIter int, tol float64) (PDHGChambolleReport, error) {
	h := len(image2D)
	if h < 2 || lambda <= 0 {
		return PDHGChambolleReport{}, ErrInvalidDimensions
	}
	w := len(image2D[0])
	if w < 2 {
		return PDHGChambolleReport{}, ErrInvalidDimensions
	}
	n := h * w
	m := 2 * n
	b := make([]float64, n)
	bMin, bMax := math.Inf(1), math.Inf(-1)
	for r := 0; r < h; r++ {
		if len(image2D[r]) != w {
			return PDHGChambolleReport{}, ErrInvalidDimensions
		}
		for c := 0; c < w; c++ {
			v := image2D[r][c]
			b[r*w+c] = v
			if v < bMin {
				bMin = v
			}
			if v > bMax {
				bMax = v
			}
		}
	}
	if maxIter <= 0 {
		maxIter = 1500
	}
	if tol <= 0 {
		tol = 1e-8
	}

	applyK := func(dst, x []float64) {
		for r := 0; r < h; r++ {
			off := r * w
			for c := 0; c < w; c++ {
				idx := off + c
				if c+1 < w {
					dst[idx] = x[idx+1] - x[idx]
				} else {
					dst[idx] = 0
				}
				if r+1 < h {
					dst[n+idx] = x[idx+w] - x[idx]
				} else {
					dst[n+idx] = 0
				}
			}
		}
	}
	applyKT := func(dst, y []float64) {
		for r := 0; r < h; r++ {
			off := r * w
			for c := 0; c < w; c++ {
				idx := off + c
				var acc float64
				if c+1 < w {
					acc -= y[idx]
				}
				if c > 0 {
					acc += y[idx-1]
				}
				if r+1 < h {
					acc -= y[n+idx]
				}
				if r > 0 {
					acc += y[n+idx-w]
				}
				dst[idx] = acc
			}
		}
	}

	// Power-iteration spectral norm bound for K = grad
	v := make([]float64, n)
	var vSq float64
	for i := 0; i < n; i++ {
		v[i] = math.Sin(float64(i+1)*1.61803398875) + 0.5*math.Cos(float64(i+2)*0.70710678)
		vSq += v[i] * v[i]
	}
	invV := 1.0 / math.Sqrt(vSq)
	for i := range v {
		v[i] *= invV
	}
	kv := make([]float64, m)
	ktkv := make([]float64, n)
	normK := math.Sqrt(8.0)
	for it := 0; it < 120; it++ {
		applyK(kv, v)
		applyKT(ktkv, kv)
		var nSq, ray float64
		for i := 0; i < n; i++ {
			nSq += ktkv[i] * ktkv[i]
			ray += v[i] * ktkv[i]
		}
		nrm := math.Sqrt(nSq)
		if nrm <= 1e-30 {
			break
		}
		var rSq float64
		for i := 0; i < n; i++ {
			d := ktkv[i] - ray*v[i]
			rSq += d * d
		}
		res := math.Sqrt(rSq)
		normK = math.Sqrt(math.Max(0, ray+res)) * 1.0001
		for i := 0; i < n; i++ {
			v[i] = ktkv[i] / nrm
		}
		if res <= 1e-13*ray {
			break
		}
	}

	tau := math.Sqrt(0.95) / normK
	sigma := math.Sqrt(0.95) / normK
	x := append([]float64(nil), b...)
	xBar := append([]float64(nil), b...)
	xNext := make([]float64, n)
	y := make([]float64, m)
	yNext := make([]float64, m)
	kxBar := make([]float64, m)
	kxNext := make([]float64, m)
	kty := make([]float64, n)

	evalPrimal := func(xv, kxv []float64) float64 {
		var fid, tv float64
		for i := 0; i < n; i++ {
			d := xv[i] - b[i]
			if l1DataFidelity {
				fid += math.Abs(d)
			} else {
				fid += 0.5 * d * d
			}
			tv += math.Hypot(kxv[i], kxv[n+i])
		}
		return fid + lambda*tv
	}
	evalDual := func(ktyv []float64) float64 {
		if !l1DataFidelity {
			var sq, dot float64
			for i := 0; i < n; i++ {
				sq += ktyv[i] * ktyv[i]
				dot += ktyv[i] * b[i]
			}
			return -0.5*sq + dot
		}
		var gc float64
		for i := 0; i < n; i++ {
			u := -ktyv[i]
			c1 := u*bMin - (b[i] - bMin)
			c2 := u * b[i]
			c3 := u*bMax - (bMax - b[i])
			gc += math.Max(c1, math.Max(c2, c3))
		}
		return -gc
	}

	alpha := 0.5
	iters := 0
	var pRes, dRes float64

	for it := 1; it <= maxIter; it++ {
		iters = it
		applyK(kxBar, xBar)
		for i := 0; i < n; i++ {
			gx := y[i] + sigma*kxBar[i]
			gy := y[n+i] + sigma*kxBar[n+i]
			mag := math.Hypot(gx, gy)
			if mag > lambda {
				s := lambda / mag
				yNext[i] = gx * s
				yNext[n+i] = gy * s
			} else {
				yNext[i] = gx
				yNext[n+i] = gy
			}
		}

		applyKT(kty, yNext)
		if !l1DataFidelity {
			inv := 1.0 / (1.0 + tau)
			for i := 0; i < n; i++ {
				xNext[i] = ((x[i] - tau*kty[i]) + tau*b[i]) * inv
			}
		} else {
			for i := 0; i < n; i++ {
				diff := (x[i] - tau*kty[i]) - b[i]
				var st float64
				if diff > tau {
					st = diff - tau
				} else if diff < -tau {
					st = diff + tau
				}
				val := b[i] + st
				if val < bMin {
					val = bMin
				} else if val > bMax {
					val = bMax
				}
				xNext[i] = val
			}
		}
		applyK(kxNext, xNext)

		var pSq, dSq float64
		for i := 0; i < n; i++ {
			xBar[i] = 2.0*xNext[i] - x[i]
			rp := (x[i] - xNext[i]) / tau
			pSq += rp * rp
		}
		for j := 0; j < m; j++ {
			rd := (y[j]-yNext[j])/sigma + (kxBar[j] - kxNext[j])
			dSq += rd * rd
		}
		pRes = math.Sqrt(pSq)
		dRes = math.Sqrt(dSq)

		if alpha > 1e-3 {
			if pRes > 2.0*dRes && dRes > 0 {
				tau /= (1.0 - alpha)
				sigma *= (1.0 - alpha)
				alpha *= 0.95
			} else if dRes > 2.0*pRes && pRes > 0 {
				tau *= (1.0 - alpha)
				sigma /= (1.0 - alpha)
				alpha *= 0.95
			}
		}

		copy(x, xNext)
		copy(y, yNext)

		if it >= 12 && math.Max(pRes, dRes) <= tol {
			applyKT(kty, y)
			if evalPrimal(x, kxNext)-evalDual(kty) <= math.Max(10.0*tol, 1e-6) {
				break
			}
		}
	}

	applyK(kxNext, x)
	applyKT(kty, y)
	pObj := evalPrimal(x, kxNext)
	dObj := evalDual(kty)
	gap := math.Max(0, pObj-dObj)
	prod := tau * sigma * normK * normK

	out := make([][]float64, h)
	for r := 0; r < h; r++ {
		out[r] = append([]float64(nil), x[r*w:(r+1)*w]...)
	}

	gapLim := math.Max(5e-5, 200.0*tol*float64(n))
	kktLim := math.Max(5e-5, 50.0*tol*math.Sqrt(float64(n)))
	return PDHGChambolleReport{
		Height:                    h,
		Width:                     w,
		L1DataFidelity:            l1DataFidelity,
		OperatorNormK:             normK,
		TauSigmaNormSqProduct:     prod,
		Iterations:                iters,
		FinalPrimalObjective:      pObj,
		FinalDualObjective:        dObj,
		FinalPrimalDualGap:        gap,
		PrimalKKTResidual:         pRes,
		DualKKTResidual:           dRes,
		DenoisedImage:             out,
		StepSizeStabilityVerified: prod < 1.0,
		PrimalDualGapVerified:     gap <= gapLim,
		KKTSaddlePointVerified:    pRes <= kktLim && dRes <= kktLim,
	}, nil
}
