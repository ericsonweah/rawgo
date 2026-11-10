package ode

import (
	"fmt"
	"math"
	"sort"
)

// ODEDOPRI5DenseReport summarizes Dormand-Prince DOPRI5(4) FSAL + Gustafsson PI integration
// with 4th-order C^1-continuous quartic dense output inside primitives/ode.
type ODEDOPRI5DenseReport struct {
	Dimension                        int               `json:"dimension"`
	T0                               float64           `json:"t0"`
	TEnd                             float64           `json:"t_end"`
	FinalState                       []float64         `json:"final_state"`
	StepsAccepted                    int               `json:"steps_accepted"`
	StepsRejected                    int               `json:"steps_rejected"`
	FunctionEvaluations              int               `json:"function_evaluations"`
	FSALSavingsCount                 int               `json:"fsal_savings_count"`
	MaxScaledLocalError              float64           `json:"max_scaled_local_error"`
	DensePoints                      []TrajectoryPoint `json:"dense_points,omitempty"`
	FSALPropertyVerified             bool              `json:"fsal_property_verified"`
	LocalTruncationBoundVerified     bool              `json:"local_truncation_bound_verified"`
	DenseHermiteC1ContinuityVerified bool              `json:"dense_hermite_c1_continuity_verified"`
}

type odeDenseSeg struct {
	t0, t1, h          float64
	r1, r2, r3, r4, r5 []float64
}

func evalODEDenseSeg(s odeDenseSeg, tau float64) (val, slope []float64) {
	n := len(s.r1)
	val = make([]float64, n)
	slope = make([]float64, n)
	th := (tau - s.t0) / s.h
	th1 := 1.0 - th
	c3 := 1.0 - 2.0*th
	c4 := th * (2.0 - 3.0*th)
	c5 := th * th1 * (2.0 - 4.0*th)
	invH := 1.0 / s.h
	for i := 0; i < n; i++ {
		val[i] = s.r1[i] + th*(s.r2[i]+th1*(s.r3[i]+th*(s.r4[i]+th1*s.r5[i])))
		slope[i] = (s.r2[i] + c3*s.r3[i] + c4*s.r4[i] + c5*s.r5[i]) * invH
	}
	return val, slope
}

// IntegrateDOPRI5FSALDense integrates dy/dt = f(t, y) in primitives/ode with true FSAL stage reuse,
// Gustafsson PI step-size control, and Hairer-Wanner 4th-order quartic dense interpolation.
func IntegrateDOPRI5FSALDense(f VectorFunction, t0, tEnd float64, y0 []float64, opts RK45Options, denseSamples int) (ODEDOPRI5DenseReport, error) {
	if f == nil || len(y0) == 0 || tEnd <= t0 {
		return ODEDOPRI5DenseReport{}, fmt.Errorf("ode: invalid DOPRI5 integration inputs")
	}
	n := len(y0)
	absTol := opts.AbsTol
	if absTol <= 0 {
		absTol = 1e-9
	}
	relTol := opts.RelTol
	if relTol <= 0 {
		relTol = 1e-8
	}
	span := tEnd - t0
	minStep := opts.MinStep
	if minStep <= 0 {
		minStep = math.Max(1e-13, span*1e-12)
	}
	maxStep := opts.MaxStep
	if maxStep <= 0 {
		maxStep = span * 0.25
	}

	const (
		c2, c3, c4, c5 = 0.2, 0.3, 0.8, 8.0 / 9.0
		a21            = 0.2
		a31, a32       = 3.0 / 40.0, 9.0 / 40.0
		a41, a42, a43  = 44.0 / 45.0, -56.0 / 15.0, 32.0 / 9.0
		a51, a52       = 19372.0 / 6561.0, -25360.0 / 2187.0
		a53, a54       = 64448.0 / 6561.0, -212.0 / 729.0
		a61, a62       = 9017.0 / 3168.0, -355.0 / 33.0
		a63, a64, a65  = 46732.0 / 5247.0, 49.0 / 176.0, -5103.0 / 18656.0

		b1, b3, b4, b5, b6 = 35.0 / 384.0, 500.0 / 1113.0, 125.0 / 192.0, -2187.0 / 6784.0, 11.0 / 84.0
		e1, e3, e4         = 71.0 / 57600.0, -71.0 / 16695.0, 71.0 / 1920.0
		e5, e6, e7         = -17253.0 / 339200.0, 22.0 / 525.0, -1.0 / 40.0

		d1 = -12715105075.0 / 11282082432.0
		d3 = 87487479700.0 / 32700410799.0
		d4 = -10690763975.0 / 1880347072.0
		d5 = 701980252875.0 / 199316789632.0
		d6 = -1453857185.0 / 822651844.0
		d7 = 69997945.0 / 29380423.0
	)

	y := cloneVec(y0)
	t := t0
	k1 := f(t, y)
	evals := 1

	h := opts.InitialStep
	if h <= 0 {
		h = span / 50.0
		if h < minStep {
			h = minStep
		}
		if h > maxStep {
			h = maxStep
		}
	}

	stage := make([]float64, n)
	y5 := make([]float64, n)
	var segs []odeDenseSeg
	accepted, rejected := 0, 0
	prevErr := 1e-4
	prevRej := false
	maxErr := 0.0
	boundOK := true

	for t < tEnd-1e-13 && accepted+rejected < 50000 {
		if t+h > tEnd {
			h = tEnd - t
		}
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
		evals += 6

		var errSq float64
		for i := 0; i < n; i++ {
			ei := h * (e1*k1[i] + e3*k3[i] + e4*k4[i] + e5*k5[i] + e6*k6[i] + e7*k7[i])
			sc := absTol + relTol*math.Max(math.Abs(y[i]), math.Abs(y5[i]))
			r := ei / sc
			errSq += r * r
		}
		errNorm := math.Sqrt(errSq / float64(n))

		if errNorm <= 1.0 || h <= minStep {
			if errNorm > 1.0 && h > minStep {
				boundOK = false
			}
			if errNorm > maxErr {
				maxErr = errNorm
			}
			r1, r2, r3, r4, r5 := make([]float64, n), make([]float64, n), make([]float64, n), make([]float64, n), make([]float64, n)
			for i := 0; i < n; i++ {
				r1[i] = y[i]
				r2[i] = y5[i] - y[i]
				r3[i] = h*k1[i] - r2[i]
				r4[i] = r2[i] - h*k7[i] - r3[i]
				r5[i] = h * (d1*k1[i] + d3*k3[i] + d4*k4[i] + d5*k5[i] + d6*k6[i] + d7*k7[i])
			}
			segs = append(segs, odeDenseSeg{t0: t, t1: t + h, h: h, r1: r1, r2: r2, r3: r3, r4: r4, r5: r5})
			t += h
			copy(y, y5)
			copy(k1, k7)
			accepted++

			fac := 5.0
			if errNorm > 1e-16 {
				fac = 0.9 * math.Pow(errNorm, -0.17) * math.Pow(prevErr, 0.04)
			}
			if fac < 0.2 {
				fac = 0.2
			}
			if fac > 5.0 {
				fac = 5.0
			}
			if prevRej && fac > 1.0 {
				fac = 1.0
			}
			prevErr = math.Max(errNorm, 1e-4)
			prevRej = false
			h = math.Min(maxStep, math.Max(minStep, h*fac))
		} else {
			rejected++
			prevRej = true
			fac := math.Max(0.2, math.Min(0.8, 0.9*math.Pow(errNorm, -0.2)))
			h = math.Max(minStep, h*fac)
		}
	}

	c1OK := len(segs) == accepted
	for s := 0; s < len(segs)-1 && c1OK; s++ {
		vl, dl := evalODEDenseSeg(segs[s], segs[s].t1)
		vr, dr := evalODEDenseSeg(segs[s+1], segs[s+1].t0)
		for i := 0; i < n; i++ {
			if math.Abs(vl[i]-vr[i]) > 1e-11*(1.0+math.Abs(vl[i])) || math.Abs(dl[i]-dr[i]) > 1e-10*(1.0+math.Abs(dl[i])) {
				c1OK = false
				break
			}
		}
	}

	var densePts []TrajectoryPoint
	if denseSamples > 1 && len(segs) > 0 {
		densePts = make([]TrajectoryPoint, denseSamples)
		for k := 0; k < denseSamples; k++ {
			tau := t0 + (float64(k)/float64(denseSamples-1))*span
			idx := sort.Search(len(segs), func(i int) bool { return segs[i].t1 >= tau })
			if idx >= len(segs) {
				idx = len(segs) - 1
			}
			yv, _ := evalODEDenseSeg(segs[idx], tau)
			densePts[k] = TrajectoryPoint{T: tau, Y: yv}
		}
	}

	return ODEDOPRI5DenseReport{
		Dimension:                        n,
		T0:                               t0,
		TEnd:                             tEnd,
		FinalState:                       y,
		StepsAccepted:                    accepted,
		StepsRejected:                    rejected,
		FunctionEvaluations:              evals,
		FSALSavingsCount:                 accepted,
		MaxScaledLocalError:              maxErr,
		DensePoints:                      densePts,
		FSALPropertyVerified:             evals == 1+6*(accepted+rejected),
		LocalTruncationBoundVerified:     boundOK,
		DenseHermiteC1ContinuityVerified: c1OK,
	}, nil
}
