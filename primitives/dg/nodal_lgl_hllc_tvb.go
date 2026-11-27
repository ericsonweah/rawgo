package dg

import (
	"errors"
	"fmt"
	"math"
)

// RiemannSolverKind selects the interface numerical flux for hyperbolic conservation laws.
type RiemannSolverKind string

const (
	// RiemannRusanov selects the Rusanov / Local Lax-Friedrichs numerical flux.
	RiemannRusanov RiemannSolverKind = "rusanov"
	// RiemannHLLC selects Toro's two-wave + contact HLLC numerical flux.
	RiemannHLLC RiemannSolverKind = "hllc"
)

// BoundaryKind specifies boundary conditions at the domain endpoints [DomainA, DomainB].
type BoundaryKind string

const (
	// BoundaryPeriodic wraps cell 0 and cell K-1 periodically.
	BoundaryPeriodic BoundaryKind = "periodic"
	// BoundaryReflectiveWall enforces impermeable reflective walls (h_ghost = h_int, q_ghost = -q_int),
	// guaranteeing identically zero boundary mass flux.
	BoundaryReflectiveWall BoundaryKind = "reflective_wall"
	// BoundaryTransmissive enforces zero-gradient outflow ghost states (U_ghost = U_int).
	BoundaryTransmissive BoundaryKind = "transmissive"
)

// NodalReferenceElement1D encapsulates Hesthaven-Warburton 1D Nodal Discontinuous Galerkin
// operators on the canonical reference interval [-1, 1] for polynomial order P in [1, 6].
type NodalReferenceElement1D struct {
	OrderP                      int          `json:"order_p"`
	NumNodes                    int          `json:"num_nodes"`
	NodesXi                     []float64    `json:"nodes_xi"`
	WeightsW                    []float64    `json:"weights_w"`
	Vandermonde                 [][]float64  `json:"vandermonde"`
	GradVandermonde             [][]float64  `json:"grad_vandermonde"`
	InvVandermonde              [][]float64  `json:"inv_vandermonde"`
	DiffMatrix                  [][]float64  `json:"diff_matrix"`
	MassMatrix                  [][]float64  `json:"mass_matrix"`
	InvMassMatrix               [][]float64  `json:"inv_mass_matrix"`
	LIFT                        [][2]float64 `json:"lift"`
	QuadratureExactnessResidual float64      `json:"quadrature_exactness_residual"`
	VandermondeInverseResidual  float64      `json:"vandermonde_inverse_residual"`
	DifferentiationResidual     float64      `json:"differentiation_residual"`

	// Contiguous row-major flat buffers for zero-allocation hot loops.
	diffFlat []float64
	vFlat    []float64
	vInvFlat []float64
	lift0    []float64
	lift1    []float64
}

// NewNodalReferenceElement1D constructs exact Legendre-Gauss-Lobatto (LGL) quadrature nodes
// xi_0 = -1 < ... < xi_P = +1, weights w_i, orthonormal Legendre Vandermonde matrix V_{ij} = \tilde{P}_j(xi_i),
// nodal differentiation matrix D_r = V_r V^{-1}, exact polynomial mass/inverse-mass matrices,
// and the boundary LIFT surface-integral operator for polynomial order P in [1, 6].
func NewNodalReferenceElement1D(orderP int) (*NodalReferenceElement1D, error) {
	if orderP < 1 || orderP > 6 {
		return nil, fmt.Errorf("dg: NodalReferenceElement1D order P=%d out of supported range [1, 6]", orderP)
	}
	xi, w, err := BuildLGLNodesAndWeights(orderP)
	if err != nil {
		return nil, err
	}

	np := orderP + 1
	V := make([][]float64, np)
	Vr := make([][]float64, np)
	for i := 0; i < np; i++ {
		V[i] = make([]float64, np)
		Vr[i] = make([]float64, np)
		for j := 0; j < np; j++ {
			norm := math.Sqrt((2.0*float64(j) + 1.0) / 2.0)
			pj, dpj, _ := legendrePolyAndDeriv(j, xi[i])
			V[i][j] = norm * pj
			Vr[i][j] = norm * dpj
		}
	}

	Vinv, err := invertDenseGaussian(V)
	if err != nil {
		return nil, err
	}
	Dr := matMulDense(Vr, Vinv)

	// Exact modal inverse mass M^{-1} = V * V^T and exact mass M = (V * V^T)^{-1}.
	VT := make([][]float64, np)
	for i := 0; i < np; i++ {
		VT[i] = make([]float64, np)
		for j := 0; j < np; j++ {
			VT[i][j] = V[j][i]
		}
	}
	invMass := matMulDense(V, VT)
	mass, err := invertDenseGaussian(invMass)
	if err != nil {
		return nil, err
	}

	lift := make([][2]float64, np)
	lift0 := make([]float64, np)
	lift1 := make([]float64, np)
	for i := 0; i < np; i++ {
		lift[i][0] = invMass[i][0]
		lift[i][1] = invMass[i][orderP]
		lift0[i] = invMass[i][0]
		lift1[i] = invMass[i][orderP]
	}

	// Verify LGL quadrature exactness for all monomials xi^m, 0 <= m <= 2*P - 1.
	quadRes := 0.0
	for m := 0; m <= 2*orderP-1; m++ {
		numInt := 0.0
		for i := 0; i < np; i++ {
			numInt += w[i] * intPowFloat(xi[i], m)
		}
		exactInt := 0.0
		if m%2 == 0 {
			exactInt = 2.0 / float64(m+1)
		}
		if d := math.Abs(numInt - exactInt); d > quadRes {
			quadRes = d
		}
	}

	// Verify V * V^{-1} == I.
	ident := matMulDense(V, Vinv)
	vinvRes := 0.0
	for i := 0; i < np; i++ {
		for j := 0; j < np; j++ {
			want := 0.0
			if i == j {
				want = 1.0
			}
			if d := math.Abs(ident[i][j] - want); d > vinvRes {
				vinvRes = d
			}
		}
	}

	// Verify D_r differentiates all monomials xi^m (0 <= m <= P) to exactness.
	diffRes := 0.0
	monomial := make([]float64, np)
	for m := 0; m <= orderP; m++ {
		for i := 0; i < np; i++ {
			monomial[i] = intPowFloat(xi[i], m)
		}
		dMono := matVecDense(Dr, monomial)
		for i := 0; i < np; i++ {
			want := 0.0
			if m > 0 {
				want = float64(m) * intPowFloat(xi[i], m-1)
			}
			if d := math.Abs(dMono[i] - want); d > diffRes {
				diffRes = d
			}
		}
	}

	diffFlat := make([]float64, np*np)
	vFlat := make([]float64, np*np)
	vInvFlat := make([]float64, np*np)
	for i := 0; i < np; i++ {
		copy(diffFlat[i*np:(i+1)*np], Dr[i])
		copy(vFlat[i*np:(i+1)*np], V[i])
		copy(vInvFlat[i*np:(i+1)*np], Vinv[i])
	}

	return &NodalReferenceElement1D{
		OrderP:                      orderP,
		NumNodes:                    np,
		NodesXi:                     xi,
		WeightsW:                    w,
		Vandermonde:                 V,
		GradVandermonde:             Vr,
		InvVandermonde:              Vinv,
		DiffMatrix:                  Dr,
		MassMatrix:                  mass,
		InvMassMatrix:               invMass,
		LIFT:                        lift,
		QuadratureExactnessResidual: quadRes,
		VandermondeInverseResidual:  vinvRes,
		DifferentiationResidual:     diffRes,
		diffFlat:                    diffFlat,
		vFlat:                       vFlat,
		vInvFlat:                    vInvFlat,
		lift0:                       lift0,
		lift1:                       lift1,
	}, nil
}

// CellAverage computes the exact element average (1/2) * \int_{-1}^1 u_h(xi) dxi = (1/2) \sum_i w_i u_i.
func (ref *NodalReferenceElement1D) CellAverage(nodal []float64) float64 {
	s := 0.0
	for i := 0; i < ref.NumNodes; i++ {
		s += ref.WeightsW[i] * nodal[i]
	}
	return 0.5 * s
}

// Differentiate computes out = D_r * nodal on the reference interval [-1, 1] without heap allocations.
func (ref *NodalReferenceElement1D) Differentiate(nodal, out []float64) {
	np := ref.NumNodes
	for i := 0; i < np; i++ {
		row := ref.diffFlat[i*np : (i+1)*np]
		s := 0.0
		for j := 0; j < np; j++ {
			s += row[j] * nodal[j]
		}
		out[i] = s
	}
}

// NodalToModal transforms nodal values u(xi_i) to orthonormal Legendre modal coefficients \hat{u} = V^{-1} u.
func (ref *NodalReferenceElement1D) NodalToModal(nodal, outModal []float64) {
	np := ref.NumNodes
	for i := 0; i < np; i++ {
		row := ref.vInvFlat[i*np : (i+1)*np]
		s := 0.0
		for j := 0; j < np; j++ {
			s += row[j] * nodal[j]
		}
		outModal[i] = s
	}
}

// ModalToNodal transforms orthonormal Legendre modal coefficients \hat{u} back to nodal values u = V \hat{u}.
func (ref *NodalReferenceElement1D) ModalToNodal(modal, outNodal []float64) {
	np := ref.NumNodes
	for i := 0; i < np; i++ {
		row := ref.vFlat[i*np : (i+1)*np]
		s := 0.0
		for j := 0; j < np; j++ {
			s += row[j] * modal[j]
		}
		outNodal[i] = s
	}
}

// EvaluateAt evaluates the nodal polynomial u_h(xi) at an arbitrary reference coordinate xi in [-1, 1].
func (ref *NodalReferenceElement1D) EvaluateAt(nodal []float64, xi float64) float64 {
	var modalBuf [8]float64
	modal := modalBuf[:ref.NumNodes]
	ref.NodalToModal(nodal, modal)
	val := 0.0
	for j := 0; j < ref.NumNodes; j++ {
		norm := math.Sqrt((2.0*float64(j) + 1.0) / 2.0)
		pj, _, _ := legendrePolyAndDeriv(j, xi)
		val += modal[j] * norm * pj
	}
	return val
}

// ============================================================================
// Riemann Numerical Fluxes (Rusanov & Two-Wave HLLC) & Cockburn-Shu TVB Limiter
// ============================================================================

// RusanovScalarFlux computes the Rusanov / Local Lax-Friedrichs numerical flux
// f^*(u_L, u_R) = 0.5*(f_L + f_R) - 0.5*alpha*(u_R - u_L).
func RusanovScalarFlux(uL, uR, fL, fR, maxWaveSpeed float64) float64 {
	return 0.5*(fL+fR) - 0.5*maxWaveSpeed*(uR-uL)
}

// RusanovShallowWaterFlux computes the Rusanov numerical flux for the 1D Shallow Water system
// U = [h, q]^T, F(U) = [q, q^2/h + 0.5*g*h^2]^T with gravitational / impact parameter g > 0.
func RusanovShallowWaterFlux(hL, qL, hR, qR, g float64) (fH, fQ, maxSpeed float64) {
	const dryFloor = 1e-14
	hLc := math.Max(hL, dryFloor)
	hRc := math.Max(hR, dryFloor)
	uL := qL / hLc
	uR := qR / hRc
	cL := math.Sqrt(g * hLc)
	cR := math.Sqrt(g * hRc)

	fHL := qL
	fQL := qL*uL + 0.5*g*hLc*hLc
	fHR := qR
	fQR := qR*uR + 0.5*g*hRc*hRc

	maxSpeed = math.Max(math.Abs(uL)+cL, math.Abs(uR)+cR)
	fH = 0.5*(fHL+fHR) - 0.5*maxSpeed*(hRc-hLc)
	fQ = 0.5*(fQL+fQR) - 0.5*maxSpeed*(qR-qL)
	return fH, fQ, maxSpeed
}

// HLLCShallowWaterFlux computes Toro's positivity-preserving two-wave + contact HLLC numerical flux
// for the 1D Nonlinear Shallow Water system U = [h, q]^T, F(U) = [q, q^2/h + 0.5*g*h^2]^T.
// It uses Roe + Toro Two-Rarefaction / Rankine-Hugoniot wave-speed bounds S_L <= S_* <= S_R,
// capturing both isolated shocks and contact jumps cleanly while preserving depth positivity.
func HLLCShallowWaterFlux(hL, qL, hR, qR, g float64) (fH, fQ, maxSpeed float64) {
	const dryFloor = 1e-14
	hLc := math.Max(hL, dryFloor)
	hRc := math.Max(hR, dryFloor)
	uL := qL / hLc
	uR := qR / hRc
	cL := math.Sqrt(g * hLc)
	cR := math.Sqrt(g * hRc)

	// Two-rarefaction star-region depth estimate for Toro's shock-rarefaction wave-speed factor q_K.
	cStarEst := 0.5*(cL+cR) + 0.25*(uL-uR)
	hStarEst := 0.0
	if cStarEst > 0 {
		hStarEst = (cStarEst * cStarEst) / g
	}
	qFactorL := 1.0
	if hStarEst > hLc {
		qFactorL = math.Sqrt(0.5 * (hStarEst + hLc) * hStarEst / (hLc * hLc))
	}
	qFactorR := 1.0
	if hStarEst > hRc {
		qFactorR = math.Sqrt(0.5 * (hStarEst + hRc) * hStarEst / (hRc * hRc))
	}

	// Roe-averaged speeds combined with Toro bounds (Einfeldt-Toro entropy-satisfying bounds).
	sqrtHL := math.Sqrt(hLc)
	sqrtHR := math.Sqrt(hRc)
	uRoe := (sqrtHL*uL + sqrtHR*uR) / (sqrtHL + sqrtHR)
	cRoe := math.Sqrt(0.5 * g * (hLc + hRc))

	sL := math.Min(uL-cL*qFactorL, uRoe-cRoe)
	sR := math.Max(uR+cR*qFactorR, uRoe+cRoe)
	maxSpeed = math.Max(math.Abs(sL), math.Abs(sR))

	fHL := qL
	pL := 0.5 * g * hLc * hLc
	fQL := qL*uL + pL
	if sL >= 0.0 {
		return fHL, fQL, maxSpeed
	}

	fHR := qR
	pR := 0.5 * g * hRc * hRc
	fQR := qR*uR + pR
	if sR <= 0.0 {
		return fHR, fQR, maxSpeed
	}

	// Middle wave speed S_* from Rankine-Hugoniot normal momentum consistency.
	aL := hLc * (uL - sL) // > 0 since sL < uL
	aR := hRc * (sR - uR) // > 0 since sR > uR
	denom := aL + aR
	if denom <= 1e-15 {
		return RusanovShallowWaterFlux(hL, qL, hR, qR, g)
	}
	sStar := (pL - pR + aL*uL + aR*uR) / denom
	if sStar < sL {
		sStar = sL
	} else if sStar > sR {
		sStar = sR
	}

	if sStar >= 0.0 {
		if math.Abs(sL-sStar) <= 1e-15 {
			return fHL, fQL, maxSpeed
		}
		hStarL := hLc * (sL - uL) / (sL - sStar)
		qStarL := hStarL * sStar
		return fHL + sL*(hStarL-hLc), fQL + sL*(qStarL-qL), maxSpeed
	}

	if math.Abs(sR-sStar) <= 1e-15 {
		return fHR, fQR, maxSpeed
	}
	hStarR := hRc * (sR - uR) / (sR - sStar)
	qStarR := hStarR * sStar
	return fHR + sR*(hStarR-hRc), fQR + sR*(qStarR-qR), maxSpeed
}

// CockburnShuMinmodTVB evaluates Cockburn & Shu's Total-Variation-Bounded generalized minmod
// function \tilde{m}(a1, a2, a3; M, dx): if |a1| <= M * dx^2, it returns a1 untouched so smooth
// extrema retain full (P+1)-th order spectral accuracy; otherwise it applies pure minmod.
func CockburnShuMinmodTVB(a1, a2, a3, M, dx float64) float64 {
	return minmodTVB(a1, a2, a3, M, dx)
}

// ApplyModalTVBLimiterScalar applies Cockburn-Shu's modal/hierarchical TVB slope limiter to a flat
// K*np scalar Nodal DG state array. Untroubled cells retain all Legendre modes 0..P untouched;
// troubled cells near discontinuities project hierarchically onto their TVB-limited linear mode
// while preserving the exact element cell average \bar{u}_k.
func ApplyModalTVBLimiterScalar(
	ref *NodalReferenceElement1D,
	uFlat []float64,
	numElements int,
	dx, tvbM float64,
	bc BoundaryKind,
	avgsScratch []float64,
) int {
	np := ref.NumNodes
	for k := 0; k < numElements; k++ {
		avgsScratch[k] = ref.CellAverage(uFlat[k*np : (k+1)*np])
	}

	triggered := 0
	for k := 0; k < numElements; k++ {
		var uBarMinus, uBarPlus float64
		switch bc {
		case BoundaryPeriodic:
			uBarMinus = avgsScratch[(k-1+numElements)%numElements]
			uBarPlus = avgsScratch[(k+1)%numElements]
		default:
			if k == 0 {
				uBarMinus = avgsScratch[0]
			} else {
				uBarMinus = avgsScratch[k-1]
			}
			if k == numElements-1 {
				uBarPlus = avgsScratch[numElements-1]
			} else {
				uBarPlus = avgsScratch[k+1]
			}
		}

		cell := uFlat[k*np : (k+1)*np]
		uBar := avgsScratch[k]
		tildeR := cell[np-1] - uBar
		tildeL := uBar - cell[0]
		dPlus := uBarPlus - uBar
		dMinus := uBar - uBarMinus

		modR := minmodTVB(tildeR, dPlus, dMinus, tvbM, dx)
		modL := minmodTVB(tildeL, dPlus, dMinus, tvbM, dx)

		if math.Abs(modR-tildeR) > 1e-12 || math.Abs(modL-tildeL) > 1e-12 {
			triggered++
			// Zero higher oscillatory modes P_2..P_P and limit linear Legendre mode P_1(xi) = xi.
			slope := minmodPure(0.5*(modR+modL), dPlus, dMinus)
			for i := 0; i < np; i++ {
				cell[i] = uBar + slope*ref.NodesXi[i]
			}
		}
	}
	return triggered
}

// ============================================================================
// Smooth Spectral Convergence & Burgers Shock Verification
// ============================================================================

// SpectralConvergenceReport summarizes empirical L2/Linf convergence orders for Nodal DG.
type SpectralConvergenceReport struct {
	OrderP            int      `json:"order_p"`
	TVBM              float64  `json:"tvb_m"`
	LimiterEnabled    bool     `json:"limiter_enabled"`
	MeshElements      []int    `json:"mesh_elements"`
	L2Errors          []float64 `json:"l2_errors"`
	LInfErrors        []float64 `json:"linf_errors"`
	EmpiricalOrdersL2 []float64 `json:"empirical_orders_l2"`
	AverageOrderL2    float64  `json:"average_order_l2"`
	MaxMassDriftAbs   float64  `json:"max_mass_drift_abs"`
	TotalLimiterHits  int      `json:"total_limiter_hits"`
	OrderVerified     bool     `json:"order_verified"`
}

// VerifyNodalDGSpectralOrder runs smooth periodic advection u_t + a u_x = 0 with u(x,0) = sin(2*pi*x)
// across refined meshes K in {8, 16, 32} (or {8, 16} for P >= 4 so errors stay well above float64
// machine epsilon) using NodalReferenceElement1D + Rusanov upwind flux + SSPRK3 (+ optional TVB limiter),
// certifying empirical L2 convergence order >= P + 0.7 (specifically >= 3.8 for P=3 and >= 4.7 for P=4).
func VerifyNodalDGSpectralOrder(orderP int, useTVBLimiter bool, tvbM float64) (SpectralConvergenceReport, error) {
	ref, err := NewNodalReferenceElement1D(orderP)
	if err != nil {
		return SpectralConvergenceReport{}, err
	}

	meshes := []int{8, 16, 32}
	if orderP >= 4 {
		meshes = []int{8, 16}
	}

	const (
		domA      = 0.0
		domB      = 1.0
		speedA    = 1.0
		finalTime = 0.5
	)

	l2Errs := make([]float64, len(meshes))
	linfErrs := make([]float64, len(meshes))
	maxDrift := 0.0
	totalHits := 0

	for idx, K := range meshes {
		np := ref.NumNodes
		dx := (domB - domA) / float64(K)
		jac := 0.5 * dx

		u := make([]float64, K*np)
		u1 := make([]float64, K*np)
		u2 := make([]float64, K*np)
		rhs := make([]float64, K*np)
		fStar := make([]float64, K)
		avgs := make([]float64, K)
		var fLoc, dfLoc [8]float64

		for k := 0; k < K; k++ {
			xC := domA + (float64(k)+0.5)*dx
			for i := 0; i < np; i++ {
				x := xC + jac*ref.NodesXi[i]
				u[k*np+i] = math.Sin(2.0 * math.Pi * x)
			}
		}

		massOf := func(state []float64) float64 {
			m := 0.0
			for k := 0; k < K; k++ {
				m += dx * ref.CellAverage(state[k*np:(k+1)*np])
			}
			return m
		}
		initMass := massOf(u)

		evalRHS := func(state, out []float64) {
			for k := 0; k < K; k++ {
				km := (k - 1 + K) % K
				uL := state[km*np+(np-1)]
				uR := state[k*np]
				fStar[k] = RusanovScalarFlux(uL, uR, speedA*uL, speedA*uR, math.Abs(speedA))
			}
			for k := 0; k < K; k++ {
				kp := (k + 1) % K
				cell := state[k*np : (k+1)*np]
				for i := 0; i < np; i++ {
					fLoc[i] = speedA * cell[i]
				}
				ref.Differentiate(fLoc[:np], dfLoc[:np])
				jumpL := fStar[k] - fLoc[0]
				jumpR := fLoc[np-1] - fStar[kp]
				outCell := out[k*np : (k+1)*np]
				invJac := 1.0 / jac
				for i := 0; i < np; i++ {
					outCell[i] = (-dfLoc[i] + ref.lift0[i]*jumpL + ref.lift1[i]*jumpR) * invJac
				}
			}
		}

		cfl := 0.2 / float64(2*orderP+1)
		dt := cfl * dx / math.Abs(speedA)
		if orderP >= 3 {
			dtAcc := 0.4 * math.Pow(dx, float64(orderP+1)/3.0) / math.Abs(speedA)
			if dtAcc < dt {
				dt = dtAcc
			}
		}

		if useTVBLimiter {
			totalHits += ApplyModalTVBLimiterScalar(ref, u, K, dx, tvbM, BoundaryPeriodic, avgs)
		}

		t := 0.0
		for t < finalTime-1e-14 {
			stepDt := dt
			if t+stepDt > finalTime {
				stepDt = finalTime - t
			}

			// Shu-Osher SSPRK3 Stage 1
			evalRHS(u, rhs)
			for m := range u {
				u1[m] = u[m] + stepDt*rhs[m]
			}
			if useTVBLimiter {
				totalHits += ApplyModalTVBLimiterScalar(ref, u1, K, dx, tvbM, BoundaryPeriodic, avgs)
			}

			// Shu-Osher SSPRK3 Stage 2
			evalRHS(u1, rhs)
			for m := range u {
				u2[m] = 0.75*u[m] + 0.25*(u1[m]+stepDt*rhs[m])
			}
			if useTVBLimiter {
				totalHits += ApplyModalTVBLimiterScalar(ref, u2, K, dx, tvbM, BoundaryPeriodic, avgs)
			}

			// Shu-Osher SSPRK3 Stage 3
			evalRHS(u2, rhs)
			for m := range u {
				u[m] = (1.0/3.0)*u[m] + (2.0/3.0)*(u2[m]+stepDt*rhs[m])
			}
			if useTVBLimiter {
				totalHits += ApplyModalTVBLimiterScalar(ref, u, K, dx, tvbM, BoundaryPeriodic, avgs)
			}

			t += stepDt
		}

		finMass := massOf(u)
		if d := math.Abs(finMass - initMass); d > maxDrift {
			maxDrift = d
		}

		l2Sq := 0.0
		linf := 0.0
		for k := 0; k < K; k++ {
			xC := domA + (float64(k)+0.5)*dx
			for i := 0; i < np; i++ {
				x := xC + jac*ref.NodesXi[i]
				exact := math.Sin(2.0 * math.Pi * (x - speedA*finalTime))
				errAbs := math.Abs(u[k*np+i] - exact)
				if errAbs > linf {
					linf = errAbs
				}
				l2Sq += jac * ref.WeightsW[i] * errAbs * errAbs
			}
		}
		l2Errs[idx] = math.Sqrt(l2Sq)
		linfErrs[idx] = linf
	}

	orders := make([]float64, len(meshes)-1)
	sumOrders := 0.0
	for i := 0; i+1 < len(meshes); i++ {
		ratioH := float64(meshes[i+1]) / float64(meshes[i])
		orders[i] = math.Log(l2Errs[i]/l2Errs[i+1]) / math.Log(ratioH)
		sumOrders += orders[i]
	}
	avgOrder := sumOrders / float64(len(orders))

	targetOrder := float64(orderP) + 0.7
	if orderP == 3 {
		targetOrder = 3.8
	} else if orderP == 4 {
		targetOrder = 4.7
	}

	return SpectralConvergenceReport{
		OrderP:            orderP,
		TVBM:              tvbM,
		LimiterEnabled:    useTVBLimiter,
		MeshElements:      meshes,
		L2Errors:          l2Errs,
		LInfErrors:        linfErrs,
		EmpiricalOrdersL2: orders,
		AverageOrderL2:    avgOrder,
		MaxMassDriftAbs:   maxDrift,
		TotalLimiterHits:  totalHits,
		OrderVerified:     avgOrder >= targetOrder && maxDrift < 1e-12,
	}, nil
}

// ============================================================================
// 1D Nonlinear Shallow-Water / Order-Book Liquidity Dam-Break Nodal DG + HLLC
// ============================================================================

// StokerDamBreakSolution encapsulates the exact analytical Riemann dam-break wave structure
// (Stoker 1957) for 1D Nonlinear Shallow Water on (-inf, +inf) with jump at DamX0.
type StokerDamBreakSolution struct {
	GravityG            float64 `json:"gravity_g"`
	DamX0               float64 `json:"dam_x0"`
	LeftDepthHL         float64 `json:"left_depth_hl"`
	RightDepthHR        float64 `json:"right_depth_hr"`
	StarDepthH          float64 `json:"star_depth_h"`
	StarVelocityU       float64 `json:"star_velocity_u"`
	ShockSpeedS         float64 `json:"shock_speed_s"`
	RarefactionHeadVel  float64 `json:"rarefaction_head_vel"`
	RarefactionTailVel  float64 `json:"rarefaction_tail_vel"`
	RankineHugoniotRes  float64 `json:"rankine_hugoniot_res"`
}

// SolveExactStokerDamBreak solves Stoker's transcendental Riemann invariant + Rankine-Hugoniot
// jump relation to machine precision via safeguarded Newton-bisection for h_L > h_R > 0, u_L = u_R = 0.
func SolveExactStokerDamBreak(hL, hR, g, damX0 float64) (StokerDamBreakSolution, error) {
	if hL <= 0 || hR <= 0 || !(hL > hR) || g <= 0 {
		return StokerDamBreakSolution{}, errors.New("dg: Stoker dam-break requires hL > hR > 0 and g > 0")
	}
	cL := math.Sqrt(g * hL)

	phi := func(hs float64) float64 {
		cs := math.Sqrt(g * hs)
		shockU := (hs - hR) * math.Sqrt(g*(hs+hR)/(2.0*hs*hR))
		return 2.0*(cs-cL) + shockU
	}

	lo, hi := hR, hL
	hs := 0.5 * (lo + hi)
	for iter := 0; iter < 60; iter++ {
		f := phi(hs)
		if math.Abs(f) <= 1e-15 {
			break
		}
		if f < 0 {
			lo = hs
		} else {
			hi = hs
		}
		eps := 1e-8 * hs
		df := (phi(hs+eps) - phi(hs-eps)) / (2.0 * eps)
		next := hs - f/df
		if next <= lo || next >= hi || math.IsNaN(next) {
			next = 0.5 * (lo + hi)
		}
		if math.Abs(next-hs) <= 1e-15*hs {
			hs = next
			break
		}
		hs = next
	}

	cs := math.Sqrt(g * hs)
	us := 2.0 * (cL - cs)
	sShock := (hs * us) / (hs - hR)

	// Verify Rankine-Hugoniot momentum jump residual across shock S.
	momJumpLHS := (hs*us*us + 0.5*g*hs*hs) - (0.5 * g * hR * hR)
	momJumpRHS := sShock * (hs * us)
	rhRes := math.Abs(momJumpLHS - momJumpRHS)

	return StokerDamBreakSolution{
		GravityG:           g,
		DamX0:              damX0,
		LeftDepthHL:        hL,
		RightDepthHR:       hR,
		StarDepthH:         hs,
		StarVelocityU:      us,
		ShockSpeedS:        sShock,
		RarefactionHeadVel: -cL,
		RarefactionTailVel: us - cs,
		RankineHugoniotRes: rhRes,
	}, nil
}

// Evaluate returns the exact Stoker analytical (h(x,t), u(x,t), q(x,t)) state at position x and time t >= 0.
func (st StokerDamBreakSolution) Evaluate(x, t float64) (h, u, q float64) {
	if t <= 0 {
		if x < st.DamX0 {
			return st.LeftDepthHL, 0.0, 0.0
		}
		return st.RightDepthHR, 0.0, 0.0
	}
	xi := (x - st.DamX0) / t
	cL := math.Sqrt(st.GravityG * st.LeftDepthHL)
	if xi <= st.RarefactionHeadVel {
		return st.LeftDepthHL, 0.0, 0.0
	}
	if xi <= st.RarefactionTailVel {
		c := (2.0*cL - xi) / 3.0
		h = (c * c) / st.GravityG
		u = (2.0 / 3.0) * (cL + xi)
		return h, u, h * u
	}
	if xi < st.ShockSpeedS {
		return st.StarDepthH, st.StarVelocityU, st.StarDepthH * st.StarVelocityU
	}
	return st.RightDepthHR, 0.0, 0.0
}

// ShallowWaterDGStepper holds pre-allocated contiguous buffers for zero-allocation SSPRK3 steps
// of the 1D Nonlinear Shallow Water Nodal DG + HLLC + Characteristic TVB + Zhang-Shu Positivity solver.
type ShallowWaterDGStepper struct {
	Ref             *NodalReferenceElement1D
	NumElements     int
	DomainA         float64
	DomainB         float64
	DX              float64
	Jac             float64
	GravityG        float64
	Riemann         RiemannSolverKind
	Boundary        BoundaryKind
	UseTVBLimiter   bool
	TVBM            float64
	PositivityFloor float64

	H []float64 // Flat [NumElements * NumNodes] depth h(x_k(xi_i))
	Q []float64 // Flat [NumElements * NumNodes] discharge/momentum q = h*u

	LimiterTriggers  int
	PositivityScales int

	// Pre-allocated scratch buffers so StepSSPRK3 performs 0 heap allocations.
	h1, q1     []float64
	h2, q2     []float64
	rhsH, rhsQ []float64
	fStarH     []float64
	fStarQ     []float64
	avgH, avgQ []float64
}

// NewShallowWaterDGStepper allocates a reusable zero-allocation Nodal DG Shallow Water stepper.
func NewShallowWaterDGStepper(
	orderP, numElements int,
	domainA, domainB, gravityG float64,
	riemann RiemannSolverKind,
	boundary BoundaryKind,
	useTVBLimiter bool,
	tvbM float64,
) (*ShallowWaterDGStepper, error) {
	if numElements < 2 {
		return nil, errors.New("dg: NumElements must be >= 2")
	}
	if !(domainB > domainA) {
		return nil, errors.New("dg: DomainB must be > DomainA")
	}
	if gravityG <= 0 {
		return nil, errors.New("dg: GravityG must be > 0")
	}
	ref, err := NewNodalReferenceElement1D(orderP)
	if err != nil {
		return nil, err
	}
	if riemann == "" {
		riemann = RiemannHLLC
	}
	if boundary == "" {
		boundary = BoundaryReflectiveWall
	}

	np := ref.NumNodes
	nTot := numElements * np
	dx := (domainB - domainA) / float64(numElements)

	return &ShallowWaterDGStepper{
		Ref:             ref,
		NumElements:     numElements,
		DomainA:         domainA,
		DomainB:         domainB,
		DX:              dx,
		Jac:             0.5 * dx,
		GravityG:        gravityG,
		Riemann:         riemann,
		Boundary:        boundary,
		UseTVBLimiter:   useTVBLimiter,
		TVBM:            tvbM,
		PositivityFloor: 1e-12,
		H:               make([]float64, nTot),
		Q:               make([]float64, nTot),
		h1:              make([]float64, nTot),
		q1:              make([]float64, nTot),
		h2:              make([]float64, nTot),
		q2:              make([]float64, nTot),
		rhsH:            make([]float64, nTot),
		rhsQ:            make([]float64, nTot),
		fStarH:          make([]float64, numElements+1),
		fStarQ:          make([]float64, numElements+1),
		avgH:            make([]float64, numElements),
		avgQ:            make([]float64, numElements),
	}, nil
}

// MaxWaveSpeed returns max_{k,i} (|u_k(xi_i)| + sqrt(g * h_k(xi_i))) over all LGL nodes.
func (st *ShallowWaterDGStepper) MaxWaveSpeed() float64 {
	maxS := 1e-8
	for idx, hVal := range st.H {
		hc := math.Max(hVal, st.PositivityFloor)
		u := math.Abs(st.Q[idx]) / hc
		c := math.Sqrt(st.GravityG * hc)
		if u+c > maxS {
			maxS = u + c
		}
	}
	return maxS
}

// TotalMass computes the exact discrete integral \int_{DomainA}^{DomainB} h_h(x) dx.
func (st *ShallowWaterDGStepper) TotalMass() float64 {
	np := st.Ref.NumNodes
	m := 0.0
	for k := 0; k < st.NumElements; k++ {
		m += st.DX * st.Ref.CellAverage(st.H[k*np:(k+1)*np])
	}
	return m
}

// StepSSPRK3 advances (H, Q) by one 3-stage Shu-Osher SSPRK3 time step dt with characteristic-wise
// Cockburn-Shu TVB slope limiting and Zhang-Shu positivity preservation after each stage (0 allocs/op).
func (st *ShallowWaterDGStepper) StepSSPRK3(dt float64) {
	// Stage 1: U^{(1)} = U^n + dt * L(U^n)
	st.evalRHSInto(st.H, st.Q, st.rhsH, st.rhsQ)
	for i := range st.H {
		st.h1[i] = st.H[i] + dt*st.rhsH[i]
		st.q1[i] = st.Q[i] + dt*st.rhsQ[i]
	}
	st.applyCharacteristicTVBAndPositivity(st.h1, st.q1)

	// Stage 2: U^{(2)} = (3/4)*U^n + (1/4)*(U^{(1)} + dt * L(U^{(1)}))
	st.evalRHSInto(st.h1, st.q1, st.rhsH, st.rhsQ)
	for i := range st.H {
		st.h2[i] = 0.75*st.H[i] + 0.25*(st.h1[i]+dt*st.rhsH[i])
		st.q2[i] = 0.75*st.Q[i] + 0.25*(st.q1[i]+dt*st.rhsQ[i])
	}
	st.applyCharacteristicTVBAndPositivity(st.h2, st.q2)

	// Stage 3: U^{n+1} = (1/3)*U^n + (2/3)*(U^{(2)} + dt * L(U^{(2)}))
	st.evalRHSInto(st.h2, st.q2, st.rhsH, st.rhsQ)
	c1 := 1.0 / 3.0
	c2 := 2.0 / 3.0
	for i := range st.H {
		st.H[i] = c1*st.H[i] + c2*(st.h2[i]+dt*st.rhsH[i])
		st.Q[i] = c1*st.Q[i] + c2*(st.q2[i]+dt*st.rhsQ[i])
	}
	st.applyCharacteristicTVBAndPositivity(st.H, st.Q)
}

func (st *ShallowWaterDGStepper) evalFlux(hL, qL, hR, qR float64) (fH, fQ float64) {
	if st.Riemann == RiemannRusanov {
		fH, fQ, _ = RusanovShallowWaterFlux(hL, qL, hR, qR, st.GravityG)
		return fH, fQ
	}
	fH, fQ, _ = HLLCShallowWaterFlux(hL, qL, hR, qR, st.GravityG)
	return fH, fQ
}

func (st *ShallowWaterDGStepper) evalRHSInto(hState, qState, outH, outQ []float64) {
	K := st.NumElements
	np := st.Ref.NumNodes
	g := st.GravityG

	// 1. Evaluate all K+1 element-interface Riemann fluxes f^*_{k-1/2} for k = 0..K.
	switch st.Boundary {
	case BoundaryPeriodic:
		hL := hState[(K-1)*np+(np-1)]
		qL := qState[(K-1)*np+(np-1)]
		hR := hState[0]
		qR := qState[0]
		fH0, fQ0 := st.evalFlux(hL, qL, hR, qR)
		st.fStarH[0], st.fStarQ[0] = fH0, fQ0
		st.fStarH[K], st.fStarQ[K] = fH0, fQ0
	case BoundaryTransmissive:
		st.fStarH[0], st.fStarQ[0] = st.evalFlux(hState[0], qState[0], hState[0], qState[0])
		last := (K-1)*np + (np - 1)
		st.fStarH[K], st.fStarQ[K] = st.evalFlux(hState[last], qState[last], hState[last], qState[last])
	default: // BoundaryReflectiveWall: impermeable wall => fStarH == 0 identically!
		_, fQ0 := st.evalFlux(hState[0], -qState[0], hState[0], qState[0])
		st.fStarH[0], st.fStarQ[0] = 0.0, fQ0
		last := (K-1)*np + (np - 1)
		_, fQK := st.evalFlux(hState[last], qState[last], hState[last], -qState[last])
		st.fStarH[K], st.fStarQ[K] = 0.0, fQK
	}

	for k := 1; k < K; k++ {
		iL := (k-1)*np + (np - 1)
		iR := k * np
		st.fStarH[k], st.fStarQ[k] = st.evalFlux(hState[iL], qState[iL], hState[iR], qState[iR])
	}

	// 2. Strong-form Nodal DG element volume + surface LIFT operator.
	var fLocH, fLocQ, dfH, dfQ [8]float64
	invJac := 1.0 / st.Jac
	diffFlat := st.Ref.diffFlat
	lift0 := st.Ref.lift0
	lift1 := st.Ref.lift1

	for k := 0; k < K; k++ {
		base := k * np
		for i := 0; i < np; i++ {
			hi := math.Max(hState[base+i], st.PositivityFloor)
			qi := qState[base+i]
			fLocH[i] = qi
			fLocQ[i] = (qi*qi)/hi + 0.5*g*hi*hi
		}

		for i := 0; i < np; i++ {
			row := diffFlat[i*np : (i+1)*np]
			sH, sQ := 0.0, 0.0
			for j := 0; j < np; j++ {
				r := row[j]
				sH += r * fLocH[j]
				sQ += r * fLocQ[j]
			}
			dfH[i] = sH
			dfQ[i] = sQ
		}

		jumpLH := st.fStarH[k] - fLocH[0]
		jumpRH := fLocH[np-1] - st.fStarH[k+1]
		jumpLQ := st.fStarQ[k] - fLocQ[0]
		jumpRQ := fLocQ[np-1] - st.fStarQ[k+1]

		for i := 0; i < np; i++ {
			outH[base+i] = (-dfH[i] + lift0[i]*jumpLH + lift1[i]*jumpRH) * invJac
			outQ[base+i] = (-dfQ[i] + lift0[i]*jumpLQ + lift1[i]*jumpRQ) * invJac
		}
	}
}

func (st *ShallowWaterDGStepper) applyCharacteristicTVBAndPositivity(hState, qState []float64) {
	K := st.NumElements
	np := st.Ref.NumNodes

	for k := 0; k < K; k++ {
		base := k * np
		st.avgH[k] = st.Ref.CellAverage(hState[base : base+np])
		st.avgQ[k] = st.Ref.CellAverage(qState[base : base+np])
	}

	if st.UseTVBLimiter {
		g := st.GravityG
		dx := st.DX
		M := st.TVBM

		for k := 0; k < K; k++ {
			var hMinus, qMinus, hPlus, qPlus float64
			switch st.Boundary {
			case BoundaryPeriodic:
				km := (k - 1 + K) % K
				kp := (k + 1) % K
				hMinus, qMinus = st.avgH[km], st.avgQ[km]
				hPlus, qPlus = st.avgH[kp], st.avgQ[kp]
			case BoundaryTransmissive:
				if k == 0 {
					hMinus, qMinus = st.avgH[0], st.avgQ[0]
				} else {
					hMinus, qMinus = st.avgH[k-1], st.avgQ[k-1]
				}
				if k == K-1 {
					hPlus, qPlus = st.avgH[K-1], st.avgQ[K-1]
				} else {
					hPlus, qPlus = st.avgH[k+1], st.avgQ[k+1]
				}
			default: // BoundaryReflectiveWall
				if k == 0 {
					hMinus, qMinus = st.avgH[0], -st.avgQ[0]
				} else {
					hMinus, qMinus = st.avgH[k-1], st.avgQ[k-1]
				}
				if k == K-1 {
					hPlus, qPlus = st.avgH[K-1], -st.avgQ[K-1]
				} else {
					hPlus, qPlus = st.avgH[k+1], st.avgQ[k+1]
				}
			}

			base := k * np
			hBar := math.Max(st.avgH[k], st.PositivityFloor)
			qBar := st.avgQ[k]
			uBar := qBar / hBar
			cBar := math.Sqrt(g * hBar)
			inv2c := 0.5 / cBar

			// Conserved boundary increments and neighbor cell-average jumps.
			tRH := hState[base+np-1] - st.avgH[k]
			tRQ := qState[base+np-1] - qBar
			tLH := st.avgH[k] - hState[base]
			tLQ := qBar - qState[base]

			dPH := hPlus - st.avgH[k]
			dPQ := qPlus - qBar
			dMH := st.avgH[k] - hMinus
			dMQ := qBar - qMinus

			// Left eigenvector projection L = (1/(2c)) * [ u+c, -1 ; -(u-c), 1 ]
			l1 := uBar + cBar
			l2 := uBar - cBar

			wR0 := inv2c * (l1*tRH - tRQ)
			wR1 := inv2c * (-l2*tRH + tRQ)
			wL0 := inv2c * (l1*tLH - tLQ)
			wL1 := inv2c * (-l2*tLH + tLQ)

			dP0 := inv2c * (l1*dPH - dPQ)
			dP1 := inv2c * (-l2*dPH + dPQ)
			dM0 := inv2c * (l1*dMH - dMQ)
			dM1 := inv2c * (-l2*dMH + dMQ)

			mR0 := minmodTVB(wR0, dP0, dM0, M, dx)
			mL0 := minmodTVB(wL0, dP0, dM0, M, dx)
			mR1 := minmodTVB(wR1, dP1, dM1, M, dx)
			mL1 := minmodTVB(wL1, dP1, dM1, M, dx)

			troubled := math.Abs(mR0-wR0) > 1e-12 || math.Abs(mL0-wL0) > 1e-12 ||
				math.Abs(mR1-wR1) > 1e-12 || math.Abs(mL1-wL1) > 1e-12

			if troubled {
				st.LimiterTriggers++
				s0 := minmodPure(0.5*(mR0+mL0), dP0, dM0)
				s1 := minmodPure(0.5*(mR1+mL1), dP1, dM1)
				// Right eigenvector reconstruction R = [ 1, 1 ; u-c, u+c ]
				slopeH := s0 + s1
				slopeQ := l2*s0 + l1*s1
				for i := 0; i < np; i++ {
					xi := st.Ref.NodesXi[i]
					hState[base+i] = st.avgH[k] + slopeH*xi
					qState[base+i] = qBar + slopeQ*xi
				}
			}
		}
	}

	// Zhang-Shu (2010) Positivity-Preserving Scaling Limiter on nodal depth h_k(xi_i):
	// Preserves cell average \bar{h}_k identically while guaranteeing h_k(xi_i) >= PositivityFloor > 0.
	eps := st.PositivityFloor
	for k := 0; k < K; k++ {
		base := k * np
		hBar := st.avgH[k]
		if hBar <= eps {
			for i := 0; i < np; i++ {
				hState[base+i] = eps
				qState[base+i] = 0.0
			}
			st.PositivityScales++
			continue
		}
		hMin := hState[base]
		for i := 1; i < np; i++ {
			if hState[base+i] < hMin {
				hMin = hState[base+i]
			}
		}
		if hMin < eps {
			theta := (hBar - eps) / (hBar - hMin)
			if theta < 0 {
				theta = 0
			} else if theta > 1 {
				theta = 1
			}
			for i := 0; i < np; i++ {
				hState[base+i] = hBar + theta*(hState[base+i]-hBar)
			}
			st.PositivityScales++
		}
	}
}

// ShallowWaterDGConfig configures a 1D Nonlinear Shallow Water Nodal DG simulation.
type ShallowWaterDGConfig struct {
	NumElements     int                     `json:"num_elements"`
	OrderP          int                     `json:"order_p"`
	DomainA         float64                 `json:"domain_a"`
	DomainB         float64                 `json:"domain_b"`
	FinalTime       float64                 `json:"final_time"`
	GravityG        float64                 `json:"gravity_g"`
	CFL             float64                 `json:"cfl,omitempty"`
	Riemann         RiemannSolverKind       `json:"riemann,omitempty"`
	Boundary        BoundaryKind            `json:"boundary,omitempty"`
	UseTVBLimiter   bool                    `json:"use_tvb_limiter"`
	TVBM            float64                 `json:"tvb_m,omitempty"`
	InitialCondFunc func(x float64) (h, q float64) `json:"-"`
}

// ShallowWaterDGResult summarizes a 1D Nonlinear Shallow Water Nodal DG simulation.
type ShallowWaterDGResult struct {
	NumElements              int         `json:"num_elements"`
	OrderP                   int         `json:"order_p"`
	Steps                    int         `json:"steps"`
	CellCenters              []float64   `json:"cell_centers"`
	CellAvgH                 []float64   `json:"cell_avg_h"`
	CellAvgQ                 []float64   `json:"cell_avg_q"`
	CellAvgU                 []float64   `json:"cell_avg_u"`
	PhysicalX                [][]float64 `json:"physical_x"`
	NodalH                   [][]float64 `json:"nodal_h"`
	NodalQ                   [][]float64 `json:"nodal_q"`
	MinNodalDepth            float64     `json:"min_nodal_depth"`
	MaxCellAvgDepth          float64     `json:"max_cell_avg_depth"`
	MinCellAvgDepth          float64     `json:"min_cell_avg_depth"`
	InitialMass              float64     `json:"initial_mass"`
	FinalMass                float64     `json:"final_mass"`
	MassDriftAbs             float64     `json:"mass_drift_abs"`
	TotalVariationH          float64     `json:"total_variation_h"`
	LimiterTriggers          int         `json:"limiter_triggers"`
	PositivityScales         int         `json:"positivity_scales"`
	PositivityVerified       bool        `json:"positivity_verified"`
	MassConservationVerified bool        `json:"mass_conservation_verified"`
}

// SolveShallowWaterDGHLLC integrates the 1D Nonlinear Shallow Water conservation laws
// \partial_t [h, hu]^T + \partial_x [hu, hu^2 + (1/2) g h^2]^T = 0 using high-order Nodal DG
// on LGL nodes, HLLC numerical flux, Cockburn-Shu characteristic TVB slope limiting,
// Zhang-Shu positivity preservation, and Shu-Osher SSPRK3 time integration.
func SolveShallowWaterDGHLLC(cfg ShallowWaterDGConfig) (ShallowWaterDGResult, error) {
	if cfg.FinalTime < 0 {
		return ShallowWaterDGResult{}, errors.New("dg: FinalTime must be >= 0")
	}
	if cfg.InitialCondFunc == nil {
		return ShallowWaterDGResult{}, errors.New("dg: InitialCondFunc must be non-nil")
	}
	g := cfg.GravityG
	if g <= 0 {
		g = 1.0
	}
	stepper, err := NewShallowWaterDGStepper(
		cfg.OrderP,
		cfg.NumElements,
		cfg.DomainA,
		cfg.DomainB,
		g,
		cfg.Riemann,
		cfg.Boundary,
		cfg.UseTVBLimiter,
		cfg.TVBM,
	)
	if err != nil {
		return ShallowWaterDGResult{}, err
	}

	K := stepper.NumElements
	np := stepper.Ref.NumNodes
	physX := make([][]float64, K)
	centers := make([]float64, K)

	for k := 0; k < K; k++ {
		xC := cfg.DomainA + (float64(k)+0.5)*stepper.DX
		centers[k] = xC
		physX[k] = make([]float64, np)
		for i := 0; i < np; i++ {
			x := xC + stepper.Jac*stepper.Ref.NodesXi[i]
			physX[k][i] = x
			h0, q0 := cfg.InitialCondFunc(x)
			if h0 <= 0 {
				return ShallowWaterDGResult{}, fmt.Errorf("dg: non-positive initial depth h=%e at x=%f", h0, x)
			}
			stepper.H[k*np+i] = h0
			stepper.Q[k*np+i] = q0
		}
	}

	initMass := stepper.TotalMass()
	stepper.applyCharacteristicTVBAndPositivity(stepper.H, stepper.Q)

	// Zhang-Shu positivity-preserving CFL bound: lambda_max * dt / dx <= 0.5 * w_0 = 1 / (P*(P+1)).
	posCFLMax := 0.9 / float64(cfg.OrderP*(cfg.OrderP+1))
	dgCFL := 0.25 / float64(2*cfg.OrderP+1)
	cfl := cfg.CFL
	if cfl <= 0 {
		cfl = math.Min(dgCFL, 0.8*posCFLMax)
	} else if cfl > posCFLMax {
		cfl = posCFLMax
	}

	t := 0.0
	steps := 0
	for t < cfg.FinalTime-1e-14 {
		maxSpeed := stepper.MaxWaveSpeed()
		dt := cfl * stepper.DX / maxSpeed
		if t+dt > cfg.FinalTime {
			dt = cfg.FinalTime - t
		}
		stepper.StepSSPRK3(dt)
		t += dt
		steps++
	}

	finMass := stepper.TotalMass()
	drift := math.Abs(finMass - initMass)

	nodalH := make([][]float64, K)
	nodalQ := make([][]float64, K)
	avgH := make([]float64, K)
	avgQ := make([]float64, K)
	avgU := make([]float64, K)

	minNodalH := math.Inf(1)
	minAvgH := math.Inf(1)
	maxAvgH := math.Inf(-1)

	for k := 0; k < K; k++ {
		base := k * np
		nodalH[k] = append([]float64(nil), stepper.H[base:base+np]...)
		nodalQ[k] = append([]float64(nil), stepper.Q[base:base+np]...)
		for i := 0; i < np; i++ {
			if stepper.H[base+i] < minNodalH {
				minNodalH = stepper.H[base+i]
			}
		}
		hk := stepper.Ref.CellAverage(nodalH[k])
		qk := stepper.Ref.CellAverage(nodalQ[k])
		avgH[k] = hk
		avgQ[k] = qk
		avgU[k] = qk / math.Max(hk, 1e-14)
		if hk < minAvgH {
			minAvgH = hk
		}
		if hk > maxAvgH {
			maxAvgH = hk
		}
	}

	tvH := 0.0
	for k := 0; k+1 < K; k++ {
		tvH += math.Abs(avgH[k+1] - avgH[k])
	}
	if cfg.Boundary == BoundaryPeriodic {
		tvH += math.Abs(avgH[0] - avgH[K-1])
	}

	return ShallowWaterDGResult{
		NumElements:              K,
		OrderP:                   cfg.OrderP,
		Steps:                    steps,
		CellCenters:              centers,
		CellAvgH:                 avgH,
		CellAvgQ:                 avgQ,
		CellAvgU:                 avgU,
		PhysicalX:                physX,
		NodalH:                   nodalH,
		NodalQ:                   nodalQ,
		MinNodalDepth:            minNodalH,
		MaxCellAvgDepth:          maxAvgH,
		MinCellAvgDepth:          minAvgH,
		InitialMass:              initMass,
		FinalMass:                finMass,
		MassDriftAbs:             drift,
		TotalVariationH:          tvH,
		LimiterTriggers:          stepper.LimiterTriggers,
		PositivityScales:         stepper.PositivityScales,
		PositivityVerified:       minNodalH > 0,
		MassConservationVerified: drift < 1e-12,
	}, nil
}

// LiquidityDamBreakConfig parameterizes an institutional limit-order-book (LOB) liquidity dam-break
// wave simulation on relative tick-price domain [DomainA, DomainB], where h(x,t) > 0 represents
// standing order-book depth, q(x,t) = h*u represents directional order-flow momentum, and
// ElasticityG plays the role of market-impact restoring pressure.
type LiquidityDamBreakConfig struct {
	NumElements     int     `json:"num_elements,omitempty"`
	OrderP          int     `json:"order_p,omitempty"`
	DomainA         float64 `json:"domain_a,omitempty"`
	DomainB         float64 `json:"domain_b,omitempty"`
	DamX0           float64 `json:"dam_x0,omitempty"`
	BidDepthHL      float64 `json:"bid_depth_hl,omitempty"`
	AskDepthHR      float64 `json:"ask_depth_hr,omitempty"`
	ElasticityG     float64 `json:"elasticity_g,omitempty"`
	FinalTime       float64 `json:"final_time,omitempty"`
	TVBM            float64 `json:"tvb_m,omitempty"`
}

// LiquidityShockWaveReport bundles the Nodal DG HLLC simulation result with exact Stoker analytical
// dam-break verification certificates for positivity, conservation, and non-oscillatory wave capture.
type LiquidityShockWaveReport struct {
	Simulation                ShallowWaterDGResult   `json:"simulation"`
	ExactStoker               StokerDamBreakSolution `json:"exact_stoker"`
	StokerL1ErrorDepth        float64                `json:"stoker_l1_error_depth"`
	StokerL2ErrorDepth        float64                `json:"stoker_l2_error_depth"`
	StokerL1ErrorVelocity     float64                `json:"stoker_l1_error_velocity"`
	ExactTotalVariationDepth  float64                `json:"exact_total_variation_depth"`
	MaxOvershootDepth         float64                `json:"max_overshoot_depth"`
	MaxUndershootDepth        float64                `json:"max_undershoot_depth"`
	PositivityVerified        bool                   `json:"positivity_verified"`
	MassConservationVerified  bool                   `json:"mass_conservation_verified"`
	NonOscillatoryVerified    bool                   `json:"non_oscillatory_verified"`
	StokerAgreementVerified   bool                   `json:"stoker_agreement_verified"`
}

// SimulateLiquidityShockWaveDG solves the coupled 1D Shallow-Water / Order-Book Liquidity Dam-Break
// system using high-order Nodal DG + HLLC Riemann flux + Characteristic Cockburn-Shu TVB limiting
// and verifies positivity (h > 0 everywhere), exact discrete mass conservation (< 1e-12), and
// non-oscillatory rarefaction + shock capture against Stoker's analytical Riemann dam-break solution.
func SimulateLiquidityShockWaveDG(cfg LiquidityDamBreakConfig) (LiquidityShockWaveReport, error) {
	K := cfg.NumElements
	if K <= 0 {
		K = 160
	}
	orderP := cfg.OrderP
	if orderP <= 0 {
		orderP = 3
	}
	domA := cfg.DomainA
	domB := cfg.DomainB
	if domA == 0 && domB == 0 {
		domA = -1.0
		domB = 1.0
	}
	hL := cfg.BidDepthHL
	if hL <= 0 {
		hL = 2.0
	}
	hR := cfg.AskDepthHR
	if hR <= 0 {
		hR = 0.5
	}
	g := cfg.ElasticityG
	if g <= 0 {
		g = 1.0
	}
	tFinal := cfg.FinalTime
	if tFinal <= 0 {
		tFinal = 0.30
	}

	stoker, err := SolveExactStokerDamBreak(hL, hR, g, cfg.DamX0)
	if err != nil {
		return LiquidityShockWaveReport{}, err
	}

	sim, err := SolveShallowWaterDGHLLC(ShallowWaterDGConfig{
		NumElements:   K,
		OrderP:        orderP,
		DomainA:       domA,
		DomainB:       domB,
		FinalTime:     tFinal,
		GravityG:      g,
		Riemann:       RiemannHLLC,
		Boundary:      BoundaryReflectiveWall,
		UseTVBLimiter: true,
		TVBM:          cfg.TVBM,
		InitialCondFunc: func(x float64) (h, q float64) {
			if x < cfg.DamX0 {
				return hL, 0.0
			}
			return hR, 0.0
		},
	})
	if err != nil {
		return LiquidityShockWaveReport{}, err
	}

	dx := (domB - domA) / float64(K)
	l1H := 0.0
	l2SqH := 0.0
	l1U := 0.0
	for k := 0; k < K; k++ {
		hEx, uEx, _ := stoker.Evaluate(sim.CellCenters[k], tFinal)
		dh := math.Abs(sim.CellAvgH[k] - hEx)
		du := math.Abs(sim.CellAvgU[k] - uEx)
		l1H += dx * dh
		l2SqH += dx * dh * dh
		l1U += dx * du
	}
	l2H := math.Sqrt(l2SqH)

	exactTV := hL - hR
	overshoot := math.Max(0.0, sim.MaxCellAvgDepth-hL)
	undershoot := math.Max(0.0, hR-sim.MinCellAvgDepth)
	nonOscOK := overshoot <= 2e-3 && undershoot <= 2e-3 && sim.TotalVariationH <= exactTV+5e-3
	stokerOK := l1H <= 0.025 && l2H <= 0.08 && l1U <= 0.03

	return LiquidityShockWaveReport{
		Simulation:               sim,
		ExactStoker:              stoker,
		StokerL1ErrorDepth:       l1H,
		StokerL2ErrorDepth:       l2H,
		StokerL1ErrorVelocity:    l1U,
		ExactTotalVariationDepth: exactTV,
		MaxOvershootDepth:        overshoot,
		MaxUndershootDepth:       undershoot,
		PositivityVerified:       sim.PositivityVerified,
		MassConservationVerified: sim.MassConservationVerified,
		NonOscillatoryVerified:   nonOscOK,
		StokerAgreementVerified:  stokerOK,
	}, nil
}

func intPowFloat(x float64, m int) float64 {
	if m <= 0 {
		return 1.0
	}
	res := 1.0
	for i := 0; i < m; i++ {
		res *= x
	}
	return res
}

// BurgersShockFormationReport certifies pre-breaking smooth accuracy (t < 1/(2*pi)) and
// post-breaking non-oscillatory N-wave shock capture (t > 1/(2*pi)) for Inviscid Burgers.
type BurgersShockFormationReport struct {
	OrderP                     int     `json:"order_p"`
	NumElements                int     `json:"num_elements"`
	BreakingTimeExact          float64 `json:"breaking_time_exact"`
	PreShockL2Error            float64 `json:"pre_shock_l2_error"`
	PostShockMassDriftAbs      float64 `json:"post_shock_mass_drift_abs"`
	PostShockTotalVariation    float64 `json:"post_shock_total_variation"`
	PostShockMinCellAvg        float64 `json:"post_shock_min_cell_avg"`
	PostShockMaxCellAvg        float64 `json:"post_shock_max_cell_avg"`
	PostShockLimiterTriggers   int     `json:"post_shock_limiter_triggers"`
	SmoothAndShockCaptureValid bool    `json:"smooth_and_shock_capture_valid"`
}

// VerifyBurgersShockFormationDG solves u_t + (0.5 u^2)_x = 0 with u(x,0) = 0.5 + sin(2*pi*x) on
// periodic [0, 1], verifying exact characteristic agreement before shock formation (t = 0.08 < 1/(2*pi))
// and non-oscillatory TVB shock capture after shock formation (t = 0.32 > 1/(2*pi)).
func VerifyBurgersShockFormationDG(orderP, numElements int, tvbM float64) (BurgersShockFormationReport, error) {
	ref, err := NewNodalReferenceElement1D(orderP)
	if err != nil {
		return BurgersShockFormationReport{}, err
	}
	if numElements < 8 {
		numElements = 64
	}
	np := ref.NumNodes
	dx := 1.0 / float64(numElements)
	jac := 0.5 * dx

	initGrid := make([][]float64, numElements)
	for k := 0; k < numElements; k++ {
		xC := (float64(k) + 0.5) * dx
		initGrid[k] = make([]float64, np)
		for i := 0; i < np; i++ {
			x := xC + jac*ref.NodesXi[i]
			initGrid[k][i] = 0.5 + math.Sin(2.0*math.Pi*x)
		}
	}

	preShock, err := Simulate(Config{
		NumElements:     numElements,
		DegreeP:         orderP,
		DomainA:         0.0,
		DomainB:         1.0,
		FinalTime:       0.08,
		Flux:            InviscidBurgersFlux,
		UseSlopeLimiter: true,
		TVBM:            50.0,
		InitialNodal:    initGrid,
	})
	if err != nil {
		return BurgersShockFormationReport{}, err
	}

	// Exact implicit characteristic solution u = 0.5 + sin(2*pi*(x - u*t)) for t = 0.08 < 1/(2*pi).
	l2Sq := 0.0
	for k := 0; k < numElements; k++ {
		for i := 0; i < np; i++ {
			x := preShock.PhysicalX[k][i]
			uEx := 0.5 + math.Sin(2.0*math.Pi*x)
			for iter := 0; iter < 25; iter++ {
				arg := 2.0 * math.Pi * (x - uEx*0.08)
				f := uEx - (0.5 + math.Sin(arg))
				df := 1.0 + 2.0*math.Pi*0.08*math.Cos(arg)
				du := f / df
				uEx -= du
				if math.Abs(du) <= 1e-15 {
					break
				}
			}
			diff := preShock.FinalU[k][i] - uEx
			l2Sq += jac * ref.WeightsW[i] * diff * diff
		}
	}
	preL2 := math.Sqrt(l2Sq)

	postShock, err := Simulate(Config{
		NumElements:     numElements,
		DegreeP:         orderP,
		DomainA:         0.0,
		DomainB:         1.0,
		FinalTime:       0.32,
		Flux:            InviscidBurgersFlux,
		UseSlopeLimiter: true,
		TVBM:            tvbM,
		InitialNodal:    initGrid,
	})
	if err != nil {
		return BurgersShockFormationReport{}, err
	}

	minAvg := math.Inf(1)
	maxAvg := math.Inf(-1)
	for _, a := range postShock.CellAverages {
		if a < minAvg {
			minAvg = a
		}
		if a > maxAvg {
			maxAvg = a
		}
	}

	valid := preL2 < 5e-4 &&
		postShock.MassDriftAbs < 1e-12 &&
		postShock.MaximumPrincipleVerified &&
		postShock.TotalVariationCellAvg <= 4.0+1e-2 &&
		postShock.LimiterTriggeredCount > 0

	return BurgersShockFormationReport{
		OrderP:                     orderP,
		NumElements:                numElements,
		BreakingTimeExact:          1.0 / (2.0 * math.Pi),
		PreShockL2Error:            preL2,
		PostShockMassDriftAbs:      postShock.MassDriftAbs,
		PostShockTotalVariation:    postShock.TotalVariationCellAvg,
		PostShockMinCellAvg:        minAvg,
		PostShockMaxCellAvg:        maxAvg,
		PostShockLimiterTriggers:   postShock.LimiterTriggeredCount,
		SmoothAndShockCaptureValid: valid,
	}, nil
}
