// Package dg implements Hesthaven-Warburton & Cockburn-Shu high-order Nodal Discontinuous
// Galerkin Finite Element Methods (DG-FEM) on Legendre-Gauss-Lobatto (LGL) nodes of arbitrary
// polynomial degree p in {1..6}, with exact orthonormal Legendre Vandermonde matrices,
// differentiation matrices Dr = Vr * V^{-1}, exact modal inverse mass M^{-1} = V * V^T
// surface LIFT operators, Rusanov / Local Lax-Friedrichs numerical fluxes, Cockburn-Shu TVB
// generalized minmod slope limiters, and Shu-Osher 3-stage SSP-RK3 time integration —
// 100% zero third-party dependencies.
package dg

import (
	"errors"
	"fmt"
	"math"
)

// FluxKind selects the hyperbolic conservation law u_t + f(u)_x = 0.
type FluxKind string

const (
	// LinearAdvectionFlux solves u_t + a * u_x = 0.
	LinearAdvectionFlux FluxKind = "advection"
	// InviscidBurgersFlux solves u_t + (0.5 * u^2)_x = 0.
	InviscidBurgersFlux FluxKind = "burgers"
)

// NodalOperators stores precomputed reference-element [-1, 1] LGL nodal DG operators of degree p.
type NodalOperators struct {
	DegreeP                      int         `json:"degree_p"`
	NodesR                       []float64   `json:"nodes_r"`
	WeightsW                     []float64   `json:"weights_w"`
	Vandermonde                  [][]float64 `json:"vandermonde"`
	InvVandermonde               [][]float64 `json:"inv_vandermonde"`
	DiffMatrix                   [][]float64 `json:"diff_matrix"`
	InvMass                      [][]float64 `json:"inv_mass"`
	Lift                         [][2]float64 `json:"lift"`
	QuadratureSumResidual        float64     `json:"quadrature_sum_residual"`
	DiffPolynomialExactResidual  float64     `json:"diff_polynomial_exact_residual"`
	OperatorsExactVerified       bool        `json:"operators_exact_verified"`
}

// Config specifies a 1D periodic high-order Nodal DG simulation on [DomainA, DomainB].
type Config struct {
	NumElements     int       `json:"num_elements"`
	DegreeP         int       `json:"degree_p"`
	DomainA         float64   `json:"domain_a"`
	DomainB         float64   `json:"domain_b"`
	FinalTime       float64   `json:"final_time"`
	CFL             float64   `json:"cfl,omitempty"`
	Flux            FluxKind  `json:"flux"`
	AdvectionSpeed  float64   `json:"advection_speed,omitempty"`
	UseSlopeLimiter bool      `json:"use_slope_limiter"`
	TVBM            float64   `json:"tvb_m,omitempty"`
	InitialNodal    [][]float64 `json:"initial_nodal,omitempty"`
}

// SimulationResult reports final nodal/cell-average states and conservation/stability certificates.
type SimulationResult struct {
	NumElements                 int          `json:"num_elements"`
	DegreeP                     int          `json:"degree_p"`
	Steps                       int          `json:"steps"`
	PhysicalX                   [][]float64  `json:"physical_x"`
	FinalU                      [][]float64  `json:"final_u"`
	CellCenters                 []float64    `json:"cell_centers"`
	CellAverages                []float64    `json:"cell_averages"`
	InitialMass                 float64      `json:"initial_mass"`
	FinalMass                   float64      `json:"final_mass"`
	MassDriftAbs                float64      `json:"mass_drift_abs"`
	L2Error                     float64      `json:"l2_error,omitempty"`
	LInfError                   float64      `json:"linf_error,omitempty"`
	TotalVariationCellAvg       float64      `json:"total_variation_cell_avg"`
	LimiterTriggeredCount       int          `json:"limiter_triggered_count"`
	ConservationVerified        bool         `json:"conservation_verified"`
	MaximumPrincipleVerified    bool         `json:"maximum_principle_verified"`
}

// ConvergenceBenchmarkReport summarizes empirical (p+1)-th order spectral-element convergence.
type ConvergenceBenchmarkReport struct {
	DegreeP                 int              `json:"degree_p"`
	CoarseResult            SimulationResult `json:"coarse_result"`
	FineResult              SimulationResult `json:"fine_result"`
	EmpiricalOrderL2        float64          `json:"empirical_order_l2"`
	HighOrderVerified       bool             `json:"high_order_verified"`
	OperatorsExactVerified  bool             `json:"operators_exact_verified"`
}

// legendrePolyAndDeriv evaluates orthonormal-unscaled P_n(x), P_n'(x), and P_n''(x) on [-1, 1].
func legendrePolyAndDeriv(n int, x float64) (pn, dpn, d2pn float64) {
	if n == 0 {
		return 1.0, 0.0, 0.0
	}
	if n == 1 {
		return x, 1.0, 0.0
	}
	p0, p1 := 1.0, x
	dp1 := 1.0
	for k := 2; k <= n; k++ {
		fk := float64(k)
		pk := ((2.0*fk-1.0)*x*p1 - (fk-1.0)*p0) / fk
		dpk := fk*p1 + x*dp1
		p0, p1, dp1 = p1, pk, dpk
	}
	if math.Abs(1.0-x*x) > 1e-13 {
		d2pn = (2.0*x*dp1 - float64(n*(n+1))*p1) / (1.0 - x*x)
	}
	return p1, dp1, d2pn
}

// BuildLGLNodesAndWeights computes the p+1 Legendre-Gauss-Lobatto nodes r_i in [-1, 1]
// and exact quadrature weights w_i via Newton-Raphson on P_p'(r) = 0.
func BuildLGLNodesAndWeights(p int) ([]float64, []float64, error) {
	if p < 1 || p > 6 {
		return nil, nil, fmt.Errorf("dg: polynomial degree p=%d out of supported range [1, 6]", p)
	}
	np := p + 1
	r := make([]float64, np)
	w := make([]float64, np)
	r[0] = -1.0
	r[p] = 1.0
	wEnd := 2.0 / float64(p*(p+1))
	w[0] = wEnd
	w[p] = wEnd

	for j := 1; j < p; j++ {
		// Symmetry-preserving Chebyshev-Lobatto initial guess
		rj := -math.Cos(math.Pi * float64(j) / float64(p))
		for iter := 0; iter < 30; iter++ {
			_, dp, d2p := legendrePolyAndDeriv(p, rj)
			if math.Abs(d2p) < 1e-15 {
				break
			}
			delta := dp / d2p
			rj -= delta
			if math.Abs(delta) < 1e-15 {
				break
			}
		}
		pn, _, _ := legendrePolyAndDeriv(p, rj)
		r[j] = rj
		w[j] = 2.0 / (float64(p*(p+1)) * pn * pn)
	}
	// Enforce exact anti-symmetry r[p-j] = -r[j]
	for j := 0; j <= p/2; j++ {
		mid := 0.5 * (r[p-j] - r[j])
		r[j] = -mid
		r[p-j] = mid
		if p%2 == 0 && j == p/2 {
			r[j] = 0.0
		}
		wAvg := 0.5 * (w[j] + w[p-j])
		w[j] = wAvg
		w[p-j] = wAvg
	}
	return r, w, nil
}

// BuildNodalOperators constructs the orthonormal Legendre Vandermonde V, exact derivative
// matrix Dr = Vr * V^{-1}, exact inverse mass M^{-1} = V * V^T, and surface LIFT operator.
func BuildNodalOperators(p int) (NodalOperators, error) {
	r, w, err := BuildLGLNodesAndWeights(p)
	if err != nil {
		return NodalOperators{}, err
	}
	np := p + 1
	V := make([][]float64, np)
	Vr := make([][]float64, np)
	for i := 0; i < np; i++ {
		V[i] = make([]float64, np)
		Vr[i] = make([]float64, np)
		for j := 0; j < np; j++ {
			norm := math.Sqrt((2.0*float64(j) + 1.0) / 2.0)
			pj, dpj, _ := legendrePolyAndDeriv(j, r[i])
			V[i][j] = norm * pj
			Vr[i][j] = norm * dpj
		}
	}

	Vinv, err := invertDenseGaussian(V)
	if err != nil {
		return NodalOperators{}, err
	}
	Dr := matMulDense(Vr, Vinv)

	// Exact modal inverse mass on [-1, 1]: M^{-1} = V * V^T
	VT := make([][]float64, np)
	for i := 0; i < np; i++ {
		VT[i] = make([]float64, np)
		for j := 0; j < np; j++ {
			VT[i][j] = V[j][i]
		}
	}
	invMass := matMulDense(V, VT)

	// Surface extraction E in R^{np x 2} has E[0][0] = 1 (left r=-1), E[p][1] = 1 (right r=+1)
	// Therefore LIFT[i][0] = invMass[i][0], LIFT[i][1] = invMass[i][p].
	lift := make([][2]float64, np)
	for i := 0; i < np; i++ {
		lift[i][0] = invMass[i][0]
		lift[i][1] = invMass[i][p]
	}

	// Verify quadrature sum == 2 and Dr(r^p) == p * r^{p-1}
	wSum := 0.0
	for _, wi := range w {
		wSum += wi
	}
	quadRes := math.Abs(wSum - 2.0)

	rpVec := make([]float64, np)
	for i := 0; i < np; i++ {
		rpVec[i] = math.Pow(r[i], float64(p))
	}
	dRp := matVecDense(Dr, rpVec)
	diffRes := 0.0
	for i := 0; i < np; i++ {
		want := float64(p) * math.Pow(r[i], float64(p-1))
		if d := math.Abs(dRp[i] - want); d > diffRes {
			diffRes = d
		}
	}

	return NodalOperators{
		DegreeP:                     p,
		NodesR:                      r,
		WeightsW:                    w,
		Vandermonde:                 V,
		InvVandermonde:              Vinv,
		DiffMatrix:                  Dr,
		InvMass:                     invMass,
		Lift:                        lift,
		QuadratureSumResidual:       quadRes,
		DiffPolynomialExactResidual: diffRes,
		OperatorsExactVerified:      quadRes <= 1e-13 && diffRes <= 1e-12,
	}, nil
}

// Simulate advances u_t + f(u)_x = 0 on 1D periodic [DomainA, DomainB] using high-order
// Nodal Discontinuous Galerkin spatial discretization and Shu-Osher SSP-RK3 time stepping.
func Simulate(cfg Config) (SimulationResult, error) {
	if cfg.NumElements < 2 {
		return SimulationResult{}, errors.New("dg: NumElements must be >= 2")
	}
	if cfg.DomainB <= cfg.DomainA {
		return SimulationResult{}, errors.New("dg: DomainB must be > DomainA")
	}
	if cfg.FinalTime < 0 {
		return SimulationResult{}, errors.New("dg: FinalTime must be >= 0")
	}
	ops, err := BuildNodalOperators(cfg.DegreeP)
	if err != nil {
		return SimulationResult{}, err
	}

	K := cfg.NumElements
	np := cfg.DegreeP + 1
	dx := (cfg.DomainB - cfg.DomainA) / float64(K)
	jac := 0.5 * dx

	physX := make([][]float64, K)
	centers := make([]float64, K)
	for k := 0; k < K; k++ {
		xL := cfg.DomainA + float64(k)*dx
		xC := xL + 0.5*dx
		centers[k] = xC
		physX[k] = make([]float64, np)
		for i := 0; i < np; i++ {
			physX[k][i] = xC + jac*ops.NodesR[i]
		}
	}

	u := make([][]float64, K)
	initMin := math.Inf(1)
	initMax := math.Inf(-1)
	for k := 0; k < K; k++ {
		u[k] = make([]float64, np)
		for i := 0; i < np; i++ {
			var val float64
			if len(cfg.InitialNodal) == K && len(cfg.InitialNodal[k]) == np {
				val = cfg.InitialNodal[k][i]
			} else {
				val = math.Sin(2.0 * math.Pi * (physX[k][i] - cfg.DomainA) / (cfg.DomainB - cfg.DomainA))
			}
			u[k][i] = val
			if val < initMin {
				initMin = val
			}
			if val > initMax {
				initMax = val
			}
		}
	}

	aSpeed := cfg.AdvectionSpeed
	if cfg.Flux == LinearAdvectionFlux && aSpeed == 0 {
		aSpeed = 1.0
	}
	fluxFn := func(v float64) float64 {
		if cfg.Flux == InviscidBurgersFlux {
			return 0.5 * v * v
		}
		return aSpeed * v
	}
	waveSpeedFn := func(v float64) float64 {
		if cfg.Flux == InviscidBurgersFlux {
			return math.Abs(v)
		}
		return math.Abs(aSpeed)
	}
	rusanovFlux := func(uMinus, uPlus float64) float64 {
		alpha := math.Max(waveSpeedFn(uMinus), waveSpeedFn(uPlus))
		return 0.5*(fluxFn(uMinus)+fluxFn(uPlus)) - 0.5*alpha*(uPlus-uMinus)
	}

	cellAvg := func(uk []float64) float64 {
		s := 0.0
		for i := 0; i < np; i++ {
			s += ops.WeightsW[i] * uk[i]
		}
		return 0.5 * s
	}
	totalMass := func(state [][]float64) float64 {
		m := 0.0
		for k := 0; k < K; k++ {
			m += dx * cellAvg(state[k])
		}
		return m
	}

	limiterTriggers := 0
	applyTVBLimiter := func(state [][]float64) {
		if !cfg.UseSlopeLimiter {
			return
		}
		avgs := make([]float64, K)
		for k := 0; k < K; k++ {
			avgs[k] = cellAvg(state[k])
		}
		for k := 0; k < K; k++ {
			km := (k - 1 + K) % K
			kp := (k + 1) % K
			uBar := avgs[k]
			tildeR := state[k][np-1] - uBar
			tildeL := uBar - state[k][0]
			dPlus := avgs[kp] - uBar
			dMinus := uBar - avgs[km]
			modR := minmodTVB(tildeR, dPlus, dMinus, cfg.TVBM, dx)
			modL := minmodTVB(tildeL, dPlus, dMinus, cfg.TVBM, dx)
			if math.Abs(modR-tildeR) > 1e-11 || math.Abs(modL-tildeL) > 1e-11 {
				limiterTriggers++
				slope := minmodPure(0.5*(modR+modL), dPlus, dMinus)
				for i := 0; i < np; i++ {
					state[k][i] = uBar + ops.NodesR[i]*slope
				}
			}
		}
	}

	// Strong-form Nodal DG RHS:
	// du^k / dt = (1 / J_k) * ( -Dr * f(u^k) + LIFT * [ f^*_{k-1/2} - f(u_0^k) ; f(u_p^k) - f^*_{k+1/2} ] )
	evalRHS := func(state [][]float64) [][]float64 {
		fStar := make([]float64, K) // fStar[k] is interface k - 1/2 between cell k-1 (right) and cell k (left)
		for k := 0; k < K; k++ {
			km := (k - 1 + K) % K
			fStar[k] = rusanovFlux(state[km][np-1], state[k][0])
		}
		rhs := make([][]float64, K)
		fLocal := make([]float64, np)
		for k := 0; k < K; k++ {
			kp := (k + 1) % K
			for i := 0; i < np; i++ {
				fLocal[i] = fluxFn(state[k][i])
			}
			fStarLeft := fStar[k]
			fStarRight := fStar[kp]
			jumpLeft := fStarLeft - fLocal[0]
			jumpRight := fLocal[np-1] - fStarRight

			rhs[k] = make([]float64, np)
			for i := 0; i < np; i++ {
				dfDr := 0.0
				for j := 0; j < np; j++ {
					dfDr += ops.DiffMatrix[i][j] * fLocal[j]
				}
				surf := ops.Lift[i][0]*jumpLeft + ops.Lift[i][1]*jumpRight
				rhs[k][i] = (-dfDr + surf) / jac
			}
		}
		return rhs
	}

	initMass := totalMass(u)
	applyTVBLimiter(u)

	cfl := cfg.CFL
	if cfl <= 0 {
		cfl = 0.2 / float64(2*cfg.DegreeP+1)
	}
	t := 0.0
	steps := 0
	for t < cfg.FinalTime-1e-14 {
		maxSpeed := 1e-6
		for k := 0; k < K; k++ {
			for i := 0; i < np; i++ {
				if ws := waveSpeedFn(u[k][i]); ws > maxSpeed {
					maxSpeed = ws
				}
			}
		}
		dt := cfl * dx / maxSpeed
		if cfg.DegreeP >= 3 && !cfg.UseSlopeLimiter {
			// Match SSP-RK3 O(dt^3) to spatial O(dx^{p+1})
			dtAcc := 0.5 * math.Pow(dx, float64(cfg.DegreeP+1)/3.0) / maxSpeed
			if dtAcc < dt {
				dt = dtAcc
			}
		}
		if t+dt > cfg.FinalTime {
			dt = cfg.FinalTime - t
		}

		// Shu-Osher 3-stage 3rd-order SSP-RK3
		k1 := evalRHS(u)
		u1 := allocGridAdd(u, u, k1, 1.0, 0.0, dt)
		applyTVBLimiter(u1)

		k2 := evalRHS(u1)
		u2 := allocGridAdd(u, u1, k2, 0.75, 0.25, 0.25*dt)
		applyTVBLimiter(u2)

		k3 := evalRHS(u2)
		u = allocGridAdd(u, u2, k3, 1.0/3.0, 2.0/3.0, (2.0/3.0)*dt)
		applyTVBLimiter(u)

		t += dt
		steps++
	}

	finMass := totalMass(u)
	avgs := make([]float64, K)
	finAvgMin := math.Inf(1)
	finAvgMax := math.Inf(-1)
	for k := 0; k < K; k++ {
		avgs[k] = cellAvg(u[k])
		if avgs[k] < finAvgMin {
			finAvgMin = avgs[k]
		}
		if avgs[k] > finAvgMax {
			finAvgMax = avgs[k]
		}
	}
	tv := 0.0
	for k := 0; k < K; k++ {
		kp := (k + 1) % K
		tv += math.Abs(avgs[kp] - avgs[k])
	}

	var l2Err, linfErr float64
	if cfg.Flux == LinearAdvectionFlux && len(cfg.InitialNodal) == 0 {
		domLen := cfg.DomainB - cfg.DomainA
		l2Sq := 0.0
		for k := 0; k < K; k++ {
			for i := 0; i < np; i++ {
				xShifted := physX[k][i] - aSpeed*cfg.FinalTime
				exact := math.Sin(2.0 * math.Pi * (xShifted - cfg.DomainA) / domLen)
				diff := math.Abs(u[k][i] - exact)
				if diff > linfErr {
					linfErr = diff
				}
				l2Sq += jac * ops.WeightsW[i] * diff * diff
			}
		}
		l2Err = math.Sqrt(l2Sq)
	}

	drift := math.Abs(finMass - initMass)
	maxPrinOK := finAvgMin >= initMin-1e-2 && finAvgMax <= initMax+1e-2

	return SimulationResult{
		NumElements:              K,
		DegreeP:                  cfg.DegreeP,
		Steps:                    steps,
		PhysicalX:                physX,
		FinalU:                   u,
		CellCenters:              centers,
		CellAverages:             avgs,
		InitialMass:              initMass,
		FinalMass:                finMass,
		MassDriftAbs:             drift,
		L2Error:                  l2Err,
		LInfError:                linfErr,
		TotalVariationCellAvg:    tv,
		LimiterTriggeredCount:    limiterTriggers,
		ConservationVerified:     drift <= 1e-12,
		MaximumPrincipleVerified: maxPrinOK,
	}, nil
}

// BuildSmoothAdvectionHighOrderDGBenchmark runs p=3 (4th-order) Nodal DG on smooth linear
// advection across K=8 and K=16 elements to verify (p+1)-th order convergence and conservation.
func BuildSmoothAdvectionHighOrderDGBenchmark() (ConvergenceBenchmarkReport, error) {
	ops, err := BuildNodalOperators(3)
	if err != nil {
		return ConvergenceBenchmarkReport{}, err
	}
	coarse, err := Simulate(Config{
		NumElements:    8,
		DegreeP:        3,
		DomainA:        0.0,
		DomainB:        1.0,
		FinalTime:      0.5,
		Flux:           LinearAdvectionFlux,
		AdvectionSpeed: 1.0,
	})
	if err != nil {
		return ConvergenceBenchmarkReport{}, err
	}
	fine, err := Simulate(Config{
		NumElements:    16,
		DegreeP:        3,
		DomainA:        0.0,
		DomainB:        1.0,
		FinalTime:      0.5,
		Flux:           LinearAdvectionFlux,
		AdvectionSpeed: 1.0,
	})
	if err != nil {
		return ConvergenceBenchmarkReport{}, err
	}
	order := math.Log2(coarse.L2Error / fine.L2Error)
	return ConvergenceBenchmarkReport{
		DegreeP:                3,
		CoarseResult:           coarse,
		FineResult:             fine,
		EmpiricalOrderL2:       order,
		HighOrderVerified:      order >= 3.7 && fine.ConservationVerified && fine.L2Error < 1e-4,
		OperatorsExactVerified: ops.OperatorsExactVerified,
	}, nil
}

// BuildBurgersShockTVBDGBenchmark runs p=2 Nodal DG with Cockburn-Shu TVB slope limiting
// on inviscid Burgers u_t + (0.5 u^2)_x = 0 past shock formation (t = 0.32 > 1/(2*pi) = 0.159).
func BuildBurgersShockTVBDGBenchmark() (SimulationResult, error) {
	K := 32
	p := 2
	ops, err := BuildNodalOperators(p)
	if err != nil {
		return SimulationResult{}, err
	}
	dx := 1.0 / float64(K)
	initU := make([][]float64, K)
	for k := 0; k < K; k++ {
		xC := (float64(k) + 0.5) * dx
		initU[k] = make([]float64, p+1)
		for i := 0; i <= p; i++ {
			x := xC + 0.5*dx*ops.NodesR[i]
			initU[k][i] = 0.5 + math.Sin(2.0*math.Pi*x)
		}
	}
	return Simulate(Config{
		NumElements:     K,
		DegreeP:         p,
		DomainA:         0.0,
		DomainB:         1.0,
		FinalTime:       0.32,
		Flux:            InviscidBurgersFlux,
		UseSlopeLimiter: true,
		TVBM:            2.0,
		InitialNodal:    initU,
	})
}

func allocGridAdd(a, b, rhs [][]float64, wa, wb, wr float64) [][]float64 {
	K := len(a)
	np := len(a[0])
	out := make([][]float64, K)
	for k := 0; k < K; k++ {
		out[k] = make([]float64, np)
		for i := 0; i < np; i++ {
			out[k][i] = wa*a[k][i] + wb*b[k][i] + wr*rhs[k][i]
		}
	}
	return out
}

func minmodPure(a, b, c float64) float64 {
	if a > 0 && b > 0 && c > 0 {
		return math.Min(a, math.Min(b, c))
	}
	if a < 0 && b < 0 && c < 0 {
		return math.Max(a, math.Max(b, c))
	}
	return 0.0
}

func minmodTVB(a, b, c, M, dx float64) float64 {
	if M > 0 && math.Abs(a) <= M*dx*dx {
		return a
	}
	return minmodPure(a, b, c)
}

func matMulDense(a, b [][]float64) [][]float64 {
	n := len(a)
	m := len(b[0])
	p := len(b)
	out := make([][]float64, n)
	for i := 0; i < n; i++ {
		out[i] = make([]float64, m)
		for k := 0; k < p; k++ {
			for j := 0; j < m; j++ {
				out[i][j] += a[i][k] * b[k][j]
			}
		}
	}
	return out
}

func matVecDense(a [][]float64, x []float64) []float64 {
	n := len(a)
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		s := 0.0
		for j := range x {
			s += a[i][j] * x[j]
		}
		out[i] = s
	}
	return out
}

func invertDenseGaussian(a [][]float64) ([][]float64, error) {
	n := len(a)
	aug := make([][]float64, n)
	for i := 0; i < n; i++ {
		aug[i] = make([]float64, 2*n)
		copy(aug[i][:n], a[i])
		aug[i][n+i] = 1.0
	}
	for col := 0; col < n; col++ {
		piv := col
		maxVal := math.Abs(aug[col][col])
		for row := col + 1; row < n; row++ {
			if v := math.Abs(aug[row][col]); v > maxVal {
				maxVal = v
				piv = row
			}
		}
		if maxVal < 1e-14 {
			return nil, errors.New("dg: singular Vandermonde matrix")
		}
		aug[col], aug[piv] = aug[piv], aug[col]
		div := aug[col][col]
		for j := col; j < 2*n; j++ {
			aug[col][j] /= div
		}
		for row := 0; row < n; row++ {
			if row == col {
				continue
			}
			f := aug[row][col]
			if f == 0 {
				continue
			}
			for j := col; j < 2*n; j++ {
				aug[row][j] -= f * aug[col][j]
			}
		}
	}
	inv := make([][]float64, n)
	for i := 0; i < n; i++ {
		inv[i] = append([]float64(nil), aug[i][n:]...)
	}
	return inv, nil
}
