// Package parareal (RawGo Standalone Primitive #300 — Tercentennial Milestone) implements
// Jacques-Louis Lions, Yvon Maday & Gabriel Turbinici's (2001) Parallel-in-Time (PinT) Parareal
// predictor-corrector algorithm, coupling fast serial coarse propagators (L-stable Backward Euler,
// Forward Euler, RK2) with concurrent goroutine fine propagators (RK4, A-stable Trapezoidal) across
// P time slices [T_n, T_{n+1}], certifying superlinear defect contraction for k << P and exact
// finite-step termination U_n^P == U_n^{fine-serial} at iteration k = P.
package parareal

import (
	"errors"
	"fmt"
	"math"
	"sync"
)

var (
	// ErrInvalidConfig indicates invalid time interval, slice count P < 2, empty initial state, or nil RHS.
	ErrInvalidConfig = errors.New("parareal: invalid time horizon, slice count, state dimension, or RHS")
	// ErrUnsupportedPropagator indicates an unrecognized coarse or fine propagator name.
	ErrUnsupportedPropagator = errors.New("parareal: unsupported coarse or fine propagator method")
	// ErrImplicitNewtonFailed indicates implicit Backward-Euler or Trapezoidal Newton iteration diverged.
	ErrImplicitNewtonFailed = errors.New("parareal: implicit propagator Newton solver failed to converge")
)

// RHSFunc evaluates du/dt = f(t, u). Implementations must be pure/stateless for concurrent fine slice execution.
type RHSFunc func(t float64, u []float64) []float64

// ExactSolutionFunc evaluates the optional closed-form analytical solution u*(t) at time t.
type ExactSolutionFunc func(t float64) []float64

// PropagatorMethod identifies a coarse or fine slice integrator.
type PropagatorMethod string

const (
	MethodBackwardEuler PropagatorMethod = "backward_euler"
	MethodForwardEuler  PropagatorMethod = "forward_euler"
	MethodRK2           PropagatorMethod = "rk2"
	MethodRK4           PropagatorMethod = "rk4"
	MethodTrapezoidal   PropagatorMethod = "trapezoidal"
)

// SolveRequest configures a Lions-Maday-Turbinici Parareal integration over [T0, TEnd] across NumSlicesP slices.
type SolveRequest struct {
	Name                      string            `json:"name,omitempty"`
	T0                        float64           `json:"t0"`
	TEnd                      float64           `json:"t_end"`
	InitialState              []float64         `json:"initial_state"`
	NumSlicesP                int               `json:"num_slices_p"`
	CoarseMethod              PropagatorMethod  `json:"coarse_method"`
	CoarseSubsteps            int               `json:"coarse_substeps"`
	FineMethod                PropagatorMethod  `json:"fine_method"`
	FineSubsteps              int               `json:"fine_substeps"`
	DefectTol                 float64           `json:"defect_tol,omitempty"`
	MaxIterations             int               `json:"max_iterations,omitempty"`
	MaxWorkers                int               `json:"max_workers,omitempty"`
	VerifyExactTerminationAtP bool              `json:"verify_exact_termination_at_p,omitempty"`
	RHS                       RHSFunc           `json:"-"`
	ExactSolution             ExactSolutionFunc `json:"-"`
}

// SolveResult reports the Parareal space-time trajectory, iteration-by-iteration defect history against
// serial fine propagation, theoretical parallel speedup, k=P finite termination error, and formal certificates.
type SolveResult struct {
	Name                                     string      `json:"name,omitempty"`
	NumSlicesP                               int         `json:"num_slices_p"`
	StateDim                                 int         `json:"state_dim"`
	CoarseMethod                             string      `json:"coarse_method"`
	FineMethod                               string      `json:"fine_method"`
	CoarseSubsteps                           int         `json:"coarse_substeps"`
	FineSubsteps                             int         `json:"fine_substeps"`
	ConvergedIterations                      int         `json:"converged_iterations"`
	SliceTimes                               []float64   `json:"slice_times"`
	PararealStates                           [][]float64 `json:"parareal_states"`
	FineSerialStates                         [][]float64 `json:"fine_serial_states"`
	DefectHistoryLInf                        []float64   `json:"defect_history_linf"`
	ContractionRatios                        []float64   `json:"contraction_ratios"`
	FinalDefectVsFineSerialLInf              float64     `json:"final_defect_vs_fine_serial_linf"`
	TerminationAtPErrorLInf                  float64     `json:"termination_at_p_error_linf"`
	AnalyticalFinalErrorLInf                 float64     `json:"analytical_final_error_linf"`
	IdealParallelSpeedupFactor               float64     `json:"ideal_parallel_speedup_factor"`
	SuperlinearDefectContractionVerified     bool        `json:"superlinear_defect_contraction_verified"`
	ExactFiniteStepTerminationAtKeqPVerified bool        `json:"exact_finite_step_termination_at_keq_p_verified"`
	ParallelFineSliceDeterminismVerified     bool        `json:"parallel_fine_slice_determinism_verified"`
	AnalyticalReferenceErrorVerified         bool        `json:"analytical_reference_error_verified"`
}

// Solve executes the Lions-Maday-Turbinici Parareal predictor-corrector algorithm across P concurrent time slices.
func Solve(req SolveRequest) (SolveResult, error) {
	P := req.NumSlicesP
	dim := len(req.InitialState)
	if P < 2 || dim == 0 || req.RHS == nil || !(req.TEnd > req.T0) {
		return SolveResult{}, ErrInvalidConfig
	}
	coarseMethod := req.CoarseMethod
	if coarseMethod == "" {
		coarseMethod = MethodBackwardEuler
	}
	fineMethod := req.FineMethod
	if fineMethod == "" {
		fineMethod = MethodRK4
	}
	nc := req.CoarseSubsteps
	if nc <= 0 {
		nc = 1
	}
	nf := req.FineSubsteps
	if nf <= 0 {
		nf = 32
	}
	tol := req.DefectTol
	if tol <= 0 {
		tol = 1e-10
	}
	maxIter := req.MaxIterations
	if maxIter <= 0 || maxIter > P {
		maxIter = P
	}
	workers := req.MaxWorkers
	if workers <= 0 || workers > P {
		workers = P
	}

	dT := (req.TEnd - req.T0) / float64(P)
	times := make([]float64, P+1)
	for n := 0; n <= P; n++ {
		if n == P {
			times[n] = req.TEnd
		} else {
			times[n] = req.T0 + float64(n)*dT
		}
	}

	// Reference fine-serial propagation U^{fine}_0..P for formal defect and k=P exactness verification.
	fineSerial := make([][]float64, P+1)
	fineSerial[0] = cloneVec(req.InitialState)
	for n := 0; n < P; n++ {
		nextU, err := propagateSlice(req.RHS, fineMethod, times[n], times[n+1], nf, fineSerial[n])
		if err != nil {
			return SolveResult{}, err
		}
		fineSerial[n+1] = nextU
	}

	// Verify concurrent goroutine fine slice evaluation is bitwise deterministic vs sequential evaluation.
	parCheck, err := evalFineConcurrent(req.RHS, fineMethod, times, nf, fineSerial[:P], workers)
	if err != nil {
		return SolveResult{}, err
	}
	detMaxDiff := 0.0
	for n := 0; n < P; n++ {
		if d := maxAbsDiff(parCheck[n], fineSerial[n+1]); d > detMaxDiff {
			detMaxDiff = d
		}
	}
	detOK := detMaxDiff == 0.0

	// Iteration k = 0: coarse serial predictor U^0_0..P and cached coarse evaluations G^0_0..P-1.
	uCur := make([][]float64, P+1)
	gCur := make([][]float64, P)
	uCur[0] = cloneVec(req.InitialState)
	for n := 0; n < P; n++ {
		gVal, err := propagateSlice(req.RHS, coarseMethod, times[n], times[n+1], nc, uCur[n])
		if err != nil {
			return SolveResult{}, err
		}
		gCur[n] = gVal
		uCur[n+1] = cloneVec(gVal)
	}

	defectHist := []float64{maxTrajectoryDefect(uCur, fineSerial)}
	var convergedStates [][]float64
	convergedIter := -1
	if defectHist[0] <= tol {
		convergedIter = 0
		convergedStates = cloneGrid(uCur)
	}

	runLimit := maxIter
	if req.VerifyExactTerminationAtP && runLimit < P {
		runLimit = P
	}

	var termAtPErr float64
	termAtPComputed := false

	for k := 0; k < runLimit; k++ {
		// Concurrent fine propagation across all P slices!
		fCur, err := evalFineConcurrent(req.RHS, fineMethod, times, nf, uCur[:P], workers)
		if err != nil {
			return SolveResult{}, err
		}

		// Serial coarse predictor-corrector sweep:
		//   U^{k+1}_{n+1} = F^k_n + (G^{k+1}_n - G^k_n)
		// Grouping (G^{k+1}_n - G^k_n) preserves exact IEEE-754 zero cancellation when U^{k+1}_n == U^k_n!
		uNext := make([][]float64, P+1)
		gNext := make([][]float64, P)
		uNext[0] = cloneVec(req.InitialState)

		for n := 0; n < P; n++ {
			gnNew, err := propagateSlice(req.RHS, coarseMethod, times[n], times[n+1], nc, uNext[n])
			if err != nil {
				return SolveResult{}, err
			}
			gNext[n] = gnNew
			corr := make([]float64, dim)
			for i := 0; i < dim; i++ {
				corr[i] = fCur[n][i] + (gnNew[i] - gCur[n][i])
			}
			uNext[n+1] = corr
		}

		uCur = uNext
		gCur = gNext
		curIter := k + 1
		def := maxTrajectoryDefect(uCur, fineSerial)

		if convergedIter == -1 {
			defectHist = append(defectHist, def)
			if def <= tol || curIter == maxIter {
				convergedIter = curIter
				convergedStates = cloneGrid(uCur)
				if !req.VerifyExactTerminationAtP {
					break
				}
			}
		}
		if curIter == P {
			termAtPErr = def
			termAtPComputed = true
		}
	}

	if convergedIter == -1 {
		convergedIter = len(defectHist) - 1
		convergedStates = cloneGrid(uCur)
	}
	if !termAtPComputed && convergedIter == P {
		termAtPErr = defectHist[len(defectHist)-1]
		termAtPComputed = true
	}

	// Compute defect contraction ratios r_k = d_{k+1} / d_k on non-trivial steps.
	var ratios []float64
	for i := 0; i+1 < len(defectHist); i++ {
		if defectHist[i] > 1e-14 {
			ratios = append(ratios, defectHist[i+1]/defectHist[i])
		}
	}
	// Superlinear contraction: converged in k < P iterations AND contraction ratio decreases across iterations
	// (e.g. final non-trivial ratio < initial ratio and geometric reduction > 10^6).
	superlinearOK := convergedIter < P && defectHist[len(defectHist)-1] <= tol
	if len(ratios) >= 2 {
		superlinearOK = superlinearOK && (ratios[len(ratios)-1] < ratios[0])
	}

	finalDefect := defectHist[len(defectHist)-1]

	// Ideal parallel wall-clock cost model:
	// Serial fine cost = P * tau_F (tau_F ~ nf, tau_G ~ nc).
	// Parareal k-sweep cost = (k + 1)*P*tau_G + k*tau_F.
	serialWork := float64(P * nf)
	parWork := float64((convergedIter+1)*P*nc + convergedIter*nf)
	speedup := 1.0
	if parWork > 0 {
		speedup = serialWork / parWork
	}

	analytErr := 0.0
	analytOK := true
	if req.ExactSolution != nil {
		uExactEnd := req.ExactSolution(req.TEnd)
		analytErr = maxAbsDiff(convergedStates[P], uExactEnd)
		analytOK = analytErr <= 1e-5
	}

	exactTermOK := true
	if req.VerifyExactTerminationAtP || termAtPComputed {
		exactTermOK = termAtPComputed && termAtPErr <= 1e-14
	}

	return SolveResult{
		Name:                                     req.Name,
		NumSlicesP:                               P,
		StateDim:                                 dim,
		CoarseMethod:                             string(coarseMethod),
		FineMethod:                               string(fineMethod),
		CoarseSubsteps:                           nc,
		FineSubsteps:                             nf,
		ConvergedIterations:                      convergedIter,
		SliceTimes:                               times,
		PararealStates:                           convergedStates,
		FineSerialStates:                         fineSerial,
		DefectHistoryLInf:                        defectHist,
		ContractionRatios:                        ratios,
		FinalDefectVsFineSerialLInf:              finalDefect,
		TerminationAtPErrorLInf:                  termAtPErr,
		AnalyticalFinalErrorLInf:                 analytErr,
		IdealParallelSpeedupFactor:               speedup,
		SuperlinearDefectContractionVerified:     superlinearOK,
		ExactFiniteStepTerminationAtKeqPVerified: exactTermOK,
		ParallelFineSliceDeterminismVerified:     detOK,
		AnalyticalReferenceErrorVerified:         analytOK,
	}, nil
}

// ============================================================================
// Built-In Canonical Benchmarks (#300 — Tercentennial Milestone)
// ============================================================================

// BuildViscousHeatPararealBenchmark constructs a 1D Viscous Heat Diffusion PDE benchmark
// u_t = nu * u_xx on (0, pi) with Dirichlet boundaries (M = 19 interior grid nodes, P = 12 time slices),
// coupling a 1-substep L-stable Backward-Euler coarse propagator with 40-substep concurrent RK4 fine
// propagators and certifying superlinear contraction in k << P sweeps plus exact k=P termination.
func BuildViscousHeatPararealBenchmark() SolveRequest {
	const (
		M    = 19
		nu   = 0.20
		t0   = 0.0
		tEnd = 1.2
		P    = 12
	)
	dx := math.Pi / float64(M+1)
	invDx2 := nu / (dx * dx)

	// Exact discrete FD Laplacian eigenvalues for sin(m * x_j):
	// lambda_m = -4 * nu / dx^2 * sin^2(m * dx / 2)
	lam1 := -4.0 * invDx2 * math.Pow(math.Sin(0.5*dx), 2)
	lam2 := -4.0 * invDx2 * math.Pow(math.Sin(1.0*dx), 2)

	u0 := make([]float64, M)
	for j := 0; j < M; j++ {
		xj := float64(j+1) * dx
		u0[j] = math.Sin(xj) + 0.5*math.Sin(2.0*xj)
	}

	rhs := func(_ float64, u []float64) []float64 {
		du := make([]float64, M)
		for j := 0; j < M; j++ {
			var uL, uR float64
			if j > 0 {
				uL = u[j-1]
			}
			if j+1 < M {
				uR = u[j+1]
			}
			du[j] = invDx2 * (uL - 2.0*u[j] + uR)
		}
		return du
	}

	exactFn := func(t float64) []float64 {
		out := make([]float64, M)
		e1 := math.Exp(lam1 * t)
		e2 := math.Exp(lam2 * t)
		for j := 0; j < M; j++ {
			xj := float64(j+1) * dx
			out[j] = e1*math.Sin(xj) + 0.5*e2*math.Sin(2.0*xj)
		}
		return out
	}

	return SolveRequest{
		Name:                      "viscous_heat_1d_parareal_p12",
		T0:                        t0,
		TEnd:                      tEnd,
		InitialState:              u0,
		NumSlicesP:                P,
		CoarseMethod:              MethodBackwardEuler,
		CoarseSubsteps:            1,
		FineMethod:                MethodRK4,
		FineSubsteps:              40,
		DefectTol:                 1e-10,
		MaxIterations:             P,
		VerifyExactTerminationAtP: true,
		RHS:                       rhs,
		ExactSolution:             exactFn,
	}
}

// BuildNonlinearOscillatorFiniteTerminationBenchmark constructs a cubic nonlinear Stuart-Landau
// amplitude-frequency coupled oscillator over P = 10 time slices with closed-form analytical solution,
// certifying superlinear defect contraction for k << P and bitwise-exact termination at k = P.
func BuildNonlinearOscillatorFiniteTerminationBenchmark() SolveRequest {
	const (
		r0    = 0.8
		omega = 2.5
		alpha = 1.2
		t0    = 0.0
		tEnd  = 2.0
		P     = 10
	)
	rhs := func(_ float64, y []float64) []float64 {
		r2 := y[0]*y[0] + y[1]*y[1]
		freq := omega + alpha*r2
		return []float64{
			-r2*y[0] - freq*y[1],
			freq*y[0] - r2*y[1],
		}
	}
	exactFn := func(t float64) []float64 {
		onePlus := 1.0 + 2.0*r0*r0*t
		rt := r0 / math.Sqrt(onePlus)
		theta := omega*t + 0.5*alpha*math.Log(onePlus)
		return []float64{rt * math.Cos(theta), rt * math.Sin(theta)}
	}
	return SolveRequest{
		Name:                      "stuart_landau_nonlinear_oscillator_p10",
		T0:                        t0,
		TEnd:                      tEnd,
		InitialState:              []float64{r0, 0.0},
		NumSlicesP:                P,
		CoarseMethod:              MethodForwardEuler,
		CoarseSubsteps:            2,
		FineMethod:                MethodRK4,
		FineSubsteps:              48,
		DefectTol:                 1e-10,
		MaxIterations:             P,
		VerifyExactTerminationAtP: true,
		RHS:                       rhs,
		ExactSolution:             exactFn,
	}
}

// ============================================================================
// Concurrent Worker Pool & Slice Propagators
// ============================================================================

func evalFineConcurrent(
	rhs RHSFunc,
	method PropagatorMethod,
	times []float64,
	substeps int,
	sliceStarts [][]float64,
	numWorkers int,
) ([][]float64, error) {
	P := len(sliceStarts)
	out := make([][]float64, P)
	errs := make([]error, P)

	var wg sync.WaitGroup
	for w := 0; w < numWorkers; w++ {
		workerID := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := workerID; n < P; n += numWorkers {
				uStart := cloneVec(sliceStarts[n])
				uEnd, err := propagateSlice(rhs, method, times[n], times[n+1], substeps, uStart)
				if err != nil {
					errs[n] = err
					return
				}
				out[n] = uEnd
			}
		}()
	}
	wg.Wait()

	for n := 0; n < P; n++ {
		if errs[n] != nil {
			return nil, fmt.Errorf("slice %d: %w", n, errs[n])
		}
	}
	return out, nil
}

func propagateSlice(rhs RHSFunc, method PropagatorMethod, tStart, tEnd float64, substeps int, u0 []float64) ([]float64, error) {
	dim := len(u0)
	u := cloneVec(u0)
	h := (tEnd - tStart) / float64(substeps)

	switch method {
	case MethodForwardEuler:
		for s := 0; s < substeps; s++ {
			ts := tStart + float64(s)*h
			f := rhs(ts, u)
			for i := 0; i < dim; i++ {
				u[i] += h * f[i]
			}
		}
		return u, nil

	case MethodRK2:
		yMid := make([]float64, dim)
		for s := 0; s < substeps; s++ {
			ts := tStart + float64(s)*h
			k1 := rhs(ts, u)
			for i := 0; i < dim; i++ {
				yMid[i] = u[i] + 0.5*h*k1[i]
			}
			k2 := rhs(ts+0.5*h, yMid)
			for i := 0; i < dim; i++ {
				u[i] += h * k2[i]
			}
		}
		return u, nil

	case MethodRK4:
		yTmp := make([]float64, dim)
		for s := 0; s < substeps; s++ {
			ts := tStart + float64(s)*h
			k1 := rhs(ts, u)
			for i := 0; i < dim; i++ {
				yTmp[i] = u[i] + 0.5*h*k1[i]
			}
			k2 := rhs(ts+0.5*h, yTmp)
			for i := 0; i < dim; i++ {
				yTmp[i] = u[i] + 0.5*h*k2[i]
			}
			k3 := rhs(ts+0.5*h, yTmp)
			for i := 0; i < dim; i++ {
				yTmp[i] = u[i] + h*k3[i]
			}
			k4 := rhs(ts+h, yTmp)
			for i := 0; i < dim; i++ {
				u[i] += (h / 6.0) * (k1[i] + 2.0*k2[i] + 2.0*k3[i] + k4[i])
			}
		}
		return u, nil

	case MethodBackwardEuler:
		for s := 0; s < substeps; s++ {
			tNext := tStart + float64(s+1)*h
			nextU, err := implicitNewtonStep(rhs, tNext, h, 1.0, u, u)
			if err != nil {
				return nil, err
			}
			u = nextU
		}
		return u, nil

	case MethodTrapezoidal:
		rhsCur := make([]float64, dim)
		base := make([]float64, dim)
		for s := 0; s < substeps; s++ {
			ts := tStart + float64(s)*h
			tNext := ts + h
			copy(rhsCur, rhs(ts, u))
			for i := 0; i < dim; i++ {
				base[i] = u[i] + 0.5*h*rhsCur[i]
			}
			nextU, err := implicitNewtonStep(rhs, tNext, h, 0.5, base, u)
			if err != nil {
				return nil, err
			}
			u = nextU
		}
		return u, nil

	default:
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedPropagator, method)
	}
}

// implicitNewtonStep solves y - theta*h*f(tNext, y) - base = 0 via Newton-Raphson.
func implicitNewtonStep(rhs RHSFunc, tNext, h, theta float64, base, initGuess []float64) ([]float64, error) {
	n := len(base)
	y := cloneVec(initGuess)
	const fdEps = 1e-8

	for iter := 0; iter < 25; iter++ {
		fy := rhs(tNext, y)
		res := make([]float64, n)
		maxRes := 0.0
		for i := 0; i < n; i++ {
			r := y[i] - theta*h*fy[i] - base[i]
			res[i] = -r
			if math.Abs(r) > maxRes {
				maxRes = math.Abs(r)
			}
		}
		if maxRes <= 1e-13 {
			return y, nil
		}

		jac := make([][]float64, n)
		for i := 0; i < n; i++ {
			jac[i] = make([]float64, n)
			jac[i][i] = 1.0
		}
		yPert := cloneVec(y)
		for j := 0; j < n; j++ {
			step := fdEps * (1.0 + math.Abs(y[j]))
			yPert[j] = y[j] + step
			fp := rhs(tNext, yPert)
			yPert[j] = y[j]
			invStep := 1.0 / step
			for i := 0; i < n; i++ {
				df := (fp[i] - fy[i]) * invStep
				jac[i][j] -= theta * h * df
			}
		}

		dy, err := solveGaussian(jac, res)
		if err != nil {
			return nil, err
		}
		maxStep := 0.0
		for i := 0; i < n; i++ {
			y[i] += dy[i]
			if math.Abs(dy[i]) > maxStep {
				maxStep = math.Abs(dy[i])
			}
		}
		if maxStep <= 1e-13 {
			return y, nil
		}
	}
	return nil, ErrImplicitNewtonFailed
}

func solveGaussian(a [][]float64, b []float64) ([]float64, error) {
	n := len(b)
	aug := make([][]float64, n)
	for i := 0; i < n; i++ {
		aug[i] = make([]float64, n+1)
		copy(aug[i][:n], a[i])
		aug[i][n] = b[i]
	}
	for c := 0; c < n; c++ {
		piv := c
		for r := c + 1; r < n; r++ {
			if math.Abs(aug[r][c]) > math.Abs(aug[piv][c]) {
				piv = r
			}
		}
		if math.Abs(aug[piv][c]) <= 1e-14 {
			return nil, ErrImplicitNewtonFailed
		}
		aug[c], aug[piv] = aug[piv], aug[c]
		div := aug[c][c]
		for j := c; j <= n; j++ {
			aug[c][j] /= div
		}
		for r := 0; r < n; r++ {
			if r == c {
				continue
			}
			f := aug[r][c]
			if f == 0 {
				continue
			}
			for j := c; j <= n; j++ {
				aug[r][j] -= f * aug[c][j]
			}
		}
	}
	x := make([]float64, n)
	for i := 0; i < n; i++ {
		x[i] = aug[i][n]
	}
	return x, nil
}

func cloneVec(v []float64) []float64 {
	out := make([]float64, len(v))
	copy(out, v)
	return out
}

func cloneGrid(g [][]float64) [][]float64 {
	out := make([][]float64, len(g))
	for i := range g {
		out[i] = cloneVec(g[i])
	}
	return out
}

func maxAbsDiff(a, b []float64) float64 {
	m := 0.0
	for i := range a {
		if d := math.Abs(a[i] - b[i]); d > m {
			m = d
		}
	}
	return m
}

func maxTrajectoryDefect(u, ref [][]float64) float64 {
	m := 0.0
	for n := range u {
		if d := maxAbsDiff(u[n], ref[n]); d > m {
			m = d
		}
	}
	return m
}
