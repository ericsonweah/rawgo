package ode

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/radau
// (Hairer & Wanner 3-stage Order-5 L-stable Radau IIA stiff ODE & Index-1 DAE integrator).

import (
	"errors"
	"math"
	"math/cmplx"
)

// RadauIIAOptions configures 3-stage Order-5 Radau IIA stiff ODE & Index-1 DAE integration in package ode.
type RadauIIAOptions struct {
	MassMatrix  [][]float64 `json:"mass_matrix,omitempty"` // optional M in M*y' = f(t, y)
	InitialStep float64     `json:"initial_step"`
	MinStep     float64     `json:"min_step"`
	MaxStep     float64     `json:"max_step"`
	RelTol      float64     `json:"rel_tol"`
	AbsTol      float64     `json:"abs_tol"`
	MaxSteps    int         `json:"max_steps"`
}

// RadauIIATrajectory summarizes an adaptive 5th-order L-stable Radau IIA integration path in package ode.
type RadauIIATrajectory struct {
	Trajectory
	MassMatrixSingular    bool    `json:"mass_matrix_singular"`
	RealAndComplexLUPairs int     `json:"real_and_complex_lu_pairs"`
	NewtonIterations      int     `json:"newton_iterations"`
	StepDynamicRange      float64 `json:"step_dynamic_range"`
}

// IntegrateRadauIIA integrates M * dy/dt = f(t, y) using Hairer & Wanner's 3-stage Order-5
// L-stable Radau IIA collocation method with decoupled real + complex LU sweeps.
func IntegrateRadauIIA(f VectorFunction, t0, tEnd float64, y0 []float64, opts RadauIIAOptions) (RadauIIATrajectory, error) {
	if f == nil || len(y0) == 0 || tEnd <= t0 {
		return RadauIIATrajectory{}, errors.New("ode: invalid arguments to IntegrateRadauIIA")
	}
	n := len(y0)
	mass := opts.MassMatrix
	if len(mass) == 0 {
		mass = make([][]float64, n)
		for i := 0; i < n; i++ {
			mass[i] = make([]float64, n)
			mass[i][i] = 1.0
		}
	}
	_, _, mErr := bdfLUFactorize(mass)
	singular := mErr != nil

	relTol := opts.RelTol
	if relTol <= 0 {
		relTol = 1e-7
	}
	absTol := opts.AbsTol
	if absTol <= 0 {
		absTol = 1e-10
	}
	span := tEnd - t0
	minStep := opts.MinStep
	if minStep <= 0 {
		minStep = 1e-13
	}
	maxStep := opts.MaxStep
	if maxStep <= 0 {
		maxStep = 0.25 * span
	}
	h := opts.InitialStep
	if h <= 0 {
		h = math.Max(minStep*100.0, 1e-5*span)
	}
	if h > maxStep {
		h = maxStep
	}
	maxSteps := opts.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 10000
	}

	cNodes, aInv, gamma, alpha, beta, tMat, tInv, errE := radauBuildTables()

	tCurr := t0
	yCurr := cloneVec(y0)
	pts := []TrajectoryPoint{{T: tCurr, Y: cloneVec(yCurr)}}
	accepted, rejected, nlu, nnewton := 0, 0, 0, 0
	minH, maxH := math.Inf(1), 0.0

	for tCurr < tEnd-1e-13*math.Max(1.0, math.Abs(tEnd)) {
		if accepted+rejected > maxSteps {
			return RadauIIATrajectory{}, errors.New("ode: IntegrateRadauIIA exceeded MaxSteps")
		}
		if tCurr+h > tEnd {
			h = tEnd - tCurr
		}
		f0 := f(tCurr, yCurr)
		jf := bdfFiniteDiffJac(f, tCurr, yCurr, f0)

		gh := gamma / h
		abH := complex(alpha/h, beta/h)
		rSys := make([][]float64, n)
		cSys := make([][]complex128, n)
		for i := 0; i < n; i++ {
			rSys[i] = make([]float64, n)
			cSys[i] = make([]complex128, n)
			for j := 0; j < n; j++ {
				rSys[i][j] = gh*mass[i][j] - jf[i][j]
				cSys[i][j] = abH*complex(mass[i][j], 0) - complex(jf[i][j], 0)
			}
		}
		rLU, rPiv, err1 := bdfLUFactorize(rSys)
		cLU, cPiv, err2 := radauFactorComplex(cSys)
		nlu++
		if err1 != nil || err2 != nil {
			rejected++
			h *= 0.25
			continue
		}

		var z [3][]float64
		for s := 0; s < 3; s++ {
			z[s] = make([]float64, n)
		}
		converged := false
		invH := 1.0 / h

		for iter := 0; iter < 10; iter++ {
			var mz, fs [3][]float64
			for s := 0; s < 3; s++ {
				mz[s] = radauMV(mass, z[s])
				ys := make([]float64, n)
				for i := 0; i < n; i++ {
					ys[i] = yCurr[i] + z[s][i]
				}
				fs[s] = f(tCurr+cNodes[s]*h, ys)
			}
			var negG, rT [3][]float64
			for s := 0; s < 3; s++ {
				negG[s] = make([]float64, n)
				for i := 0; i < n; i++ {
					negG[s][i] = -(invH*(aInv[s][0]*mz[0][i]+aInv[s][1]*mz[1][i]+aInv[s][2]*mz[2][i]) - fs[s][i])
				}
			}
			for s := 0; s < 3; s++ {
				rT[s] = make([]float64, n)
				for i := 0; i < n; i++ {
					rT[s][i] = tInv[s][0]*negG[0][i] + tInv[s][1]*negG[1][i] + tInv[s][2]*negG[2][i]
				}
			}
			dw0 := bdfLUSolve(rLU, rPiv, rT[0])
			rhsC := make([]complex128, n)
			for i := 0; i < n; i++ {
				rhsC[i] = complex(rT[1][i], rT[2][i])
			}
			dwC := radauSolveComplex(cLU, cPiv, rhsC)
			stepN := 0.0
			for s := 0; s < 3; s++ {
				dz := make([]float64, n)
				for i := 0; i < n; i++ {
					dz[i] = tMat[s][0]*dw0[i] + tMat[s][1]*real(dwC[i]) + tMat[s][2]*imag(dwC[i])
					z[s][i] += dz[i]
				}
				if sn := bdfWRMSNorm(dz, yCurr, relTol, absTol); sn > stepN {
					stepN = sn
				}
			}
			nnewton++
			if stepN < 1e-4 {
				converged = true
				break
			}
		}
		if !converged {
			rejected++
			h *= 0.5
			continue
		}

		comb := make([]float64, n)
		for i := 0; i < n; i++ {
			comb[i] = errE[0]*z[0][i] + errE[1]*z[1][i] + errE[2]*z[2][i]
		}
		mComb := radauMV(mass, comb)
		errRHS := make([]float64, n)
		for i := 0; i < n; i++ {
			errRHS[i] = gh*mComb[i] + gamma*f0[i]
		}
		errVec := bdfLUSolve(rLU, rPiv, errRHS)
		yNext := make([]float64, n)
		for i := 0; i < n; i++ {
			yNext[i] = yCurr[i] + z[2][i]
		}
		eNorm := bdfWRMSNorm(errVec, yNext, relTol, absTol)
		if eNorm > 1.0 {
			rejected++
			fac := math.Max(0.2, math.Min(0.7, 0.9*math.Pow(eNorm, -0.25)))
			h *= fac
			continue
		}

		accepted++
		if h < minH {
			minH = h
		}
		if h > maxH {
			maxH = h
		}
		tCurr += h
		yCurr = yNext
		pts = append(pts, TrajectoryPoint{T: tCurr, Y: cloneVec(yCurr)})

		fac := 4.0
		if eNorm > 1e-14 {
			fac = math.Max(0.25, math.Min(4.0, 0.9*math.Pow(eNorm, -0.25)))
		}
		h = math.Max(minStep, math.Min(maxStep, h*fac))
	}

	dyn := 1.0
	if minH > 0 && !math.IsInf(minH, 1) {
		dyn = maxH / minH
	}
	return RadauIIATrajectory{
		Trajectory: Trajectory{
			Points:        pts,
			StepsAccepted: accepted,
			StepsRejected: rejected,
		},
		MassMatrixSingular:    singular,
		RealAndComplexLUPairs: nlu,
		NewtonIterations:      nnewton,
		StepDynamicRange:      dyn,
	}, nil
}

func radauBuildTables() (c [3]float64, aInv [3][3]float64, gamma, alpha, beta float64, tMat, tInv [3][3]float64, errE [3]float64) {
	s6 := math.Sqrt(6.0)
	c = [3]float64{(4 - s6) / 10, (4 + s6) / 10, 1.0}
	a := [3][3]float64{
		{(88 - 7*s6) / 360, (296 - 169*s6) / 1800, (-2 + 3*s6) / 225},
		{(296 + 169*s6) / 1800, (88 + 7*s6) / 360, (-2 - 3*s6) / 225},
		{(16 - s6) / 36, (16 + s6) / 36, 1.0 / 9.0},
	}
	aInv = radauInv3(a)
	c3 := math.Cbrt(3.0)
	c9 := c3 * c3
	gamma = 3.0 + c9 - c3
	alpha = 3.0 - 0.5*(c9-c3)
	beta = 0.5 * math.Sqrt(3.0) * (c9 + c3)

	// Real eigenvector for gamma:
	var br [3][3]float64
	for i := 0; i < 3; i++ {
		br[i] = aInv[i]
		br[i][i] -= gamma
	}
	v1 := [3]float64{
		br[0][1]*br[1][2] - br[0][2]*br[1][1],
		br[0][2]*br[1][0] - br[0][0]*br[1][2],
		br[0][0]*br[1][1] - br[0][1]*br[1][0],
	}
	n1 := math.Sqrt(v1[0]*v1[0] + v1[1]*v1[1] + v1[2]*v1[2])
	for i := 0; i < 3; i++ {
		v1[i] /= n1
	}

	var bc [3][3]complex128
	lamC := complex(alpha, -beta)
	for i := 0; i < 3; i++ {
		for j := 0; j < 3; j++ {
			bc[i][j] = complex(aInv[i][j], 0)
		}
		bc[i][i] -= lamC
	}
	vc := [3]complex128{
		bc[0][1]*bc[1][2] - bc[0][2]*bc[1][1],
		bc[0][2]*bc[1][0] - bc[0][0]*bc[1][2],
		bc[0][0]*bc[1][1] - bc[0][1]*bc[1][0],
	}
	nc := complex(math.Sqrt(cmplx.Abs(vc[0])*cmplx.Abs(vc[0])+cmplx.Abs(vc[1])*cmplx.Abs(vc[1])+cmplx.Abs(vc[2])*cmplx.Abs(vc[2])), 0)
	for i := 0; i < 3; i++ {
		v := vc[i] / nc
		tMat[i][0] = v1[i]
		tMat[i][1] = real(v)
		tMat[i][2] = imag(v)
	}
	tInv = radauInv3(tMat)

	vand := [3][3]float64{
		{c[0], c[1], c[2]},
		{c[0] * c[0], c[1] * c[1], c[2] * c[2]},
		{c[0] * c[0] * c[0], c[1] * c[1] * c[1], c[2] * c[2] * c[2]},
	}
	vInv := radauInv3(vand)
	for i := 0; i < 3; i++ {
		errE[i] = -vInv[i][0]
	}
	return
}

func radauInv3(m [3][3]float64) [3][3]float64 {
	var aug [3][6]float64
	for i := 0; i < 3; i++ {
		for j := 0; j < 3; j++ {
			aug[i][j] = m[i][j]
		}
		aug[i][3+i] = 1
	}
	for k := 0; k < 3; k++ {
		p := k
		for i := k + 1; i < 3; i++ {
			if math.Abs(aug[i][k]) > math.Abs(aug[p][k]) {
				p = i
			}
		}
		aug[k], aug[p] = aug[p], aug[k]
		d := aug[k][k]
		for j := 0; j < 6; j++ {
			aug[k][j] /= d
		}
		for i := 0; i < 3; i++ {
			if i != k {
				f := aug[i][k]
				for j := 0; j < 6; j++ {
					aug[i][j] -= f * aug[k][j]
				}
			}
		}
	}
	var inv [3][3]float64
	for i := 0; i < 3; i++ {
		for j := 0; j < 3; j++ {
			inv[i][j] = aug[i][3+j]
		}
	}
	return inv
}

func radauMV(m [][]float64, v []float64) []float64 {
	n := len(m)
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		var s float64
		for j := 0; j < n; j++ {
			s += m[i][j] * v[j]
		}
		out[i] = s
	}
	return out
}

func radauFactorComplex(a [][]complex128) ([][]complex128, []int, error) {
	n := len(a)
	lu := make([][]complex128, n)
	piv := make([]int, n)
	for i := 0; i < n; i++ {
		lu[i] = append([]complex128(nil), a[i]...)
		piv[i] = i
	}
	for k := 0; k < n; k++ {
		p := k
		mv := cmplx.Abs(lu[k][k])
		for i := k + 1; i < n; i++ {
			if v := cmplx.Abs(lu[i][k]); v > mv {
				mv = v
				p = i
			}
		}
		if mv < 1e-15 {
			return nil, nil, errors.New("ode: singular complex matrix in Radau IIA")
		}
		lu[k], lu[p] = lu[p], lu[k]
		piv[k], piv[p] = piv[p], piv[k]
		inv := complex(1, 0) / lu[k][k]
		for i := k + 1; i < n; i++ {
			lu[i][k] *= inv
			m := lu[i][k]
			for j := k + 1; j < n; j++ {
				lu[i][j] -= m * lu[k][j]
			}
		}
	}
	return lu, piv, nil
}

func radauSolveComplex(lu [][]complex128, piv []int, b []complex128) []complex128 {
	n := len(b)
	x := make([]complex128, n)
	for i := 0; i < n; i++ {
		x[i] = b[piv[i]]
	}
	for i := 1; i < n; i++ {
		s := x[i]
		for j := 0; j < i; j++ {
			s -= lu[i][j] * x[j]
		}
		x[i] = s
	}
	for i := n - 1; i >= 0; i-- {
		s := x[i]
		for j := i + 1; j < n; j++ {
			s -= lu[i][j] * x[j]
		}
		x[i] = s / lu[i][i]
	}
	return x
}
