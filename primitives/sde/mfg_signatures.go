package sde

import (
	"errors"
	"math"
)

var (
	// ErrInvalidMFGConfig is returned when Mean-Field Game grid, horizon, or cost parameters are invalid.
	ErrInvalidMFGConfig = errors.New("sde: invalid 1D Lasry-Lions Mean-Field Game configuration")
	// ErrInvalidSignatureInput is returned when path dimensions, lengths, or truncation levels are invalid.
	ErrInvalidSignatureInput = errors.New("sde: invalid path or rough-path signature truncation parameters")
)

// MeanFieldGame1DConfig parameterizes a 1D Lasry-Lions coupled Hamilton-Jacobi-Bellman (HJB)
// and Fokker-Planck-Kolmogorov (FPK) Mean-Field Game on [XMin, XMax] x [0, HorizonT]:
//
//   - Backward HJB:
//     -d_t u - (Sigma^2 / 2) d_{xx} u + (1 / (2*Kappa)) |d_x u|^2 = StateCostWeight*(x - TargetX)^2 + CrowdAversion*m(t,x),
//     u(T, x) = TerminalCostWeight * (x - TargetX)^2,   alpha*(t, x) = -(1/Kappa) d_x u(t, x).
//   - Forward FPK:
//     d_t m - (Sigma^2 / 2) d_{xx} m + d_x(alpha* m) = 0,   m(0, x) = m_0(x).
type MeanFieldGame1DConfig struct {
	XMin               float64                 `json:"x_min"`
	XMax               float64                 `json:"x_max"`
	Nx                 int                     `json:"nx"`
	HorizonT           float64                 `json:"horizon_t"`
	Nt                 int                     `json:"nt"`
	Sigma              float64                 `json:"sigma"`
	Kappa              float64                 `json:"kappa"`
	StateCostWeight    float64                 `json:"state_cost_weight"`
	TerminalCostWeight float64                 `json:"terminal_cost_weight"`
	TargetX            float64                 `json:"target_x"`
	CrowdAversion      float64                 `json:"crowd_aversion"`
	PeriodicBC         bool                    `json:"periodic_bc"` // false = zero-flux Neumann BC, true = periodic BC
	Damping            float64                 `json:"damping"`     // Mann fixed-point damping in (0, 1], default 0.45
	Tolerance          float64                 `json:"tolerance"`   // L1 fixed-point stopping tolerance, default 1e-7
	MaxIterations      int                     `json:"max_iterations"`
	InitialDensity     func(x float64) float64 `json:"-"`
}

// MeanFieldGameResult reports the equilibrium density, value function, optimal feedback control,
// conservation/positivity diagnostics, and Nash single-agent best-response verification.
type MeanFieldGameResult struct {
	GridX                                []float64   `json:"grid_x"`
	GridT                                []float64   `json:"grid_t"`
	DensityGrid                          [][]float64 `json:"density_grid"`         // [Nt+1][Nx]
	ValueGrid                            [][]float64 `json:"value_grid"`           // [Nt+1][Nx]
	OptimalControlGrid                   [][]float64 `json:"optimal_control_grid"` // [Nt][Nx] net drift alpha* = alpha^+ - alpha^-
	Iterations                           int         `json:"iterations"`
	Converged                            bool        `json:"converged"`
	MassConservationMaxErr               float64     `json:"mass_conservation_max_err"`
	MinDensity                           float64     `json:"min_density"`
	FinalFixedPointResidualL1            float64     `json:"final_fixed_point_residual_l1"`
	PeakDensityAllTime                   float64     `json:"peak_density_all_time"`
	PeakTerminalCongestion               float64     `json:"peak_terminal_congestion"`
	EquilibriumSingleAgentCost           float64     `json:"equilibrium_single_agent_cost"`
	MinPerturbedCostGap                  float64     `json:"min_perturbed_cost_gap"`
	NashSingleAgentDeviationSuboptimalOK bool        `json:"nash_single_agent_deviation_suboptimal_ok"`
}

// SolveMeanFieldGame1D solves the coupled 1D Lasry-Lions HJB-FPK PDE system via Achdou & Capuzzo-Dolcetta's
// (2010) C^1-smooth Godunov upwind Hamiltonian and conservative M-matrix finite-volume discretization in
// exact discrete adjoint duality, coupled via damped fixed-point iteration.
func SolveMeanFieldGame1D(cfg MeanFieldGame1DConfig) (MeanFieldGameResult, error) {
	if cfg.XMax <= cfg.XMin || cfg.Nx < 8 || cfg.HorizonT <= 0 || cfg.Nt < 4 ||
		cfg.Sigma <= 0 || cfg.Kappa <= 0 || cfg.StateCostWeight < 0 ||
		cfg.TerminalCostWeight < 0 || cfg.CrowdAversion < 0 {
		return MeanFieldGameResult{}, ErrInvalidMFGConfig
	}

	nx := cfg.Nx
	nt := cfg.Nt
	dx := (cfg.XMax - cfg.XMin) / float64(nx)
	dt := cfg.HorizonT / float64(nt)

	eta := cfg.Damping
	if eta <= 0 || eta > 1.0 {
		eta = 0.45
	}
	tol := cfg.Tolerance
	if tol <= 0 {
		tol = 1e-7
	}
	maxIter := cfg.MaxIterations
	if maxIter <= 0 {
		maxIter = 250
	}

	gridX := make([]float64, nx)
	for i := 0; i < nx; i++ {
		gridX[i] = cfg.XMin + (float64(i)+0.5)*dx
	}
	gridT := make([]float64, nt+1)
	for n := 0; n <= nt; n++ {
		gridT[n] = float64(n) * dt
	}

	// Build normalized initial probability density m^0 >= 0 with sum_i m^0_i * dx == 1
	m0 := make([]float64, nx)
	initFn := cfg.InitialDensity
	if initFn == nil {
		center := cfg.XMin + 0.30*(cfg.XMax-cfg.XMin)
		width := 0.10 * (cfg.XMax - cfg.XMin)
		initFn = func(x float64) float64 {
			z := (x - center) / width
			return math.Exp(-0.5 * z * z)
		}
	}
	var mass0 float64
	for i, x := range gridX {
		val := initFn(x)
		if val < 0 || math.IsNaN(val) || math.IsInf(val, 0) {
			return MeanFieldGameResult{}, ErrInvalidMFGConfig
		}
		m0[i] = val
		mass0 += val * dx
	}
	if mass0 <= 0 {
		return MeanFieldGameResult{}, ErrInvalidMFGConfig
	}
	for i := range m0 {
		m0[i] /= mass0
	}

	mCur := make([][]float64, nt+1)
	for n := 0; n <= nt; n++ {
		mCur[n] = make([]float64, nx)
		copy(mCur[n], m0)
	}

	ws := newMFGWorkspace(nx, nt)
	prevRes := math.Inf(1)
	converged := false
	itersUsed := 0

	for iter := 1; iter <= maxIter; iter++ {
		itersUsed = iter
		solveBackwardHJB1DAchdou(cfg, gridX, dx, dt, mCur, ws)
		mNextFPK := solveForwardFPK1DAchdou(cfg, dx, dt, m0, ws.aPlus, ws.aMinus, ws)

		resL1 := maxSpaceTimeL1Diff(mNextFPK, mCur, dx)
		if resL1 <= tol {
			mCur = mNextFPK
			converged = true
			break
		}
		if iter > 1 && resL1 > 1.02*prevRes && eta > 0.05 {
			eta *= 0.65
		}
		prevRes = resL1

		for n := 1; n <= nt; n++ {
			for i := 0; i < nx; i++ {
				mCur[n][i] = (1.0-eta)*mCur[n][i] + eta*mNextFPK[n][i]
			}
		}
	}

	// Polish final HJB policy and conservative FPK density so mStar has exact mass conservation (< 1e-14)
	// and (uStar, aPlusStar, aMinusStar) is the exact Bellman best response to mStar.
	solveBackwardHJB1DAchdou(cfg, gridX, dx, dt, mCur, ws)
	mStar := solveForwardFPK1DAchdou(cfg, dx, dt, m0, ws.aPlus, ws.aMinus, ws)
	solveBackwardHJB1DAchdou(cfg, gridX, dx, dt, mStar, ws)
	mRe := solveForwardFPK1DAchdou(cfg, dx, dt, m0, ws.aPlus, ws.aMinus, ws)
	finalRes := maxSpaceTimeL1Diff(mRe, mStar, dx)

	uStar := make([][]float64, nt+1)
	for n := 0; n <= nt; n++ {
		uStar[n] = make([]float64, nx)
		copy(uStar[n], ws.u[n])
	}
	alphaStar := make([][]float64, nt)
	aPlusStar := make([][]float64, nt)
	aMinusStar := make([][]float64, nt)
	for n := 0; n < nt; n++ {
		alphaStar[n] = make([]float64, nx)
		aPlusStar[n] = make([]float64, nx)
		aMinusStar[n] = make([]float64, nx)
		copy(aPlusStar[n], ws.aPlus[n])
		copy(aMinusStar[n], ws.aMinus[n])
		for i := 0; i < nx; i++ {
			alphaStar[n][i] = ws.aPlus[n][i] - ws.aMinus[n][i]
		}
	}

	var maxMassErr float64
	minDens := math.Inf(1)
	var peakAll, peakTerm float64
	for n := 0; n <= nt; n++ {
		var mass float64
		for i := 0; i < nx; i++ {
			d := mStar[n][i]
			mass += d * dx
			if d < minDens {
				minDens = d
			}
			if d > peakAll {
				peakAll = d
			}
			if n == nt && d > peakTerm {
				peakTerm = d
			}
		}
		if errAbs := math.Abs(mass - 1.0); errAbs > maxMassErr {
			maxMassErr = errAbs
		}
	}

	// Best-Response Nash Equilibrium Verification: unilateral single-agent deviations against fixed mStar
	eqCost := evaluateAchdouCost(cfg, gridX, dx, dt, m0, mStar, aPlusStar, aMinusStar, ws)
	minGap := verifyNashDeviationsAchdou(cfg, gridX, dx, dt, m0, mStar, aPlusStar, aMinusStar, eqCost, ws)

	return MeanFieldGameResult{
		GridX:                                gridX,
		GridT:                                gridT,
		DensityGrid:                          mStar,
		ValueGrid:                            uStar,
		OptimalControlGrid:                   alphaStar,
		Iterations:                           itersUsed,
		Converged:                            converged || finalRes <= tol,
		MassConservationMaxErr:               maxMassErr,
		MinDensity:                           minDens,
		FinalFixedPointResidualL1:            finalRes,
		PeakDensityAllTime:                   peakAll,
		PeakTerminalCongestion:               peakTerm,
		EquilibriumSingleAgentCost:           eqCost,
		MinPerturbedCostGap:                  minGap,
		NashSingleAgentDeviationSuboptimalOK: minGap > 0,
	}, nil
}

// EvaluateSingleAgentCostMFG1D evaluates the expected single-agent objective J(candidateControl; m*)
// for any scalar feedback drift field candidateControl[n][i] against the fixed equilibrium crowd density m*.
func EvaluateSingleAgentCostMFG1D(
	cfg MeanFieldGame1DConfig,
	res MeanFieldGameResult,
	candidateControl [][]float64,
) (float64, error) {
	if len(res.DensityGrid) != cfg.Nt+1 || len(candidateControl) != cfg.Nt || len(res.GridX) != cfg.Nx {
		return 0, ErrInvalidMFGConfig
	}
	aP := make([][]float64, cfg.Nt)
	aM := make([][]float64, cfg.Nt)
	for n := 0; n < cfg.Nt; n++ {
		if len(candidateControl[n]) != cfg.Nx {
			return 0, ErrInvalidMFGConfig
		}
		aP[n] = make([]float64, cfg.Nx)
		aM[n] = make([]float64, cfg.Nx)
		for i, c := range candidateControl[n] {
			if c >= 0 {
				aP[n][i] = c
			} else {
				aM[n][i] = -c
			}
		}
	}
	dx := (cfg.XMax - cfg.XMin) / float64(cfg.Nx)
	dt := cfg.HorizonT / float64(cfg.Nt)
	ws := newMFGWorkspace(cfg.Nx, cfg.Nt)
	return evaluateAchdouCost(cfg, res.GridX, dx, dt, res.DensityGrid[0], res.DensityGrid, aP, aM, ws), nil
}

type mfgWorkspace struct {
	u      [][]float64
	aPlus  [][]float64
	aMinus [][]float64
	sub    []float64
	diag   []float64
	sup    []float64
	rhs    []float64
	cPrime []float64
	dPrime []float64
	apCur  []float64
	amCur  []float64
	apNext []float64
	amNext []float64
	qL     []float64
	qR     []float64
}

func newMFGWorkspace(nx, nt int) *mfgWorkspace {
	u := make([][]float64, nt+1)
	for n := 0; n <= nt; n++ {
		u[n] = make([]float64, nx)
	}
	aPlus := make([][]float64, nt)
	aMinus := make([][]float64, nt)
	for n := 0; n < nt; n++ {
		aPlus[n] = make([]float64, nx)
		aMinus[n] = make([]float64, nx)
	}
	return &mfgWorkspace{
		u:      u,
		aPlus:  aPlus,
		aMinus: aMinus,
		sub:    make([]float64, nx),
		diag:   make([]float64, nx),
		sup:    make([]float64, nx),
		rhs:    make([]float64, nx),
		cPrime: make([]float64, nx),
		dPrime: make([]float64, nx),
		apCur:  make([]float64, nx),
		amCur:  make([]float64, nx),
		apNext: make([]float64, nx),
		amNext: make([]float64, nx),
		qL:     make([]float64, nx),
		qR:     make([]float64, nx),
	}
}

func achdouOptimalBranches1D(cfg MeanFieldGame1DConfig, u []float64, dx float64, dstPlus, dstMinus []float64) {
	nx := cfg.Nx
	invK := 1.0 / cfg.Kappa
	for i := 0; i < nx; i++ {
		var pPlus, pMinus float64
		if cfg.PeriodicBC {
			iR := (i + 1) % nx
			iL := (i - 1 + nx) % nx
			pPlus = (u[iR] - u[i]) / dx
			pMinus = (u[i] - u[iL]) / dx
		} else {
			if i < nx-1 {
				pPlus = (u[i+1] - u[i]) / dx
			}
			if i > 0 {
				pMinus = (u[i] - u[i-1]) / dx
			}
		}
		dstPlus[i] = math.Max(0, -pPlus) * invK
		dstMinus[i] = math.Max(0, pMinus) * invK
	}
}

func achdouJumpRates1D(cfg MeanFieldGame1DConfig, i int, aP, aM, dx, nu float64) (qL, qR float64) {
	if cfg.PeriodicBC {
		return nu + aM/dx, nu + aP/dx
	}
	if i < cfg.Nx-1 {
		qR = nu + aP/dx
	}
	if i > 0 {
		qL = nu + aM/dx
	}
	return qL, qR
}

func solveBackwardHJB1DAchdou(cfg MeanFieldGame1DConfig, gridX []float64, dx, dt float64, m [][]float64, ws *mfgWorkspace) {
	nx, nt := cfg.Nx, cfg.Nt
	nu := 0.5 * cfg.Sigma * cfg.Sigma / (dx * dx)

	for i, x := range gridX {
		d := x - cfg.TargetX
		ws.u[nt][i] = cfg.TerminalCostWeight * d * d
	}

	for n := nt - 1; n >= 0; n-- {
		achdouOptimalBranches1D(cfg, ws.u[n+1], dx, ws.apCur, ws.amCur)
		for pi := 0; pi < 12; pi++ {
			for i := 0; i < nx; i++ {
				qL, qR := achdouJumpRates1D(cfg, i, ws.apCur[i], ws.amCur[i], dx, nu)
				ws.sub[i] = -dt * qL
				ws.diag[i] = 1.0 + dt*(qL+qR)
				ws.sup[i] = -dt * qR
				dxT := gridX[i] - cfg.TargetX
				effort := 0.5 * cfg.Kappa * (ws.apCur[i]*ws.apCur[i] + ws.amCur[i]*ws.amCur[i])
				runCost := effort + cfg.StateCostWeight*dxT*dxT + cfg.CrowdAversion*m[n+1][i]
				ws.rhs[i] = ws.u[n+1][i] + dt*runCost
			}
			if cfg.PeriodicBC {
				solveCyclicTridiagonalInto(ws.sub, ws.diag, ws.sup, ws.rhs, ws.u[n])
			} else {
				solveThomasInto(ws.sub, ws.diag, ws.sup, ws.rhs, ws.cPrime, ws.dPrime, ws.u[n])
			}
			achdouOptimalBranches1D(cfg, ws.u[n], dx, ws.apNext, ws.amNext)
			var maxDiff float64
			for i := 0; i < nx; i++ {
				if d := math.Abs(ws.apNext[i] - ws.apCur[i]); d > maxDiff {
					maxDiff = d
				}
				if d := math.Abs(ws.amNext[i] - ws.amCur[i]); d > maxDiff {
					maxDiff = d
				}
				ws.apCur[i] = ws.apNext[i]
				ws.amCur[i] = ws.amNext[i]
			}
			if maxDiff <= 1e-13 {
				break
			}
		}
		copy(ws.aPlus[n], ws.apCur)
		copy(ws.aMinus[n], ws.amCur)
	}
}

func solveForwardFPK1DAchdou(cfg MeanFieldGame1DConfig, dx, dt float64, m0 []float64, aPlus, aMinus [][]float64, ws *mfgWorkspace) [][]float64 {
	nx, nt := cfg.Nx, cfg.Nt
	nu := 0.5 * cfg.Sigma * cfg.Sigma / (dx * dx)

	m := make([][]float64, nt+1)
	m[0] = make([]float64, nx)
	copy(m[0], m0)

	for n := 0; n < nt; n++ {
		for i := 0; i < nx; i++ {
			ws.qL[i], ws.qR[i] = achdouJumpRates1D(cfg, i, aPlus[n][i], aMinus[n][i], dx, nu)
		}
		for i := 0; i < nx; i++ {
			ws.diag[i] = 1.0 + dt*(ws.qL[i]+ws.qR[i])
			if cfg.PeriodicBC {
				iL := (i - 1 + nx) % nx
				iR := (i + 1) % nx
				ws.sub[i] = -dt * ws.qR[iL]
				ws.sup[i] = -dt * ws.qL[iR]
			} else {
				if i > 0 {
					ws.sub[i] = -dt * ws.qR[i-1]
				} else {
					ws.sub[i] = 0
				}
				if i < nx-1 {
					ws.sup[i] = -dt * ws.qL[i+1]
				} else {
					ws.sup[i] = 0
				}
			}
		}
		m[n+1] = make([]float64, nx)
		if cfg.PeriodicBC {
			solveCyclicTridiagonalInto(ws.sub, ws.diag, ws.sup, m[n], m[n+1])
		} else {
			solveThomasInto(ws.sub, ws.diag, ws.sup, m[n], ws.cPrime, ws.dPrime, m[n+1])
		}
	}
	return m
}

func evaluateAchdouCost(
	cfg MeanFieldGame1DConfig,
	gridX []float64,
	dx, dt float64,
	m0 []float64,
	mCrowd [][]float64,
	aPlus, aMinus [][]float64,
	ws *mfgWorkspace,
) float64 {
	rho := solveForwardFPK1DAchdou(cfg, dx, dt, m0, aPlus, aMinus, ws)
	var total float64
	for n := 0; n < cfg.Nt; n++ {
		for i := 0; i < cfg.Nx; i++ {
			dxT := gridX[i] - cfg.TargetX
			effort := 0.5 * cfg.Kappa * (aPlus[n][i]*aPlus[n][i] + aMinus[n][i]*aMinus[n][i])
			ell := effort + cfg.StateCostWeight*dxT*dxT + cfg.CrowdAversion*mCrowd[n+1][i]
			total += dt * rho[n+1][i] * dx * ell
		}
	}
	for i := 0; i < cfg.Nx; i++ {
		dxT := gridX[i] - cfg.TargetX
		total += rho[cfg.Nt][i] * dx * (cfg.TerminalCostWeight * dxT * dxT)
	}
	return total
}

func verifyNashDeviationsAchdou(
	cfg MeanFieldGame1DConfig,
	gridX []float64,
	dx, dt float64,
	m0 []float64,
	mStar [][]float64,
	aPlusStar, aMinusStar [][]float64,
	eqCost float64,
	ws *mfgWorkspace,
) float64 {
	nx, nt := cfg.Nx, cfg.Nt
	candP := make([][]float64, nt)
	candM := make([][]float64, nt)
	for n := 0; n < nt; n++ {
		candP[n] = make([]float64, nx)
		candM[n] = make([]float64, nx)
	}

	minGap := math.Inf(1)
	testPert := func(fill func(n, i int) (p, m float64)) {
		var maxDiff float64
		for n := 0; n < nt; n++ {
			for i := 0; i < nx; i++ {
				p, m := fill(n, i)
				candP[n][i] = math.Max(0, p)
				candM[n][i] = math.Max(0, m)
				if d := math.Abs(candP[n][i] - aPlusStar[n][i]); d > maxDiff {
					maxDiff = d
				}
				if d := math.Abs(candM[n][i] - aMinusStar[n][i]); d > maxDiff {
					maxDiff = d
				}
			}
		}
		if maxDiff < 1e-9 {
			return
		}
		c := evaluateAchdouCost(cfg, gridX, dx, dt, m0, mStar, candP, candM, ws)
		if gap := c - eqCost; gap < minGap {
			minGap = gap
		}
	}

	testPert(func(n, i int) (float64, float64) { return aPlusStar[n][i] + 0.15, aMinusStar[n][i] })
	testPert(func(n, i int) (float64, float64) { return aPlusStar[n][i], aMinusStar[n][i] + 0.15 })
	testPert(func(n, i int) (float64, float64) { return 0.75 * aPlusStar[n][i], 0.75 * aMinusStar[n][i] })
	testPert(func(n, i int) (float64, float64) { return 1.25 * aPlusStar[n][i], 1.25 * aMinusStar[n][i] })
	testPert(func(n, i int) (float64, float64) {
		net := (aPlusStar[n][i] - aMinusStar[n][i]) + 0.20*math.Sin(2.0*math.Pi*float64(i)/float64(nx))*math.Cos(math.Pi*float64(n)/float64(nt))
		if net >= 0 {
			return net, 0
		}
		return 0, -net
	})
	testPert(func(n, i int) (float64, float64) { return 0, 0 })

	return minGap
}

func maxSpaceTimeL1Diff(a, b [][]float64, dx float64) float64 {
	var maxL1 float64
	for n := range a {
		var l1 float64
		for i := range a[n] {
			l1 += math.Abs(a[n][i]-b[n][i]) * dx
		}
		if l1 > maxL1 {
			maxL1 = l1
		}
	}
	return maxL1
}

func solveThomasInto(sub, diag, sup, rhs, cPrime, dPrime, dst []float64) {
	n := len(diag)
	cPrime[0] = sup[0] / diag[0]
	dPrime[0] = rhs[0] / diag[0]
	for i := 1; i < n; i++ {
		denom := diag[i] - sub[i]*cPrime[i-1]
		if i < n-1 {
			cPrime[i] = sup[i] / denom
		}
		dPrime[i] = (rhs[i] - sub[i]*dPrime[i-1]) / denom
	}
	dst[n-1] = dPrime[n-1]
	for i := n - 2; i >= 0; i-- {
		dst[i] = dPrime[i] - cPrime[i]*dst[i+1]
	}
}

func solveCyclicTridiagonalInto(sub, diag, sup, rhs, dst []float64) {
	n := len(diag)
	gamma := -diag[0]
	bMod := make([]float64, n)
	copy(bMod, diag)
	bMod[0] = diag[0] - gamma
	bMod[n-1] = diag[n-1] - (sub[0]*sup[n-1])/gamma

	subMod := make([]float64, n)
	copy(subMod, sub)
	subMod[0] = 0
	supMod := make([]float64, n)
	copy(supMod, sup)
	supMod[n-1] = 0

	cp := make([]float64, n)
	dp := make([]float64, n)
	y := make([]float64, n)
	solveThomasInto(subMod, bMod, supMod, rhs, cp, dp, y)

	u := make([]float64, n)
	u[0] = gamma
	u[n-1] = sup[n-1]
	z := make([]float64, n)
	solveThomasInto(subMod, bMod, supMod, u, cp, dp, z)

	vx := y[0] + (sub[0]/gamma)*y[n-1]
	vz := 1.0 + z[0] + (sub[0]/gamma)*z[n-1]
	factor := vx / vz

	for i := 0; i < n; i++ {
		dst[i] = y[i] - factor*z[i]
	}
}

// ============================================================================
// Lyons-Chen Truncated Rough-Path Signatures in T^{<=M}(R^d)
// ============================================================================

// PathSignature stores the truncated iterated-integral signature S^{<=M}(X) in T^{<=M}(R^d)
// of a continuous piecewise-linear path X : [0, T] -> R^d, along with its skew-symmetric
// Level-2 Levy stochastic area matrix.
type PathSignature struct {
	Dim       int         `json:"dim"`
	MaxLevel  int         `json:"max_level"`
	NumPoints int         `json:"num_points"`
	Levels    [][]float64 `json:"levels"`    // Levels[k] has length Dim^k (Levels[0] = [1.0])
	LevyArea  [][]float64 `json:"levy_area"` // d x d matrix: 0.5 * (S^{(2)}(i,j) - S^{(2)}(j,i))
}

// Coord looks up the iterated integral coordinate S^{(k)}(i_1, ..., i_k) for 0-based indices i_m in [0, Dim-1].
// Passing zero indices returns the scalar level-0 unit 1.0.
func (s PathSignature) Coord(multiIndex ...int) float64 {
	k := len(multiIndex)
	if k == 0 {
		if len(s.Levels) == 0 || len(s.Levels[0]) == 0 {
			return 0
		}
		return s.Levels[0][0]
	}
	if k > s.MaxLevel || k >= len(s.Levels) {
		return math.NaN()
	}
	idx := 0
	for _, c := range multiIndex {
		if c < 0 || c >= s.Dim {
			return math.NaN()
		}
		idx = idx*s.Dim + c
	}
	return s.Levels[k][idx]
}

// ComputePathSignature computes the exact truncated signature S^{<=maxLevel}(X) in T^{<=maxLevel}(R^d)
// for a piecewise-linear path X interpolated through path[0], ..., path[N-1] via Chen's group homomorphism
// S(X_{0,t_{n+1}}) = S(X_{0,t_n}) (x)_{<=M} exp_{(x)}(Delta X_n).
func ComputePathSignature(path [][]float64, maxLevel int) (PathSignature, error) {
	if len(path) < 1 || maxLevel < 1 || maxLevel > 10 {
		return PathSignature{}, ErrInvalidSignatureInput
	}
	d := len(path[0])
	if d < 1 {
		return PathSignature{}, ErrInvalidSignatureInput
	}
	for _, pt := range path {
		if len(pt) != d {
			return PathSignature{}, ErrInvalidSignatureInput
		}
		for _, v := range pt {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return PathSignature{}, ErrInvalidSignatureInput
			}
		}
	}

	levelSizes := make([]int, maxLevel+1)
	levelSizes[0] = 1
	for k := 1; k <= maxLevel; k++ {
		if levelSizes[k-1] > 500000/d {
			return PathSignature{}, ErrInvalidSignatureInput
		}
		levelSizes[k] = levelSizes[k-1] * d
	}

	levels := make([][]float64, maxLevel+1)
	for k := 0; k <= maxLevel; k++ {
		levels[k] = make([]float64, levelSizes[k])
	}
	levels[0][0] = 1.0

	expSeg := make([][]float64, maxLevel+1)
	for k := 1; k <= maxLevel; k++ {
		expSeg[k] = make([]float64, levelSizes[k])
	}
	dx := make([]float64, d)

	levy := make([][]float64, d)
	for i := 0; i < d; i++ {
		levy[i] = make([]float64, d)
	}
	runDisp := make([]float64, d)

	for step := 0; step < len(path)-1; step++ {
		p0, p1 := path[step], path[step+1]
		nonZero := false
		for j := 0; j < d; j++ {
			dx[j] = p1[j] - p0[j]
			if dx[j] != 0 {
				nonZero = true
			}
		}
		if !nonZero {
			continue
		}

		if maxLevel == 1 {
			for i := 0; i < d; i++ {
				for j := 0; j < d; j++ {
					levy[i][j] += 0.5 * (runDisp[i]*dx[j] - runDisp[j]*dx[i])
				}
			}
			for j := 0; j < d; j++ {
				runDisp[j] += dx[j]
			}
		}

		copy(expSeg[1], dx)
		for k := 2; k <= maxLevel; k++ {
			invK := 1.0 / float64(k)
			prev := expSeg[k-1]
			cur := expSeg[k]
			for p := 0; p < len(prev); p++ {
				base := p * d
				vp := prev[p] * invK
				for j := 0; j < d; j++ {
					cur[base+j] = vp * dx[j]
				}
			}
		}

		for m := maxLevel; m >= 1; m-- {
			dst := levels[m]
			em := expSeg[m]
			for idx := range dst {
				dst[idx] += em[idx]
			}
			for p := 1; p < m; p++ {
				q := m - p
				sp := levels[p]
				eq := expSeg[q]
				lenQ := levelSizes[q]
				for ia, va := range sp {
					if va == 0 {
						continue
					}
					offset := ia * lenQ
					for ib, vb := range eq {
						dst[offset+ib] += va * vb
					}
				}
			}
		}
	}

	if maxLevel >= 2 {
		for i := 0; i < d; i++ {
			for j := 0; j < d; j++ {
				levy[i][j] = 0.5 * (levels[2][i*d+j] - levels[2][j*d+i])
			}
		}
	}

	return PathSignature{
		Dim:       d,
		MaxLevel:  maxLevel,
		NumPoints: len(path),
		Levels:    levels,
		LevyArea:  levy,
	}, nil
}

// TensorMultiplySignatures computes the truncated tensor product A (x)_{<=M} B in T^{<=M}(R^d).
func TensorMultiplySignatures(a, b PathSignature) (PathSignature, error) {
	if a.Dim < 1 || a.Dim != b.Dim || a.MaxLevel < 1 || a.MaxLevel != b.MaxLevel {
		return PathSignature{}, ErrInvalidSignatureInput
	}
	d := a.Dim
	mMax := a.MaxLevel
	levels := make([][]float64, mMax+1)
	for m := 0; m <= mMax; m++ {
		levels[m] = make([]float64, len(a.Levels[m]))
		for p := 0; p <= m; p++ {
			q := m - p
			ap := a.Levels[p]
			bq := b.Levels[q]
			lenQ := len(bq)
			for ia, va := range ap {
				offset := ia * lenQ
				for ib, vb := range bq {
					levels[m][offset+ib] += va * vb
				}
			}
		}
	}
	levy := make([][]float64, d)
	for i := 0; i < d; i++ {
		levy[i] = make([]float64, d)
		if mMax >= 2 {
			for j := 0; j < d; j++ {
				levy[i][j] = 0.5 * (levels[2][i*d+j] - levels[2][j*d+i])
			}
		}
	}
	return PathSignature{
		Dim:       d,
		MaxLevel:  mMax,
		NumPoints: a.NumPoints + b.NumPoints - 1,
		Levels:    levels,
		LevyArea:  levy,
	}, nil
}

// ConcatenatePaths concatenates pathA and pathB into X * Y when pathA's terminal point matches
// pathB's initial point within 1e-11.
func ConcatenatePaths(pathA, pathB [][]float64) ([][]float64, error) {
	if len(pathA) < 1 || len(pathB) < 1 || len(pathA[0]) < 1 || len(pathA[0]) != len(pathB[0]) {
		return nil, ErrInvalidSignatureInput
	}
	d := len(pathA[0])
	endA := pathA[len(pathA)-1]
	startB := pathB[0]
	for j := 0; j < d; j++ {
		if math.Abs(endA[j]-startB[j]) > 1e-11 {
			return nil, ErrInvalidSignatureInput
		}
	}
	out := make([][]float64, 0, len(pathA)+len(pathB)-1)
	for _, pt := range pathA {
		cp := make([]float64, d)
		copy(cp, pt)
		out = append(out, cp)
	}
	for idx := 1; idx < len(pathB); idx++ {
		cp := make([]float64, d)
		copy(cp, pathB[idx])
		out = append(out, cp)
	}
	return out, nil
}

// ReversePath returns the time-reversed path X_rev(t) = X(T - t).
func ReversePath(path [][]float64) [][]float64 {
	n := len(path)
	out := make([][]float64, n)
	for i := 0; i < n; i++ {
		cp := make([]float64, len(path[n-1-i]))
		copy(cp, path[n-1-i])
		out[i] = cp
	}
	return out
}

// VerifyChenIdentity verifies Chen's multiplicative rough-path identity
// ||S^{<=M}(X * Y) - S^{<=M}(X) (x)_{<=M} S^{<=M}(Y)||_inf < 1e-13.
func VerifyChenIdentity(pathA, pathB [][]float64, maxLevel int) (maxAbsErr float64, ok bool, err error) {
	cat, err := ConcatenatePaths(pathA, pathB)
	if err != nil {
		return 0, false, err
	}
	sigCat, err := ComputePathSignature(cat, maxLevel)
	if err != nil {
		return 0, false, err
	}
	sigA, err := ComputePathSignature(pathA, maxLevel)
	if err != nil {
		return 0, false, err
	}
	sigB, err := ComputePathSignature(pathB, maxLevel)
	if err != nil {
		return 0, false, err
	}
	sigProd, err := TensorMultiplySignatures(sigA, sigB)
	if err != nil {
		return 0, false, err
	}
	maxErr := maxSignatureDiff(sigCat, sigProd)
	return maxErr, maxErr < 1e-13, nil
}

// VerifyTimeReparameterizationInvariance subdivides each segment of path at non-uniform knots
// (s = 0.23, 0.71) and verifies ||S^{<=M}(X_reparam) - S^{<=M}(X)||_inf < 1e-13.
func VerifyTimeReparameterizationInvariance(path [][]float64, maxLevel int) (maxAbsErr float64, ok bool, err error) {
	sigOrig, err := ComputePathSignature(path, maxLevel)
	if err != nil {
		return 0, false, err
	}
	if len(path) <= 1 {
		return 0, true, nil
	}
	d := len(path[0])
	reparam := make([][]float64, 0, 3*(len(path)-1)+1)
	knots := [2]float64{0.23, 0.71}
	for i := 0; i < len(path)-1; i++ {
		p0, p1 := path[i], path[i+1]
		c0 := make([]float64, d)
		copy(c0, p0)
		reparam = append(reparam, c0)
		for _, lam := range knots {
			mid := make([]float64, d)
			for j := 0; j < d; j++ {
				mid[j] = (1.0-lam)*p0[j] + lam*p1[j]
			}
			reparam = append(reparam, mid)
		}
	}
	last := make([]float64, d)
	copy(last, path[len(path)-1])
	reparam = append(reparam, last)

	sigRep, err := ComputePathSignature(reparam, maxLevel)
	if err != nil {
		return 0, false, err
	}
	maxErr := maxSignatureDiff(sigOrig, sigRep)
	return maxErr, maxErr < 1e-13, nil
}

// VerifyTreeLikeReversalCancellation concatenates X * Reverse(X) and verifies Hambly-Lyons
// tree-like group-inverse cancellation ||S^{<=M}(X * X_rev) - (1, 0, ..., 0)||_inf < 1e-13.
func VerifyTreeLikeReversalCancellation(path [][]float64, maxLevel int) (maxAbsErr float64, ok bool, err error) {
	rev := ReversePath(path)
	loop, err := ConcatenatePaths(path, rev)
	if err != nil {
		return 0, false, err
	}
	sigLoop, err := ComputePathSignature(loop, maxLevel)
	if err != nil {
		return 0, false, err
	}
	maxErr := math.Abs(sigLoop.Levels[0][0] - 1.0)
	for k := 1; k <= maxLevel; k++ {
		for _, v := range sigLoop.Levels[k] {
			if a := math.Abs(v); a > maxErr {
				maxErr = a
			}
		}
	}
	return maxErr, maxErr < 1e-13, nil
}

// ShuffleMultiIndices enumerates all (|I|+|J| choose |I|) riffle shuffles W in I |_| J
// preserving the internal ordering of both wordI and wordJ (with multiplicity).
func ShuffleMultiIndices(wordI, wordJ []int) [][]int {
	if len(wordI) == 0 {
		cp := append([]int(nil), wordJ...)
		return [][]int{cp}
	}
	if len(wordJ) == 0 {
		cp := append([]int(nil), wordI...)
		return [][]int{cp}
	}
	var out [][]int
	cur := make([]int, len(wordI)+len(wordJ))
	var rec func(pos, i, j int)
	rec = func(pos, i, j int) {
		if i == len(wordI) && j == len(wordJ) {
			w := make([]int, len(cur))
			copy(w, cur)
			out = append(out, w)
			return
		}
		if i < len(wordI) {
			cur[pos] = wordI[i]
			rec(pos+1, i+1, j)
		}
		if j < len(wordJ) {
			cur[pos] = wordJ[j]
			rec(pos+1, i, j+1)
		}
	}
	rec(0, 0, 0)
	return out
}

// VerifyShuffleIdentity checks Ree's shuffle product theorem for a specific multi-index pair (wordI, wordJ):
//
//	S^I(X) * S^J(X) == sum_{W in I |_| J} S^W(X).
func VerifyShuffleIdentity(sig PathSignature, wordI, wordJ []int) (lhs, rhs, absErr float64, err error) {
	if sig.Dim < 1 || len(wordI)+len(wordJ) > sig.MaxLevel {
		return 0, 0, 0, ErrInvalidSignatureInput
	}
	for _, c := range wordI {
		if c < 0 || c >= sig.Dim {
			return 0, 0, 0, ErrInvalidSignatureInput
		}
	}
	for _, c := range wordJ {
		if c < 0 || c >= sig.Dim {
			return 0, 0, 0, ErrInvalidSignatureInput
		}
	}
	lhs = sig.Coord(wordI...) * sig.Coord(wordJ...)
	for _, w := range ShuffleMultiIndices(wordI, wordJ) {
		rhs += sig.Coord(w...)
	}
	absErr = math.Abs(lhs - rhs)
	return lhs, rhs, absErr, nil
}

// VerifyShuffleProduct computes S^{<=maxLevel}(path) and exhaustively verifies Ree's shuffle product
// identity across ALL multi-index pairs (I, J) with |I| + |J| <= maxLevel to < 1e-13.
func VerifyShuffleProduct(path [][]float64, maxLevel int) (maxAbsErr float64, ok bool, err error) {
	sig, err := ComputePathSignature(path, maxLevel)
	if err != nil {
		return 0, false, err
	}
	allWords := enumerateAllMultiIndices(sig.Dim, maxLevel)
	var maxErr float64
	for _, wI := range allWords {
		for _, wJ := range allWords {
			if len(wI)+len(wJ) > maxLevel {
				continue
			}
			_, _, e, err := VerifyShuffleIdentity(sig, wI, wJ)
			if err != nil {
				return 0, false, err
			}
			if e > maxErr {
				maxErr = e
			}
		}
	}
	return maxErr, maxErr < 1e-13, nil
}

func enumerateAllMultiIndices(dim, maxLen int) [][]int {
	out := [][]int{{}}
	for length := 1; length <= maxLen; length++ {
		cur := make([]int, length)
		var gen func(pos int)
		gen = func(pos int) {
			if pos == length {
				w := make([]int, length)
				copy(w, cur)
				out = append(out, w)
				return
			}
			for c := 0; c < dim; c++ {
				cur[pos] = c
				gen(pos + 1)
			}
		}
		gen(0)
	}
	return out
}

func maxSignatureDiff(a, b PathSignature) float64 {
	var maxErr float64
	for k := 0; k <= a.MaxLevel; k++ {
		for i := range a.Levels[k] {
			if e := math.Abs(a.Levels[k][i] - b.Levels[k][i]); e > maxErr {
				maxErr = e
			}
		}
	}
	return maxErr
}
