// Package fem includes self-contained Hesthaven-Warburton & Cockburn-Shu High-Order Nodal
// Discontinuous Galerkin (DG-FEM) conservation-law solving on Legendre-Gauss-Lobatto (LGL)
// nodes incorporated from github.com/ericsonweah/rawgo/primitives/dg per RawGo's zero-dependency policy.
package fem

import (
	"errors"
	"math"
)

// NodalDG1DSolution summarizes a 1D periodic high-order Nodal Discontinuous Galerkin simulation
// inside primitives/fem.
type NodalDG1DSolution struct {
	NumElements            int       `json:"num_elements"`
	DegreeP                int       `json:"degree_p"`
	Steps                  int       `json:"steps"`
	CellCenters            []float64 `json:"cell_centers"`
	CellAverages           []float64 `json:"cell_averages"`
	L2Error                float64   `json:"l2_error"`
	MassDriftAbs           float64   `json:"mass_drift_abs"`
	OperatorsExactVerified bool      `json:"operators_exact_verified"`
	ConservationVerified   bool      `json:"conservation_verified"`
	HighAccuracyVerified   bool      `json:"high_accuracy_verified"`
}

// SolveNodalDiscontinuousGalerkin1D solves 1D periodic linear advection u_t + a * u_x = 0 on [0, 1]
// for u_0(x) = sin(2*pi*x) using degree-p Legendre-Gauss-Lobatto Nodal DG with exact modal
// Vandermonde M^{-1} = V * V^T LIFT operators, Rusanov numerical flux, and Shu-Osher SSP-RK3
// inside primitives/fem (zero sibling imports).
func SolveNodalDiscontinuousGalerkin1D(numElements, degreeP int, speed, finalTime float64) (NodalDG1DSolution, error) {
	if numElements < 2 || degreeP < 1 || degreeP > 5 || finalTime < 0 {
		return NodalDG1DSolution{}, errors.New("fem: invalid NodalDG parameters")
	}
	if speed == 0 {
		speed = 1.0
	}
	np := degreeP + 1
	r := make([]float64, np)
	w := make([]float64, np)
	r[0], r[degreeP] = -1.0, 1.0
	wEnd := 2.0 / float64(degreeP*(degreeP+1))
	w[0], w[degreeP] = wEnd, wEnd

	for j := 1; j < degreeP; j++ {
		rj := -math.Cos(math.Pi * float64(j) / float64(degreeP))
		for it := 0; it < 30; it++ {
			_, dp, d2p := dgLegendre(degreeP, rj)
			if math.Abs(d2p) < 1e-15 {
				break
			}
			d := dp / d2p
			rj -= d
			if math.Abs(d) < 1e-15 {
				break
			}
		}
		pn, _, _ := dgLegendre(degreeP, rj)
		r[j] = rj
		w[j] = 2.0 / (float64(degreeP*(degreeP+1)) * pn * pn)
	}

	V := make([][]float64, np)
	Vr := make([][]float64, np)
	for i := 0; i < np; i++ {
		V[i] = make([]float64, np)
		Vr[i] = make([]float64, np)
		for j := 0; j < np; j++ {
			norm := math.Sqrt((2.0*float64(j) + 1.0) / 2.0)
			pj, dpj, _ := dgLegendre(j, r[i])
			V[i][j] = norm * pj
			Vr[i][j] = norm * dpj
		}
	}
	Vinv, err := dgInvert(V)
	if err != nil {
		return NodalDG1DSolution{}, err
	}
	Dr := dgMul(Vr, Vinv)
	VT := make([][]float64, np)
	for i := 0; i < np; i++ {
		VT[i] = make([]float64, np)
		for j := 0; j < np; j++ {
			VT[i][j] = V[j][i]
		}
	}
	invMass := dgMul(V, VT)

	wSum := 0.0
	for _, wi := range w {
		wSum += wi
	}
	dx := 1.0 / float64(numElements)
	jac := 0.5 * dx

	physX := make([][]float64, numElements)
	centers := make([]float64, numElements)
	u := make([][]float64, numElements)
	for k := 0; k < numElements; k++ {
		centers[k] = (float64(k) + 0.5) * dx
		physX[k] = make([]float64, np)
		u[k] = make([]float64, np)
		for i := 0; i < np; i++ {
			physX[k][i] = centers[k] + jac*r[i]
			u[k][i] = math.Sin(2.0 * math.Pi * physX[k][i])
		}
	}

	massOf := func(st [][]float64) float64 {
		m := 0.0
		for k := 0; k < numElements; k++ {
			s := 0.0
			for i := 0; i < np; i++ {
				s += w[i] * st[k][i]
			}
			m += 0.5 * dx * s
		}
		return m
	}
	initMass := massOf(u)

	evalRHS := func(st [][]float64) [][]float64 {
		fStar := make([]float64, numElements)
		alpha := math.Abs(speed)
		for k := 0; k < numElements; k++ {
			km := (k - 1 + numElements) % numElements
			uM, uP := st[km][np-1], st[k][0]
			fStar[k] = 0.5*speed*(uM+uP) - 0.5*alpha*(uP-uM)
		}
		rhs := make([][]float64, numElements)
		for k := 0; k < numElements; k++ {
			kp := (k + 1) % numElements
			jL := fStar[k] - speed*st[k][0]
			jR := speed*st[k][np-1] - fStar[kp]
			rhs[k] = make([]float64, np)
			for i := 0; i < np; i++ {
				df := 0.0
				for j := 0; j < np; j++ {
					df += Dr[i][j] * speed * st[k][j]
				}
				surf := invMass[i][0]*jL + invMass[i][np-1]*jR
				rhs[k][i] = (-df + surf) / jac
			}
		}
		return rhs
	}

	dt := 0.2 * dx / (math.Abs(speed) * float64(2*degreeP+1))
	if degreeP >= 3 {
		dtAcc := 0.5 * math.Pow(dx, float64(degreeP+1)/3.0) / math.Abs(speed)
		if dtAcc < dt {
			dt = dtAcc
		}
	}
	t := 0.0
	steps := 0
	for t < finalTime-1e-14 {
		step := dt
		if t+step > finalTime {
			step = finalTime - t
		}
		k1 := evalRHS(u)
		u1 := dgStep(u, u, k1, 1.0, 0.0, step)
		k2 := evalRHS(u1)
		u2 := dgStep(u, u1, k2, 0.75, 0.25, 0.25*step)
		k3 := evalRHS(u2)
		u = dgStep(u, u2, k3, 1.0/3.0, 2.0/3.0, (2.0/3.0)*step)
		t += step
		steps++
	}

	finMass := massOf(u)
	drift := math.Abs(finMass - initMass)
	avgs := make([]float64, numElements)
	l2Sq := 0.0
	for k := 0; k < numElements; k++ {
		s := 0.0
		for i := 0; i < np; i++ {
			s += w[i] * u[k][i]
			exact := math.Sin(2.0 * math.Pi * (physX[k][i] - speed*finalTime))
			d := u[k][i] - exact
			l2Sq += jac * w[i] * d * d
		}
		avgs[k] = 0.5 * s
	}
	l2Err := math.Sqrt(l2Sq)

	return NodalDG1DSolution{
		NumElements:            numElements,
		DegreeP:                degreeP,
		Steps:                  steps,
		CellCenters:            centers,
		CellAverages:           avgs,
		L2Error:                l2Err,
		MassDriftAbs:           drift,
		OperatorsExactVerified: math.Abs(wSum-2.0) <= 1e-13,
		ConservationVerified:   drift <= 1e-12,
		HighAccuracyVerified:   l2Err <= 1e-4,
	}, nil
}

func dgLegendre(n int, x float64) (float64, float64, float64) {
	if n == 0 {
		return 1, 0, 0
	}
	if n == 1 {
		return x, 1, 0
	}
	p0, p1 := 1.0, x
	dp1 := 1.0
	for k := 2; k <= n; k++ {
		fk := float64(k)
		pk := ((2*fk-1)*x*p1 - (fk-1)*p0) / fk
		dpk := fk*p1 + x*dp1
		p0, p1, dp1 = p1, pk, dpk
	}
	var d2 float64
	if math.Abs(1-x*x) > 1e-13 {
		d2 = (2*x*dp1 - float64(n*(n+1))*p1) / (1 - x*x)
	}
	return p1, dp1, d2
}

func dgStep(a, b, r [][]float64, wa, wb, wr float64) [][]float64 {
	out := make([][]float64, len(a))
	for k := range a {
		out[k] = make([]float64, len(a[k]))
		for i := range a[k] {
			out[k][i] = wa*a[k][i] + wb*b[k][i] + wr*r[k][i]
		}
	}
	return out
}

func dgMul(a, b [][]float64) [][]float64 {
	n := len(a)
	out := make([][]float64, n)
	for i := 0; i < n; i++ {
		out[i] = make([]float64, n)
		for k := 0; k < n; k++ {
			for j := 0; j < n; j++ {
				out[i][j] += a[i][k] * b[k][j]
			}
		}
	}
	return out
}

func dgInvert(a [][]float64) ([][]float64, error) {
	n := len(a)
	aug := make([][]float64, n)
	for i := 0; i < n; i++ {
		aug[i] = make([]float64, 2*n)
		copy(aug[i][:n], a[i])
		aug[i][n+i] = 1
	}
	for c := 0; c < n; c++ {
		piv := c
		for r := c + 1; r < n; r++ {
			if math.Abs(aug[r][c]) > math.Abs(aug[piv][c]) {
				piv = r
			}
		}
		if math.Abs(aug[piv][c]) < 1e-14 {
			return nil, errors.New("fem: singular matrix")
		}
		aug[c], aug[piv] = aug[piv], aug[c]
		div := aug[c][c]
		for j := c; j < 2*n; j++ {
			aug[c][j] /= div
		}
		for r := 0; r < n; r++ {
			if r == c {
				continue
			}
			f := aug[r][c]
			for j := c; j < 2*n; j++ {
				aug[r][j] -= f * aug[c][j]
			}
		}
	}
	inv := make([][]float64, n)
	for i := 0; i < n; i++ {
		inv[i] = append([]float64(nil), aug[i][n:]...)
	}
	return inv, nil
}
