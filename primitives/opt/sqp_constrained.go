package opt

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/sqp
// (Sequential Quadratic Programming SQP with Active-Set Convex QP, Powell Damped-BFGS, and Maratos SOC).

import "math"

// SQPConstrainedReport summarizes Sequential Quadratic Programming optimization in package opt.
type SQPConstrainedReport struct {
	Dimension                      int       `json:"dimension"`
	Iterations                     int       `json:"iterations"`
	SecondOrderCorrectionsAccepted int       `json:"second_order_corrections_accepted"`
	FinalObjective                 float64   `json:"final_objective"`
	Solution                       []float64 `json:"solution"`
	EqualityMultipliers            []float64 `json:"equality_multipliers,omitempty"`
	InequalityMultipliers          []float64 `json:"inequality_multipliers,omitempty"`
	PrimalFeasibilityInf           float64   `json:"primal_feasibility_inf"`
	LagrangianStationarityInf      float64   `json:"lagrangian_stationarity_inf"`
	ComplementarySlacknessInf      float64   `json:"complementary_slackness_inf"`
	PrimalDualFeasibleVerified     bool      `json:"primal_dual_feasible_verified"`
	KKTStationarityVerified        bool      `json:"kkt_stationarity_verified"`
}

// MinimizeConstrainedSQP minimizes smooth f(x) subject to eq(x) = 0 and ineq(x) <= 0
// using Sequential Quadratic Programming with Powell Damped-BFGS and Han-Powell l1 merit + Maratos SOC.
func MinimizeConstrainedSQP(
	eval func([]float64) float64,
	eq func([]float64) []float64,
	ineq func([]float64) []float64,
	x0 []float64,
	kktTol float64,
	maxIter int,
) (SQPConstrainedReport, error) {
	n := len(x0)
	if eval == nil || n == 0 {
		return SQPConstrainedReport{}, ErrInvalidDimensions
	}
	if kktTol <= 0 {
		kktTol = 1e-8
	}
	if maxIter <= 0 {
		maxIter = 90
	}

	dotP := func(a, b []float64) float64 {
		var s float64
		for i := range a {
			s += a[i] * b[i]
		}
		return s
	}
	cloneV := func(v []float64) []float64 {
		out := make([]float64, len(v))
		copy(out, v)
		return out
	}
	gradF := func(pt []float64) []float64 {
		g := make([]float64, n)
		pr := cloneV(pt)
		for i := 0; i < n; i++ {
			eps := 1e-7 * math.Max(1.0, math.Abs(pt[i]))
			pr[i] = pt[i] + eps
			fp := eval(pr)
			pr[i] = pt[i] - eps
			fm := eval(pr)
			pr[i] = pt[i]
			g[i] = (fp - fm) / (2.0 * eps)
		}
		return g
	}
	jacFn := func(fn func([]float64) []float64, pt []float64) [][]float64 {
		if fn == nil {
			return nil
		}
		base := fn(pt)
		m := len(base)
		j := make([][]float64, m)
		for r := 0; r < m; r++ {
			j[r] = make([]float64, n)
		}
		pr := cloneV(pt)
		for c := 0; c < n; c++ {
			eps := 1e-7 * math.Max(1.0, math.Abs(pt[c]))
			pr[c] = pt[c] + eps
			fp := fn(pr)
			pr[c] = pt[c] - eps
			fm := fn(pr)
			pr[c] = pt[c]
			inv := 1.0 / (2.0 * eps)
			for r := 0; r < m; r++ {
				j[r][c] = (fp[r] - fm[r]) * inv
			}
		}
		return j
	}
	evalEq := func(pt []float64) []float64 {
		if eq == nil {
			return nil
		}
		return eq(pt)
	}
	evalIneq := func(pt []float64) []float64 {
		if ineq == nil {
			return nil
		}
		return ineq(pt)
	}

	x := cloneV(x0)
	ce := evalEq(x)
	ci := evalIneq(x)
	me, mi := len(ce), len(ci)
	lam := make([]float64, me)
	mu := make([]float64, mi)

	bMat := make([][]float64, n)
	for i := 0; i < n; i++ {
		bMat[i] = make([]float64, n)
		bMat[i][i] = 1.0
	}
	rho := 10.0
	socAcc := 0
	iters := 0

	lagGrad := func(g []float64, je, ji [][]float64, l, m []float64) []float64 {
		out := cloneV(g)
		for j, lv := range l {
			for i := 0; i < n; i++ {
				out[i] += lv * je[j][i]
			}
		}
		for k, mv := range m {
			for i := 0; i < n; i++ {
				out[i] += mv * ji[k][i]
			}
		}
		return out
	}
	kktMetrics := func(g, eqV, iqV []float64, je, ji [][]float64, l, m []float64) (float64, float64, float64) {
		gl := lagGrad(g, je, ji, l, m)
		st := 0.0
		for _, v := range gl {
			if math.Abs(v) > st {
				st = math.Abs(v)
			}
		}
		fs := 0.0
		for _, v := range eqV {
			if math.Abs(v) > fs {
				fs = math.Abs(v)
			}
		}
		for _, v := range iqV {
			if v > fs {
				fs = v
			}
		}
		cp := 0.0
		for k, v := range iqV {
			if math.Abs(m[k]*v) > cp {
				cp = math.Abs(m[k] * v)
			}
		}
		return st, fs, cp
	}
	merit := func(pt []float64, pen float64) (float64, float64) {
		fv := eval(pt)
		viol := 0.0
		for _, v := range evalEq(pt) {
			viol += math.Abs(v)
		}
		for _, v := range evalIneq(pt) {
			if v > 0 {
				viol += v
			}
		}
		return fv + pen*viol, viol
	}

	for it := 0; it < maxIter; it++ {
		g := gradF(x)
		ce = evalEq(x)
		ci = evalIneq(x)
		je := jacFn(eq, x)
		ji := jacFn(ineq, x)

		st, fs, cp := kktMetrics(g, ce, ci, je, ji, lam, mu)
		if it > 0 && st <= kktTol && fs <= kktTol && cp <= kktTol {
			break
		}
		iters = it + 1

		p, qpLam, qpMu, actRows := optSolveActiveSetQP(bMat, g, je, ce, ji, ci)

		maxM := 0.0
		for _, v := range qpLam {
			if math.Abs(v) > maxM {
				maxM = math.Abs(v)
			}
		}
		for _, v := range qpMu {
			if math.Abs(v) > maxM {
				maxM = math.Abs(v)
			}
		}
		if maxM+2.0 > rho {
			rho = maxM + 2.0
		}

		phi0, viol0 := merit(x, rho)
		var pBp float64
		for i := 0; i < n; i++ {
			pBp += p[i] * dotP(bMat[i], p)
		}
		gp := dotP(g, p)
		if viol0 > 1e-14 {
			if needed := (gp + 0.5*pBp) / (0.9 * viol0); needed > rho {
				rho = needed + 1.0
				phi0, viol0 = merit(x, rho)
			}
		}
		dirD := gp - rho*viol0
		if dirD >= 0 {
			dirD = -1e-12
		}

		xFull := make([]float64, n)
		for i := 0; i < n; i++ {
			xFull[i] = x[i] + p[i]
		}
		phiFull, violFull := merit(xFull, rho)

		var xNext []float64
		alphaUsed := 1.0
		accepted := false
		if phiFull <= phi0+1e-4*dirD {
			xNext = xFull
			accepted = true
		} else if len(actRows.rows) > 0 && violFull > viol0 {
			cAct := make([]float64, 0, len(actRows.rows))
			cAct = append(cAct, evalEq(xFull)...)
			ciFull := evalIneq(xFull)
			for _, k := range actRows.work {
				cAct = append(cAct, ciFull[k])
			}
			if pSOC, ok := optMinBNormSOC(bMat, actRows.rows, cAct); ok && sqpNorm2(pSOC) <= sqpNorm2(p) {
				xSOC := make([]float64, n)
				for i := 0; i < n; i++ {
					xSOC[i] = xFull[i] + pSOC[i]
				}
				phiSOC, _ := merit(xSOC, rho)
				if phiSOC <= phi0+1e-4*dirD {
					xNext = xSOC
					accepted = true
					socAcc++
				}
			}
		}
		if !accepted {
			al := 0.5
			for ls := 0; ls < 28; ls++ {
				cand := make([]float64, n)
				for i := 0; i < n; i++ {
					cand[i] = x[i] + al*p[i]
				}
				phiC, _ := merit(cand, rho)
				if phiC <= phi0+1e-4*al*dirD {
					xNext = cand
					alphaUsed = al
					accepted = true
					break
				}
				al *= 0.5
			}
		}
		if !accepted {
			xNext = make([]float64, n)
			for i := 0; i < n; i++ {
				xNext[i] = x[i] + 1e-4*p[i]
			}
			alphaUsed = 1e-4
		}

		for j := range lam {
			lam[j] += alphaUsed * (qpLam[j] - lam[j])
		}
		for k := range mu {
			mu[k] += alphaUsed * (qpMu[k] - mu[k])
			if mu[k] < 0 {
				mu[k] = 0
			}
		}

		s := make([]float64, n)
		for i := 0; i < n; i++ {
			s[i] = xNext[i] - x[i]
		}
		if sqpNorm2(s) > 1e-14 {
			glOld := lagGrad(g, je, ji, lam, mu)
			glNew := lagGrad(gradF(xNext), jacFn(eq, xNext), jacFn(ineq, xNext), lam, mu)
			y := make([]float64, n)
			bs := make([]float64, n)
			for i := 0; i < n; i++ {
				y[i] = glNew[i] - glOld[i]
				bs[i] = dotP(bMat[i], s)
			}
			sBs := dotP(s, bs)
			sy := dotP(s, y)
			if sBs > 1e-16 {
				theta := 1.0
				if sy < 0.2*sBs {
					theta = (0.8 * sBs) / (sBs - sy)
				}
				rV := make([]float64, n)
				for i := 0; i < n; i++ {
					rV[i] = theta*y[i] + (1.0-theta)*bs[i]
				}
				sr := dotP(s, rV)
				if sr > 1e-16 {
					for r := 0; r < n; r++ {
						for c := 0; c < n; c++ {
							bMat[r][c] += (rV[r]*rV[c])/sr - (bs[r]*bs[c])/sBs
						}
					}
				}
			}
		}
		x = xNext
	}

	gF := gradF(x)
	ceF := evalEq(x)
	ciF := evalIneq(x)
	jeF := jacFn(eq, x)
	jiF := jacFn(ineq, x)
	st, fs, cp := kktMetrics(gF, ceF, ciF, jeF, jiF, lam, mu)

	return SQPConstrainedReport{
		Dimension:                      n,
		Iterations:                     iters,
		SecondOrderCorrectionsAccepted: socAcc,
		FinalObjective:                 eval(x),
		Solution:                       x,
		EqualityMultipliers:            lam,
		InequalityMultipliers:          mu,
		PrimalFeasibilityInf:           fs,
		LagrangianStationarityInf:      st,
		ComplementarySlacknessInf:      cp,
		PrimalDualFeasibleVerified:     fs <= math.Max(1e-6, 10*kktTol),
		KKTStationarityVerified:        st <= math.Max(1e-6, 10*kktTol),
	}, nil
}

type optQPActive struct {
	rows [][]float64
	work []int
}

func optSolveActiveSetQP(bMat [][]float64, g []float64, je [][]float64, ce []float64, ji [][]float64, ci []float64) ([]float64, []float64, []float64, optQPActive) {
	n := len(g)
	me := len(ce)
	mi := len(ci)

	// Project p = 0 onto linearized constraints via alternating projection + exact equality projection.
	p := make([]float64, n)
	for sweep := 0; sweep < 40; sweep++ {
		viol := 0.0
		for r := 0; r < me; r++ {
			res := ce[r]
			var nr2 float64
			for j := 0; j < n; j++ {
				res += je[r][j] * p[j]
				nr2 += je[r][j] * je[r][j]
			}
			if math.Abs(res) > viol {
				viol = math.Abs(res)
			}
			if nr2 > 1e-16 {
				step := res / nr2
				for j := 0; j < n; j++ {
					p[j] -= step * je[r][j]
				}
			}
		}
		for k := 0; k < mi; k++ {
			res := ci[k]
			var nr2 float64
			for j := 0; j < n; j++ {
				res += ji[k][j] * p[j]
				nr2 += ji[k][j] * ji[k][j]
			}
			if res > 0 {
				if res > viol {
					viol = res
				}
				if nr2 > 1e-16 {
					step := res / nr2
					for j := 0; j < n; j++ {
						p[j] -= step * ji[k][j]
					}
				}
			}
		}
		if viol < 1e-12 {
			break
		}
	}

	var work []int
	inWork := make([]bool, mi)
	for k := 0; k < mi; k++ {
		var ap float64
		for j := 0; j < n; j++ {
			ap += ji[k][j] * p[j]
		}
		if math.Abs(ap+ci[k]) <= 1e-8 && me+len(work)+1 <= n {
			work = append(work, k)
			inWork[k] = true
		}
	}

	lamOut := make([]float64, me)
	muOut := make([]float64, mi)

	for it := 0; it < 4*(n+me+mi+4); it++ {
		mAct := me + len(work)
		aAct := make([][]float64, 0, mAct)
		aAct = append(aAct, je...)
		for _, k := range work {
			aAct = append(aAct, ji[k])
		}

		// Solve KKT system: [B, A^T; A, 0] [d; nu] = [-(B*p + g); -(A*p + c_act)]
		dim := n + mAct
		kkt := make([][]float64, dim)
		rhs := make([]float64, dim)
		for i := 0; i < dim; i++ {
			kkt[i] = make([]float64, dim)
		}
		for i := 0; i < n; i++ {
			var bp float64
			for j := 0; j < n; j++ {
				kkt[i][j] = bMat[i][j]
				bp += bMat[i][j] * p[j]
			}
			rhs[i] = -(bp + g[i])
			for r := 0; r < mAct; r++ {
				kkt[i][n+r] = aAct[r][i]
				kkt[n+r][i] = aAct[r][i]
			}
		}
		for r := 0; r < mAct; r++ {
			kkt[n+r][n+r] = -1e-13
			var ap float64
			for j := 0; j < n; j++ {
				ap += aAct[r][j] * p[j]
			}
			var cVal float64
			if r < me {
				cVal = ce[r]
			} else {
				cVal = ci[work[r-me]]
			}
			rhs[n+r] = -(ap + cVal)
		}

		sol, err := optSolveLinearGaussian(kkt, rhs)
		if err != nil {
			if len(work) > 0 {
				last := work[len(work)-1]
				inWork[last] = false
				work = work[:len(work)-1]
				continue
			}
			break
		}
		d := sol[:n]
		nu := sol[n:]

		if sqpNorm2(d) <= 1e-11 {
			dropIdx := -1
			minV := -1e-10
			for idx := range work {
				if nu[me+idx] < minV {
					minV = nu[me+idx]
					dropIdx = idx
				}
			}
			if dropIdx == -1 {
				copy(lamOut, nu[:me])
				for idx, k := range work {
					if nu[me+idx] > 0 {
						muOut[k] = nu[me+idx]
					}
				}
				return p, lamOut, muOut, optQPActive{rows: aAct, work: work}
			}
			inWork[work[dropIdx]] = false
			work = append(work[:dropIdx], work[dropIdx+1:]...)
			continue
		}

		alpha := 1.0
		block := -1
		for k := 0; k < mi; k++ {
			if inWork[k] {
				continue
			}
			var ad, ap float64
			for j := 0; j < n; j++ {
				ad += ji[k][j] * d[j]
				ap += ji[k][j] * p[j]
			}
			if ad > 1e-12 {
				slack := -ci[k] - ap
				if slack < 0 {
					slack = 0
				}
				if cand := slack / ad; cand < alpha {
					alpha = cand
					block = k
				}
			}
		}
		for j := 0; j < n; j++ {
			p[j] += alpha * d[j]
		}
		if block != -1 && me+len(work)+1 <= n {
			work = append(work, block)
			inWork[block] = true
		}
	}

	aAct := make([][]float64, 0, me+len(work))
	aAct = append(aAct, je...)
	for _, k := range work {
		aAct = append(aAct, ji[k])
	}
	return p, lamOut, muOut, optQPActive{rows: aAct, work: work}
}

func optMinBNormSOC(bMat [][]float64, aAct [][]float64, cAct []float64) ([]float64, bool) {
	n := len(bMat)
	m := len(aAct)
	dim := n + m
	kkt := make([][]float64, dim)
	rhs := make([]float64, dim)
	for i := range kkt {
		kkt[i] = make([]float64, dim)
	}
	for i := 0; i < n; i++ {
		copy(kkt[i][:n], bMat[i])
		for r := 0; r < m; r++ {
			kkt[i][n+r] = aAct[r][i]
			kkt[n+r][i] = aAct[r][i]
		}
	}
	for r := 0; r < m; r++ {
		kkt[n+r][n+r] = -1e-13
		rhs[n+r] = -cAct[r]
	}
	sol, err := optSolveLinearGaussian(kkt, rhs)
	if err != nil {
		return nil, false
	}
	return sol[:n], true
}

func sqpNorm2(v []float64) float64 {
	var s float64
	for _, x := range v {
		s += x * x
	}
	return math.Sqrt(s)
}
