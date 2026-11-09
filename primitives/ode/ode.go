package ode

import (
	"errors"
	"math"
)

// VectorFunction evaluates dy/dt = f(t, y).
type VectorFunction func(t float64, y []float64) []float64

// TrajectoryPoint stores the state vector y at time t.
type TrajectoryPoint struct {
	T float64   `json:"t"`
	Y []float64 `json:"y"`
}

// Trajectory summarizes an integrated ODE path.
type Trajectory struct {
	Points        []TrajectoryPoint `json:"points"`
	StepsAccepted int               `json:"steps_accepted"`
	StepsRejected int               `json:"steps_rejected"`
}

func cloneVec(v []float64) []float64 {
	out := make([]float64, len(v))
	copy(out, v)
	return out
}

// IntegrateRK4 integrates dy/dt = f(t, y) from t0 to tEnd using fixed step h and classical 4th-order Runge-Kutta.
func IntegrateRK4(f VectorFunction, t0, tEnd, h float64, y0 []float64) Trajectory {
	n := len(y0)
	y := cloneVec(y0)
	t := t0
	pts := []TrajectoryPoint{{T: t, Y: cloneVec(y)}}
	steps := 0

	if h <= 0 {
		h = (tEnd - t0) / 100.0
	}
	for t < tEnd-1e-12 {
		dt := h
		if t+dt > tEnd {
			dt = tEnd - t
		}
		k1 := f(t, y)
		y2 := make([]float64, n)
		for i := 0; i < n; i++ {
			y2[i] = y[i] + 0.5*dt*k1[i]
		}
		k2 := f(t+0.5*dt, y2)

		y3 := make([]float64, n)
		for i := 0; i < n; i++ {
			y3[i] = y[i] + 0.5*dt*k2[i]
		}
		k3 := f(t+0.5*dt, y3)

		y4 := make([]float64, n)
		for i := 0; i < n; i++ {
			y4[i] = y[i] + dt*k3[i]
		}
		k4 := f(t+dt, y4)

		for i := 0; i < n; i++ {
			y[i] += (dt / 6.0) * (k1[i] + 2*k2[i] + 2*k3[i] + k4[i])
		}
		t += dt
		steps++
		pts = append(pts, TrajectoryPoint{T: t, Y: cloneVec(y)})
	}
	return Trajectory{
		Points:        pts,
		StepsAccepted: steps,
	}
}

// RK45Options configures adaptive Dormand-Prince 5(4) integration.
type RK45Options struct {
	InitialStep float64 `json:"initial_step"`
	AbsTol      float64 `json:"abs_tol"`
	RelTol      float64 `json:"rel_tol"`
	MinStep     float64 `json:"min_step"`
	MaxStep     float64 `json:"max_step"`
}

// IntegrateDormandPrinceRK45 integrates dy/dt = f(t, y) using the Dormand-Prince 5(4) embedded Runge-Kutta tableau.
func IntegrateDormandPrinceRK45(f VectorFunction, t0, tEnd float64, y0 []float64, opts RK45Options) Trajectory {
	n := len(y0)
	y := cloneVec(y0)
	t := t0
	pts := []TrajectoryPoint{{T: t, Y: cloneVec(y)}}

	absTol := opts.AbsTol
	if absTol <= 0 {
		absTol = 1e-7
	}
	relTol := opts.RelTol
	if relTol <= 0 {
		relTol = 1e-6
	}
	h := opts.InitialStep
	if h <= 0 {
		h = (tEnd - t0) / 50.0
	}
	minStep := opts.MinStep
	if minStep <= 0 {
		minStep = 1e-9
	}
	maxStep := opts.MaxStep
	if maxStep <= 0 {
		maxStep = (tEnd - t0) / 5.0
	}

	// Dormand-Prince 5(4) Butcher tableau coefficients
	const (
		c2 = 1.0 / 5.0
		c3 = 3.0 / 10.0
		c4 = 4.0 / 5.0
		c5 = 8.0 / 9.0

		a21 = 1.0 / 5.0
		a31 = 3.0 / 40.0
		a32 = 9.0 / 40.0
		a41 = 44.0 / 45.0
		a42 = -56.0 / 15.0
		a43 = 32.0 / 9.0
		a51 = 19372.0 / 6561.0
		a52 = -25360.0 / 2187.0
		a53 = 64448.0 / 6561.0
		a54 = -212.0 / 729.0
		a61 = 9017.0 / 3168.0
		a62 = -355.0 / 33.0
		a63 = 46732.0 / 5247.0
		a64 = 49.0 / 176.0
		a65 = -5103.0 / 18656.0

		// 5th-order solution weights b_i (also row a7)
		b1 = 35.0 / 384.0
		b3 = 500.0 / 1113.0
		b4 = 125.0 / 192.0
		b5 = -2187.0 / 6784.0
		b6 = 11.0 / 84.0

		// Error weights e_i = b_i - b*_i
		e1 = 71.0 / 57600.0
		e3 = -71.0 / 16695.0
		e4 = 71.0 / 1920.0
		e5 = -17253.0 / 339200.0
		e6 = 22.0 / 525.0
		e7 = -1.0 / 40.0
	)

	accepted := 0
	rejected := 0
	stage := make([]float64, n)
	y5 := make([]float64, n)

	for t < tEnd-1e-12 && accepted+rejected < 100000 {
		if t+h > tEnd {
			h = tEnd - t
		}
		k1 := f(t, y)
		for i := 0; i < n; i++ {
			stage[i] = y[i] + h*a21*k1[i]
		}
		k2 := f(t+c2*h, stage)

		for i := 0; i < n; i++ {
			stage[i] = y[i] + h*(a31*k1[i]+a32*k2[i])
		}
		k3 := f(t+c3*h, stage)

		for i := 0; i < n; i++ {
			stage[i] = y[i] + h*(a41*k1[i]+a42*k2[i]+a43*k3[i])
		}
		k4 := f(t+c4*h, stage)

		for i := 0; i < n; i++ {
			stage[i] = y[i] + h*(a51*k1[i]+a52*k2[i]+a53*k3[i]+a54*k4[i])
		}
		k5 := f(t+c5*h, stage)

		for i := 0; i < n; i++ {
			stage[i] = y[i] + h*(a61*k1[i]+a62*k2[i]+a63*k3[i]+a64*k4[i]+a65*k5[i])
		}
		k6 := f(t+h, stage)

		for i := 0; i < n; i++ {
			y5[i] = y[i] + h*(b1*k1[i]+b3*k3[i]+b4*k4[i]+b5*k5[i]+b6*k6[i])
		}
		k7 := f(t+h, y5)

		errNormSq := 0.0
		for i := 0; i < n; i++ {
			errI := h * (e1*k1[i] + e3*k3[i] + e4*k4[i] + e5*k5[i] + e6*k6[i] + e7*k7[i])
			scale := absTol + relTol*math.Max(math.Abs(y[i]), math.Abs(y5[i]))
			r := errI / scale
			errNormSq += r * r
		}
		errNorm := math.Sqrt(errNormSq / float64(n))

		if errNorm <= 1.0 || h <= minStep {
			t += h
			copy(y, y5)
			accepted++
			pts = append(pts, TrajectoryPoint{T: t, Y: cloneVec(y)})
		} else {
			rejected++
		}

		factor := 0.9
		if errNorm > 1e-16 {
			factor = 0.9 * math.Pow(errNorm, -0.2)
		} else {
			factor = 2.5
		}
		if factor < 0.2 {
			factor = 0.2
		}
		if factor > 2.5 {
			factor = 2.5
		}
		h *= factor
		if h < minStep {
			h = minStep
		}
		if h > maxStep {
			h = maxStep
		}
	}

	return Trajectory{
		Points:        pts,
		StepsAccepted: accepted,
		StepsRejected: rejected,
	}
}

//SeparableHamiltonian defines a mechanical system with coordinates q, momenta p,
// potential gradient gradV(q) = dV/dq (so dp/dt = -gradV(q)), and Hamiltonian energy H(q, p).
type SeparableHamiltonian struct {
	Masses []float64
	GradV  func(q []float64) []float64
	Energy func(q, p []float64) float64
}

// SymplecticPhaseResult summarizes a Velocity-Verlet symplectic trajectory and energy conservation.
type SymplecticPhaseResult struct {
	Times         []float64   `json:"times"`
	Positions     [][]float64 `json:"positions"`
	Momenta       [][]float64 `json:"momenta"`
	InitialEnergy float64     `json:"initial_energy"`
	FinalEnergy   float64     `json:"final_energy"`
	MaxEnergyDrift float64    `json:"max_energy_drift"`
}

// IntegrateSymplecticVerlet integrates a separable Hamiltonian system using the second-order
// symplectic Velocity-Verlet (Störmer-Verlet) scheme.
func IntegrateSymplecticVerlet(sys SeparableHamiltonian, q0, p0 []float64, dt float64, steps int) SymplecticPhaseResult {
	d := len(q0)
	q := cloneVec(q0)
	p := cloneVec(p0)
	masses := sys.Masses
	if len(masses) < d {
		masses = make([]float64, d)
		for i := 0; i < d; i++ {
			masses[i] = 1.0
		}
	}

	e0 := sys.Energy(q, p)
	maxDrift := 0.0
	times := make([]float64, 0, steps+1)
	qs := make([][]float64, 0, steps+1)
	ps := make([][]float64, 0, steps+1)

	times = append(times, 0)
	qs = append(qs, cloneVec(q))
	ps = append(ps, cloneVec(p))

	grad := sys.GradV(q)
	for step := 1; step <= steps; step++ {
		// Half-step momentum kick
		for i := 0; i < d; i++ {
			p[i] -= 0.5 * dt * grad[i]
		}
		// Full-step position drift
		for i := 0; i < d; i++ {
			q[i] += dt * (p[i] / masses[i])
		}
		// Re-evaluate force at new position and complete momentum kick
		grad = sys.GradV(q)
		for i := 0; i < d; i++ {
			p[i] -= 0.5 * dt * grad[i]
		}
		eNow := sys.Energy(q, p)
		drift := math.Abs(eNow - e0)
		if drift > maxDrift {
			maxDrift = drift
		}
		times = append(times, float64(step)*dt)
		qs = append(qs, cloneVec(q))
		ps = append(ps, cloneVec(p))
	}

	return SymplecticPhaseResult{
		Times:          times,
		Positions:      qs,
		Momenta:        ps,
		InitialEnergy:  e0,
		FinalEnergy:    sys.Energy(q, p),
		MaxEnergyDrift: maxDrift,
	}
}

// IntegrateBackwardEuler integrates stiff ODE systems dy/dt = f(t, y) using implicit Backward Euler
// solved at each step by damped Newton-Raphson with finite-difference Jacobian and Gaussian elimination.
func IntegrateBackwardEuler(f VectorFunction, t0, tEnd, h float64, y0 []float64) (Trajectory, error) {
	n := len(y0)
	if n == 0 {
		return Trajectory{}, errors.New("ode: empty state vector")
	}
	y := cloneVec(y0)
	t := t0
	pts := []TrajectoryPoint{{T: t, Y: cloneVec(y)}}
	steps := 0

	for t < tEnd-1e-12 {
		dt := h
		if t+dt > tEnd {
			dt = tEnd - t
		}
		tNext := t + dt
		yNext := cloneVec(y)

		// Solve G(yNext) = yNext - y - dt * f(tNext, yNext) = 0
		for newton := 0; newton < 25; newton++ {
			fVal := f(tNext, yNext)
			res := make([]float64, n)
			maxRes := 0.0
			for i := 0; i < n; i++ {
				res[i] = yNext[i] - y[i] - dt*fVal[i]
				if math.Abs(res[i]) > maxRes {
					maxRes = math.Abs(res[i])
				}
			}
			if maxRes < 1e-10 {
				break
			}

			// Finite-difference Jacobian J = I - dt * df/dy
			jac := make([][]float64, n)
			for i := 0; i < n; i++ {
				jac[i] = make([]float64, n)
				jac[i][i] = 1.0
			}
			const eps = 1e-7
			yPert := cloneVec(yNext)
			for j := 0; j < n; j++ {
				orig := yPert[j]
				yPert[j] = orig + eps
				fPert := f(tNext, yPert)
				yPert[j] = orig
				for i := 0; i < n; i++ {
					dfij := (fPert[i] - fVal[i]) / eps
					jac[i][j] -= dt * dfij
				}
			}

			negRes := make([]float64, n)
			for i := 0; i < n; i++ {
				negRes[i] = -res[i]
			}
			delta, err := solveLinearGaussian(jac, negRes)
			if err != nil {
				return Trajectory{}, err
			}
			for i := 0; i < n; i++ {
				yNext[i] += delta[i]
			}
		}

		y = yNext
		t = tNext
		steps++
		pts = append(pts, TrajectoryPoint{T: t, Y: cloneVec(y)})
	}

	return Trajectory{
		Points:        pts,
		StepsAccepted: steps,
	}, nil
}

func solveLinearGaussian(a [][]float64, b []float64) ([]float64, error) {
	n := len(b)
	aug := make([][]float64, n)
	for i := 0; i < n; i++ {
		aug[i] = make([]float64, n+1)
		copy(aug[i][:n], a[i])
		aug[i][n] = b[i]
	}
	for col := 0; col < n; col++ {
		pivot := col
		maxVal := math.Abs(aug[col][col])
		for row := col + 1; row < n; row++ {
			if math.Abs(aug[row][col]) > maxVal {
				maxVal = math.Abs(aug[row][col])
				pivot = row
			}
		}
		if maxVal < 1e-14 {
			return nil, errors.New("ode: singular Jacobian in Backward Euler")
		}
		aug[col], aug[pivot] = aug[pivot], aug[col]
		div := aug[col][col]
		for j := col; j <= n; j++ {
			aug[col][j] /= div
		}
		for row := 0; row < n; row++ {
			if row == col {
				continue
			}
			factor := aug[row][col]
			for j := col; j <= n; j++ {
				aug[row][j] -= factor * aug[col][j]
			}
		}
	}
	x := make([]float64, n)
	for i := 0; i < n; i++ {
		x[i] = aug[i][n]
	}
	return x, nil
}

// HarmonicOscillatorSystem returns a 1D separable Hamiltonian H(q, p) = 0.5*p^2/m + 0.5*k*q^2.
func HarmonicOscillatorSystem(mass, k float64) SeparableHamiltonian {
	return SeparableHamiltonian{
		Masses: []float64{mass},
		GradV: func(q []float64) []float64 {
			return []float64{k * q[0]}
		},
		Energy: func(q, p []float64) float64 {
			return 0.5*(p[0]*p[0])/mass + 0.5*k*(q[0]*q[0])
		},
	}
}
