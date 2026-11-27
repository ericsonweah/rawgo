package ode

import (
	"fmt"
	"math"
)

// HamiltonianGeometricReport summarizes higher-order Haruo Yoshida 4th/6th-order symplectic
// composition integration and Poincaré / Liouville geometric verification inside primitives/ode.
type HamiltonianGeometricReport struct {
	Method                    string    `json:"method"`
	Order                     int       `json:"order"`
	DegreesOfFreedom          int       `json:"degrees_of_freedom"`
	Steps                     int       `json:"steps"`
	FinalQ                    []float64 `json:"final_q"`
	FinalP                    []float64 `json:"final_p"`
	InitialEnergy             float64   `json:"initial_energy"`
	FinalEnergy               float64   `json:"final_energy"`
	MaxEnergyDrift            float64   `json:"max_energy_drift"`
	SymplecticResidualFrob    float64   `json:"symplectic_residual_frob"`
	JacobianDeterminant       float64   `json:"jacobian_determinant"`
	TimeReversibilityResidual float64   `json:"time_reversibility_residual"`
	SymplecticityVerified     bool      `json:"symplecticity_verified"`
	LiouvilleVolumeVerified   bool      `json:"liouville_volume_verified"`
	TimeReversibilityVerified bool      `json:"time_reversibility_verified"`
}

// IntegrateHamiltonianYoshida integrates a SeparableHamiltonian inside primitives/ode using
// "stormer_verlet" (order 2), "yoshida4" (order 4), or "yoshida6" (order 6) and certifies
// Poincaré symplecticity ||J^T Omega J - Omega||_F and Liouville volume preservation det(J) = 1.
func IntegrateHamiltonianYoshida(sys SeparableHamiltonian, method string, q0, p0 []float64, dt float64, steps int) (HamiltonianGeometricReport, error) {
	d := len(q0)
	if d == 0 || len(p0) != d || dt <= 0 || steps <= 0 {
		return HamiltonianGeometricReport{}, fmt.Errorf("ode: invalid symplectic integration parameters")
	}
	masses := sys.Masses
	if len(masses) < d {
		masses = make([]float64, d)
		for i := 0; i < d; i++ {
			masses[i] = 1.0
		}
	}

	verletSubstep := func(q, p []float64, h float64) ([]float64, []float64) {
		qn := make([]float64, d)
		pn := make([]float64, d)
		gv0 := sys.GradV(q)
		for i := 0; i < d; i++ {
			pn[i] = p[i] - 0.5*h*gv0[i]
			qn[i] = q[i] + h*(pn[i]/masses[i])
		}
		gv1 := sys.GradV(qn)
		for i := 0; i < d; i++ {
			pn[i] -= 0.5 * h * gv1[i]
		}
		return qn, pn
	}

	var weights []float64
	order := 2
	switch method {
	case "", "yoshida4":
		method = "yoshida4"
		order = 4
		cbrt2 := math.Cbrt(2.0)
		w1 := 1.0 / (2.0 - cbrt2)
		w0 := -cbrt2 / (2.0 - cbrt2)
		weights = []float64{w1, w0, w1}
	case "yoshida6":
		order = 6
		const (
			w1 = -1.17767998417887100695
			w2 = 0.23557321335935813368
			w3 = 0.78451361047755726382
			w0 = 1.0 - 2.0*(w1+w2+w3)
		)
		weights = []float64{w3, w2, w1, w0, w1, w2, w3}
	case "stormer_verlet":
		order = 2
		weights = []float64{1.0}
	default:
		return HamiltonianGeometricReport{}, fmt.Errorf("ode: unsupported Yoshida method %q", method)
	}

	stepOnce := func(q, p []float64, h float64) ([]float64, []float64) {
		qc, pc := q, p
		for _, w := range weights {
			qc, pc = verletSubstep(qc, pc, w*h)
		}
		return qc, pc
	}

	q := cloneVec(q0)
	p := cloneVec(p0)
	e0 := sys.Energy(q, p)
	maxDrift := 0.0
	for s := 0; s < steps; s++ {
		q, p = stepOnce(q, p, dt)
		if drift := math.Abs(sys.Energy(q, p) - e0); drift > maxDrift {
			maxDrift = drift
		}
	}

	// Verify 4th-order finite-difference Jacobian symplecticity ||J^T Omega J - Omega||_F & det(J)
	n := 2 * d
	z0 := make([]float64, n)
	copy(z0[:d], q0)
	copy(z0[d:], p0)
	evalPhi := func(z []float64) []float64 {
		qn, pn := stepOnce(z[:d], z[d:], dt)
		out := make([]float64, n)
		copy(out[:d], qn)
		copy(out[d:], pn)
		return out
	}

	const eps = 1e-5
	J := make([][]float64, n)
	for i := 0; i < n; i++ {
		J[i] = make([]float64, n)
	}
	zp := cloneVec(z0)
	for j := 0; j < n; j++ {
		orig := zp[j]
		zp[j] = orig + 2*eps
		fP2 := evalPhi(zp)
		zp[j] = orig + eps
		fP1 := evalPhi(zp)
		zp[j] = orig - eps
		fM1 := evalPhi(zp)
		zp[j] = orig - 2*eps
		fM2 := evalPhi(zp)
		zp[j] = orig
		inv12 := 1.0 / (12.0 * eps)
		for i := 0; i < n; i++ {
			J[i][j] = (-fP2[i] + 8.0*fP1[i] - 8.0*fM1[i] + fM2[i]) * inv12
		}
	}

	var frobSq float64
	for r := 0; r < n; r++ {
		for c := 0; c < n; c++ {
			var entry float64
			for k := 0; k < d; k++ {
				entry += J[k][r]*J[d+k][c] - J[d+k][r]*J[k][c]
			}
			om := 0.0
			if r < d && c == r+d {
				om = 1.0
			} else if r >= d && c == r-d {
				om = -1.0
			}
			diff := entry - om
			frobSq += diff * diff
		}
	}
	symRes := math.Sqrt(frobSq)
	detJ := odeDeterminantGaussian(J)

	qf, pf := stepOnce(q0, p0, dt)
	qr, pr := stepOnce(qf, pf, -dt)
	var revSq float64
	for i := 0; i < d; i++ {
		dq, dp := qr[i]-q0[i], pr[i]-p0[i]
		revSq += dq*dq + dp*dp
	}
	revRes := math.Sqrt(revSq)

	return HamiltonianGeometricReport{
		Method:                    method,
		Order:                     order,
		DegreesOfFreedom:          d,
		Steps:                     steps,
		FinalQ:                    q,
		FinalP:                    p,
		InitialEnergy:             e0,
		FinalEnergy:               sys.Energy(q, p),
		MaxEnergyDrift:            maxDrift,
		SymplecticResidualFrob:    symRes,
		JacobianDeterminant:       detJ,
		TimeReversibilityResidual: revRes,
		SymplecticityVerified:     symRes <= 1e-8,
		LiouvilleVolumeVerified:   math.Abs(detJ-1.0) <= 1e-8,
		TimeReversibilityVerified: revRes <= 1e-11*(1.0+math.Abs(e0)),
	}, nil
}

func odeDeterminantGaussian(A [][]float64) float64 {
	n := len(A)
	work := make([][]float64, n)
	for i := 0; i < n; i++ {
		work[i] = cloneVec(A[i])
	}
	det := 1.0
	for col := 0; col < n; col++ {
		piv := col
		maxA := math.Abs(work[col][col])
		for row := col + 1; row < n; row++ {
			if av := math.Abs(work[row][col]); av > maxA {
				maxA = av
				piv = row
			}
		}
		if maxA < 1e-15 {
			return 0
		}
		if piv != col {
			work[col], work[piv] = work[piv], work[col]
			det = -det
		}
		pv := work[col][col]
		det *= pv
		for row := col + 1; row < n; row++ {
			fac := work[row][col] / pv
			for k := col; k < n; k++ {
				work[row][k] -= fac * work[col][k]
			}
		}
	}
	return det
}
