package ode

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/etdrk4
// (Cox-Matthews & Kassam-Trefethen 4th-Order Exponential Time-Differencing Runge-Kutta Integrator).

import (
	"errors"
	"math"
	"math/cmplx"
)

// ETDRK4Options configures fixed-step 4th-order Kassam-Trefethen ETDRK4 semilinear integration in package ode.
type ETDRK4Options struct {
	Steps         int `json:"steps,omitempty"`
	ContourPoints int `json:"contour_points,omitempty"`
}

// ETDRK4Trajectory summarizes a semilinear ETDRK4 trajectory in package ode.
type ETDRK4Trajectory struct {
	Trajectory
	NonlinearEvaluations           int     `json:"nonlinear_evaluations"`
	MatrixFactorizations           int     `json:"matrix_factorizations"`
	StepSize                       float64 `json:"step_size"`
	StepToExplicitRK4CFLRatio      float64 `json:"step_to_explicit_rk4_cfl_ratio"`
	CancellationFreeContourOK      bool    `json:"cancellation_free_contour_ok"`
	ZeroMatrixFactorizationsOK     bool    `json:"zero_matrix_factorizations_ok"`
}

func etdrk4EvalRealCoeffs(z float64, contourPts int) (e, e2, kap, alp, bet, gam float64) {
	if contourPts <= 0 {
		contourPts = 64
	}
	ez := math.Exp(z)
	ez2 := math.Exp(0.5 * z)
	if math.Abs(z) > 1.5 {
		z2 := z * z
		z3 := z2 * z
		return ez, ez2,
			(ez2 - 1.0) / z,
			(-4.0 - z + ez*(4.0-3.0*z+z2)) / z3,
			(2.0 + z + ez*(-2.0+z)) / z3,
			(-4.0 - 3.0*z - z2 + ez*(4.0-z)) / z3
	}
	const radius = 2.5
	var sKap, sAlp, sBet, sGam complex128
	zc := complex(z, 0)
	mf := float64(contourPts)
	for m := 0; m < contourPts; m++ {
		theta := 2.0 * math.Pi * (float64(m) + 0.5) / mf
		s, c := math.Sincos(theta)
		zeta := zc + complex(radius*c, radius*s)
		ezc := cmplx.Exp(zeta)
		ez2c := cmplx.Exp(0.5 * zeta)
		z2 := zeta * zeta
		z3 := z2 * zeta
		sKap += (ez2c - 1.0) / zeta
		sAlp += (-4.0 - zeta + ezc*(4.0-3.0*zeta+z2)) / z3
		sBet += (2.0 + zeta + ezc*(-2.0+zeta)) / z3
		sGam += (-4.0 - 3.0*zeta - z2 + ezc*(4.0-zeta)) / z3
	}
	inv := 1.0 / mf
	return ez, ez2, real(sKap) * inv, real(sAlp) * inv, real(sBet) * inv, real(sGam) * inv
}

// IntegrateETDRK4Diagonal integrates dy_i/dt = linearDiag[i]*y_i + nonlin(t, y)[i] from t0 to tEnd
// using Cox-Matthews & Kassam-Trefethen's 4th-order Exponential Time-Differencing Runge-Kutta method
// with Cauchy contour phi-operator evaluation (eliminating 0/0 cancellation near zero eigenvalues).
func IntegrateETDRK4Diagonal(
	linearDiag []float64,
	nonlin VectorFunction,
	t0, tEnd float64,
	y0 []float64,
	opts ETDRK4Options,
) (ETDRK4Trajectory, error) {
	n := len(y0)
	if n == 0 || len(linearDiag) != n || nonlin == nil || tEnd <= t0 {
		return ETDRK4Trajectory{}, errors.New("ode: invalid arguments to IntegrateETDRK4Diagonal")
	}
	steps := opts.Steps
	if steps <= 0 {
		steps = 100
	}
	contourPts := opts.ContourPoints
	if contourPts <= 0 {
		contourPts = 64
	}
	h := (tEnd - t0) / float64(steps)

	e := make([]float64, n)
	e2 := make([]float64, n)
	q := make([]float64, n)
	f1 := make([]float64, n)
	f2 := make([]float64, n)
	f3 := make([]float64, n)
	maxLam := 1e-12
	for i := 0; i < n; i++ {
		if math.Abs(linearDiag[i]) > maxLam {
			maxLam = math.Abs(linearDiag[i])
		}
		ei, e2i, kap, alp, bet, gam := etdrk4EvalRealCoeffs(h*linearDiag[i], contourPts)
		e[i] = ei
		e2[i] = e2i
		q[i] = h * kap
		f1[i] = h * alp
		f2[i] = h * bet
		f3[i] = h * gam
	}

	// Verify contour accuracy at z = 0 against classical RK4 weights (1/2, 1/6).
	_, _, k0, a0, b0, g0 := etdrk4EvalRealCoeffs(0.0, contourPts)
	contourOK := math.Abs(k0-0.5) < 1e-13 && math.Abs(a0-1.0/6.0) < 1e-13 &&
		math.Abs(b0-1.0/6.0) < 1e-13 && math.Abs(g0-1.0/6.0) < 1e-13

	y := make([]float64, n)
	copy(y, y0)
	pts := make([]TrajectoryPoint, 0, steps+1)
	pts = append(pts, TrajectoryPoint{T: t0, Y: cloneVec(y)})

	a := make([]float64, n)
	b := make([]float64, n)
	c := make([]float64, n)
	nfev := 0

	for step := 0; step < steps; step++ {
		tn := t0 + float64(step)*h
		nn := nonlin(tn, y)
		nfev++
		for i := 0; i < n; i++ {
			a[i] = e2[i]*y[i] + q[i]*nn[i]
		}
		na := nonlin(tn+0.5*h, a)
		nfev++
		for i := 0; i < n; i++ {
			b[i] = e2[i]*y[i] + q[i]*na[i]
		}
		nb := nonlin(tn+0.5*h, b)
		nfev++
		for i := 0; i < n; i++ {
			c[i] = e2[i]*a[i] + q[i]*(2.0*nb[i]-nn[i])
		}
		nc := nonlin(tn+h, c)
		nfev++
		for i := 0; i < n; i++ {
			y[i] = e[i]*y[i] + f1[i]*nn[i] + 2.0*f2[i]*(na[i]+nb[i]) + f3[i]*nc[i]
			if math.IsNaN(y[i]) || math.IsInf(y[i], 0) {
				return ETDRK4Trajectory{}, errors.New("ode: numerical instability in IntegrateETDRK4Diagonal")
			}
		}
		pts = append(pts, TrajectoryPoint{T: tn + h, Y: cloneVec(y)})
	}

	cflLimit := 2.7852935634 / maxLam
	return ETDRK4Trajectory{
		Trajectory: Trajectory{
			Points:        pts,
			StepsAccepted: steps,
			StepsRejected: 0,
		},
		NonlinearEvaluations:      nfev,
		MatrixFactorizations:      0,
		StepSize:                  h,
		StepToExplicitRK4CFLRatio: h / cflLimit,
		CancellationFreeContourOK: contourOK,
		ZeroMatrixFactorizationsOK: true,
	}, nil
}
