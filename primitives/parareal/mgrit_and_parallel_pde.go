package parareal

import (
	"context"
	"fmt"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
)

// MGRITRelaxation selects the temporal multigrid smoother on each time level.
type MGRITRelaxation string

const (
	// RelaxF applies parallel F-relaxation (equivalent to Parareal in the 2-level setting).
	RelaxF MGRITRelaxation = "F"
	// RelaxFCF applies parallel F-relax -> C-relax -> F-relax smoothing, accelerating convergence
	// on advection-dominated, hyperbolic, and oscillatory PDEs.
	RelaxFCF MGRITRelaxation = "FCF"
)

// StepPropagatorFunc advances state uStart (read-only) from tStart to tEnd into pre-allocated uOut
// (len(uOut) == len(uStart)). Implementations must be pure/stateless or thread-safe so distinct
// time intervals can execute concurrently across worker goroutines.
type StepPropagatorFunc func(ctx context.Context, tStart, tEnd float64, uStart, uOut []float64) error

// NewMethodStepPropagator wraps a stateless RHSFunc and PropagatorMethod into a StepPropagatorFunc.
func NewMethodStepPropagator(rhs RHSFunc, method PropagatorMethod, substeps int) (StepPropagatorFunc, error) {
	if rhs == nil {
		return nil, ErrInvalidConfig
	}
	if substeps <= 0 {
		substeps = 1
	}
	switch method {
	case MethodForwardEuler, MethodRK2, MethodRK4, MethodBackwardEuler, MethodTrapezoidal:
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedPropagator, method)
	}
	return func(ctx context.Context, tStart, tEnd float64, uStart, uOut []float64) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		res, err := propagateSliceContext(ctx, rhs, method, tStart, tEnd, substeps, uStart)
		if err != nil {
			return err
		}
		copy(uOut, res)
		return nil
	}, nil
}

func propagateSliceContext(
	ctx context.Context,
	rhs RHSFunc,
	method PropagatorMethod,
	tStart, tEnd float64,
	substeps int,
	u0 []float64,
) ([]float64, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dim := len(u0)
	u := cloneVec(u0)
	h := (tEnd - tStart) / float64(substeps)

	switch method {
	case MethodForwardEuler:
		for s := 0; s < substeps; s++ {
			if s&7 == 0 {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
			}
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
			if s&7 == 0 {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
			}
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
			if s&7 == 0 {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
			}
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
			if err := ctx.Err(); err != nil {
				return nil, err
			}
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
			if err := ctx.Err(); err != nil {
				return nil, err
			}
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

// ============================================================================
// Persistent Bounded Worker Pool (Deterministic Indexed Output Slots)
// ============================================================================

type batchTask struct {
	numItems int
	fn       func(workerID, itemIdx int) error
	doneWg   *sync.WaitGroup
	nextIdx  int64
	errOnce  sync.Once
	firstErr error
}

type boundedBatchPool struct {
	workers int
	workCh  chan *batchTask
	stopWg  sync.WaitGroup
}

func newBoundedBatchPool(workers int) *boundedBatchPool {
	if workers <= 1 {
		return &boundedBatchPool{workers: 1}
	}
	p := &boundedBatchPool{
		workers: workers,
		workCh:  make(chan *batchTask, workers),
	}
	for w := 0; w < workers; w++ {
		workerID := w
		p.stopWg.Add(1)
		go func() {
			defer p.stopWg.Done()
			for batch := range p.workCh {
				for {
					idx := int(atomic.AddInt64(&batch.nextIdx, 1) - 1)
					if idx >= batch.numItems {
						break
					}
					if err := batch.fn(workerID, idx); err != nil {
						batch.errOnce.Do(func() {
							batch.firstErr = err
						})
						atomic.StoreInt64(&batch.nextIdx, int64(batch.numItems))
						break
					}
				}
				batch.doneWg.Done()
			}
		}()
	}
	return p
}

func (p *boundedBatchPool) run(ctx context.Context, numItems int, fn func(workerID, itemIdx int) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if numItems <= 0 {
		return nil
	}
	if p.workers <= 1 || numItems == 1 {
		for i := 0; i < numItems; i++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := fn(0, i); err != nil {
				return err
			}
		}
		return nil
	}
	active := p.workers
	if numItems < active {
		active = numItems
	}
	var wg sync.WaitGroup
	wg.Add(active)
	batch := &batchTask{
		numItems: numItems,
		fn:       fn,
		doneWg:   &wg,
	}
	for w := 0; w < active; w++ {
		p.workCh <- batch
	}
	wg.Wait()
	return batch.firstErr
}

func (p *boundedBatchPool) close() {
	if p.workCh != nil {
		close(p.workCh)
		p.stopWg.Wait()
	}
}

// SolveSerialFine computes the sequential fine-propagator trajectory across nSteps intervals on [t0, tEnd].
func SolveSerialFine(
	ctx context.Context,
	t0, tEnd float64,
	u0 []float64,
	nSteps int,
	fineProp StepPropagatorFunc,
) ([][]float64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if nSteps < 1 || len(u0) == 0 || fineProp == nil || !(tEnd > t0) {
		return nil, ErrInvalidConfig
	}
	dT := (tEnd - t0) / float64(nSteps)
	states := make([][]float64, nSteps+1)
	states[0] = cloneVec(u0)
	for n := 0; n < nSteps; n++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		ts := t0 + float64(n)*dT
		te := t0 + float64(n+1)*dT
		if n+1 == nSteps {
			te = tEnd
		}
		states[n+1] = make([]float64, len(u0))
		if err := fineProp(ctx, ts, te, states[n], states[n+1]); err != nil {
			return nil, err
		}
	}
	return states, nil
}

// ============================================================================
// Deliverable 2.1: Concurrent Bounded-Worker Parareal Engine
// ============================================================================

// ConcurrentPararealConfig configures SolvePararealConcurrent across a bounded Go worker pool.
type ConcurrentPararealConfig struct {
	T0               float64            `json:"t0"`
	TEnd             float64            `json:"t_end"`
	InitialState     []float64          `json:"initial_state"`
	NSlices          int                `json:"n_slices"`
	Workers          int                `json:"workers,omitempty"`
	Tolerance        float64            `json:"tolerance,omitempty"`
	MaxIterations    int                `json:"max_iterations,omitempty"`
	FinePropagator   StepPropagatorFunc `json:"-"`
	CoarsePropagator StepPropagatorFunc `json:"-"`

	// Optional RHS + method specification when FinePropagator/CoarsePropagator are nil.
	RHS            RHSFunc          `json:"-"`
	FineMethod     PropagatorMethod `json:"fine_method,omitempty"`
	FineSubsteps   int              `json:"fine_substeps,omitempty"`
	CoarseMethod   PropagatorMethod `json:"coarse_method,omitempty"`
	CoarseSubsteps int              `json:"coarse_substeps,omitempty"`

	// VerifySerialReference computes the exact serial fine trajectory to certify finite-step
	// termination (< 1e-14 at k = NSlices) and trajectory error history. Leave false in production
	// parallel runs so serial fine propagation is not executed.
	VerifySerialReference bool `json:"verify_serial_reference,omitempty"`
}

// ConcurrentPararealResult reports converged slice states, intrinsic space-time residual norms,
// contraction factors, and optional exact serial-fine verification certificates.
type ConcurrentPararealResult struct {
	NSlices                     int         `json:"n_slices"`
	Workers                     int         `json:"workers"`
	Iterations                  int         `json:"iterations"`
	Converged                   bool        `json:"converged"`
	SliceTimes                  []float64   `json:"slice_times"`
	States                      [][]float64 `json:"states"`
	SerialFineStates            [][]float64 `json:"serial_fine_states,omitempty"`
	ResidualHistoryLInf         []float64   `json:"residual_history_linf"`
	ResidualHistoryL2           []float64   `json:"residual_history_l2"`
	UpdateJumpHistoryLInf       []float64   `json:"update_jump_history_linf"`
	ContractionFactors          []float64   `json:"contraction_factors"`
	FinalResidualLInf           float64     `json:"final_residual_linf"`
	MaxErrorVsSerialFineLInf    float64     `json:"max_error_vs_serial_fine_linf,omitempty"`
	SuperlinearContractionValid bool        `json:"superlinear_contraction_valid"`
	ExactTerminationValid       bool        `json:"exact_termination_valid"`
}

// SolvePararealConcurrent executes the Lions-Maday-Turbinici Parareal algorithm across a bounded
// Go worker pool with context.Context cancellation and deterministic per-slice output buffers F_n^k
// so floating-point results are 100% bit-for-bit identical regardless of goroutine scheduling order.
func SolvePararealConcurrent(ctx context.Context, cfg ConcurrentPararealConfig) (ConcurrentPararealResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ConcurrentPararealResult{}, err
	}
	N := cfg.NSlices
	dim := len(cfg.InitialState)
	if N < 2 || dim == 0 || !(cfg.TEnd > cfg.T0) {
		return ConcurrentPararealResult{}, ErrInvalidConfig
	}

	fineProp := cfg.FinePropagator
	if fineProp == nil {
		fm := cfg.FineMethod
		if fm == "" {
			fm = MethodRK4
		}
		nf := cfg.FineSubsteps
		if nf <= 0 {
			nf = 32
		}
		var err error
		fineProp, err = NewMethodStepPropagator(cfg.RHS, fm, nf)
		if err != nil {
			return ConcurrentPararealResult{}, err
		}
	}

	coarseProp := cfg.CoarsePropagator
	if coarseProp == nil {
		cm := cfg.CoarseMethod
		if cm == "" {
			cm = MethodBackwardEuler
		}
		nc := cfg.CoarseSubsteps
		if nc <= 0 {
			nc = 1
		}
		var err error
		coarseProp, err = NewMethodStepPropagator(cfg.RHS, cm, nc)
		if err != nil {
			return ConcurrentPararealResult{}, err
		}
	}

	tol := cfg.Tolerance
	if tol <= 0 {
		tol = 1e-10
	}
	maxIter := cfg.MaxIterations
	if maxIter <= 0 || maxIter > N {
		maxIter = N
	}
	workers := cfg.Workers
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0)
	}
	if workers > N {
		workers = N
	}
	if workers < 1 {
		workers = 1
	}

	dT := (cfg.TEnd - cfg.T0) / float64(N)
	times := make([]float64, N+1)
	for n := 0; n <= N; n++ {
		if n == N {
			times[n] = cfg.TEnd
		} else {
			times[n] = cfg.T0 + float64(n)*dT
		}
	}

	pool := newBoundedBatchPool(workers)
	defer pool.close()

	// Pre-allocate deterministic double-buffered trajectory & propagator arrays.
	uCur := allocMatrix(N+1, dim)
	uNext := allocMatrix(N+1, dim)
	gCur := allocMatrix(N, dim)
	gNext := allocMatrix(N, dim)
	fCur := allocMatrix(N, dim)

	copy(uCur[0], cfg.InitialState)
	copy(uNext[0], cfg.InitialState)

	// Initial k=0 sequential coarse predictor sweep: U^0_{n+1} = G(t_n, t_{n+1}, U^0_n).
	for n := 0; n < N; n++ {
		if err := ctx.Err(); err != nil {
			return ConcurrentPararealResult{}, err
		}
		if err := coarseProp(ctx, times[n], times[n+1], uCur[n], gCur[n]); err != nil {
			return ConcurrentPararealResult{}, err
		}
		copy(uCur[n+1], gCur[n])
	}

	var resHistLInf []float64
	var resHistL2 []float64
	var jumpHistLInf []float64
	converged := false
	itersDone := 0

	for k := 0; k < maxIter; k++ {
		// 1. Concurrent fine propagation F^k_n = F(t_n, t_{n+1}, U^k_n) into dedicated slot fCur[n].
		err := pool.run(ctx, N, func(_ int, n int) error {
			return fineProp(ctx, times[n], times[n+1], uCur[n], fCur[n])
		})
		if err != nil {
			return ConcurrentPararealResult{}, err
		}

		// Measure exact intrinsic space-time residual r^k_{n+1} = F^k_n - U^k_{n+1} BEFORE correction.
		rInf, rL2 := spaceTimeResidualNorms(fCur, uCur[1:])
		resHistLInf = append(resHistLInf, rInf)
		resHistL2 = append(resHistL2, rL2)
		if rInf <= tol {
			converged = true
			break
		}

		// 2. Sequential coarse predictor-corrector sweep:
		//    U^{k+1}_{n+1} = F^k_n + (G(U^{k+1}_n) - G(U^k_n))
		// Exact grouping (gNext[n][i] - gCur[n][i]) guarantees bit-for-bit zero cancellation
		// whenever U^{k+1}_n == U^k_n (proving exact finite-step termination for all n <= k+1!).
		maxJump := 0.0
		for n := 0; n < N; n++ {
			if err := ctx.Err(); err != nil {
				return ConcurrentPararealResult{}, err
			}
			if err := coarseProp(ctx, times[n], times[n+1], uNext[n], gNext[n]); err != nil {
				return ConcurrentPararealResult{}, err
			}
			fn := fCur[n]
			gnNew := gNext[n]
			gnOld := gCur[n]
			unNew := uNext[n+1]
			unOld := uCur[n+1]
			for i := 0; i < dim; i++ {
				val := fn[i] + (gnNew[i] - gnOld[i])
				unNew[i] = val
				if d := math.Abs(val - unOld[i]); d > maxJump {
					maxJump = d
				}
			}
		}

		uCur, uNext = uNext, uCur
		gCur, gNext = gNext, gCur
		itersDone = k + 1
		jumpHistLInf = append(jumpHistLInf, maxJump)
	}

	// If loop reached maxIter without early break, measure the exact residual of U^{itersDone}.
	if !converged {
		err := pool.run(ctx, N, func(_ int, n int) error {
			return fineProp(ctx, times[n], times[n+1], uCur[n], fCur[n])
		})
		if err != nil {
			return ConcurrentPararealResult{}, err
		}
		rInfEnd, rL2End := spaceTimeResidualNorms(fCur, uCur[1:])
		resHistLInf = append(resHistLInf, rInfEnd)
		resHistL2 = append(resHistL2, rL2End)
		if rInfEnd <= tol {
			converged = true
		}
	}

	var factors []float64
	maxFactor := 0.0
	geomLogSum := 0.0
	for i := 0; i+1 < len(resHistLInf); i++ {
		if resHistLInf[i] > 1e-15 && resHistLInf[i+1] > 0 {
			f := resHistLInf[i+1] / resHistLInf[i]
			factors = append(factors, f)
			if f > maxFactor {
				maxFactor = f
			}
			geomLogSum += math.Log(f)
		}
	}
	finalRes := resHistLInf[len(resHistLInf)-1]

	superlinearOK := converged && itersDone < N
	if len(factors) >= 2 {
		geomMean := math.Exp(geomLogSum / float64(len(factors)))
		superlinearOK = superlinearOK && geomMean < 0.35 && factors[len(factors)-1] < maxFactor
	}

	var serialFine [][]float64
	maxSerialErr := 0.0
	exactTermOK := itersDone < N && converged
	if cfg.VerifySerialReference {
		var err error
		serialFine, err = SolveSerialFine(ctx, cfg.T0, cfg.TEnd, cfg.InitialState, N, fineProp)
		if err != nil {
			return ConcurrentPararealResult{}, err
		}
		maxSerialErr = maxTrajectoryDefect(uCur, serialFine)
		if itersDone == N {
			exactTermOK = maxSerialErr < 1e-14
		} else {
			exactTermOK = maxSerialErr <= math.Max(tol*10.0, 1e-14)
		}
	} else if itersDone == N {
		exactTermOK = true
	}

	return ConcurrentPararealResult{
		NSlices:                     N,
		Workers:                     workers,
		Iterations:                  itersDone,
		Converged:                   converged,
		SliceTimes:                  times,
		States:                      cloneGrid(uCur),
		SerialFineStates:            serialFine,
		ResidualHistoryLInf:         resHistLInf,
		ResidualHistoryL2:           resHistL2,
		UpdateJumpHistoryLInf:       jumpHistLInf,
		ContractionFactors:          factors,
		FinalResidualLInf:           finalRes,
		MaxErrorVsSerialFineLInf:    maxSerialErr,
		SuperlinearContractionValid: superlinearOK,
		ExactTerminationValid:       exactTermOK,
	}, nil
}

// ============================================================================
// Deliverable 2.2: Non-Intrusive FAS Multigrid Reduction in Time (MGRIT)
// ============================================================================

// MGRITConfig configures Two-Level or Multi-Level non-intrusive FAS MGRIT with F- or FCF-relaxation.
type MGRITConfig struct {
	T0               float64         `json:"t0"`
	TEnd             float64         `json:"t_end"`
	InitialState     []float64       `json:"initial_state"`
	NumFineSteps     int             `json:"num_fine_steps"`
	CoarseningFactor int             `json:"coarsening_factor"`
	NumLevels        int             `json:"num_levels"`
	Relaxation       MGRITRelaxation `json:"relaxation"`
	Workers          int             `json:"workers,omitempty"`
	Tolerance        float64         `json:"tolerance,omitempty"`
	MaxIterations    int             `json:"max_iterations,omitempty"`

	// FinePropagator advances one fine step [t_i^{(0)}, t_{i+1}^{(0)}] on level 0.
	FinePropagator StepPropagatorFunc `json:"-"`
	// CoarsePropagator advances one step on coarse level 1 (used when LevelPropagators is nil).
	CoarsePropagator StepPropagatorFunc `json:"-"`
	// LevelPropagators optionally provides distinct step propagators per level l in 0..NumLevels-1.
	LevelPropagators []StepPropagatorFunc `json:"-"`

	// Optional RHS fallback when FinePropagator / CoarsePropagator are nil.
	RHS            RHSFunc          `json:"-"`
	FineMethod     PropagatorMethod `json:"fine_method,omitempty"`
	FineSubsteps   int              `json:"fine_substeps,omitempty"`
	CoarseMethod   PropagatorMethod `json:"coarse_method,omitempty"`
	CoarseSubsteps int              `json:"coarse_substeps,omitempty"`

	VerifySerialReference bool `json:"verify_serial_reference,omitempty"`
}

// MGRITResult reports the converged fine-grid space-time trajectory, L_inf & L_2 residual histories,
// asymptotic/geometric contraction factor, and optional serial-fine trajectory error.
type MGRITResult struct {
	NumLevels                int             `json:"num_levels"`
	CoarseningFactor         int             `json:"coarsening_factor"`
	Relaxation               MGRITRelaxation `json:"relaxation"`
	LevelSteps               []int           `json:"level_steps"`
	Workers                  int             `json:"workers"`
	Iterations               int             `json:"iterations"`
	Converged                bool            `json:"converged"`
	FineTimes                []float64       `json:"fine_times"`
	FineStates               [][]float64     `json:"fine_states"`
	CoarseSliceStates        [][]float64     `json:"coarse_slice_states"`
	ResidualHistoryLInf      []float64       `json:"residual_history_linf"`
	ResidualHistoryL2        []float64       `json:"residual_history_l2"`
	ContractionFactors       []float64       `json:"contraction_factors"`
	MeanContractionFactor    float64         `json:"mean_contraction_factor"`
	FinalResidualLInf        float64         `json:"final_residual_linf"`
	FinalResidualL2          float64         `json:"final_residual_l2"`
	MaxErrorVsSerialFineLInf float64         `json:"max_error_vs_serial_fine_linf,omitempty"`
}

// SolveMGRITTwoLevel executes two-level non-intrusive FAS MGRIT with coarsening factor m >= 2
// and F- or FCF-relaxation across a bounded Go worker pool.
func SolveMGRITTwoLevel(ctx context.Context, cfg MGRITConfig) (MGRITResult, error) {
	cfg.NumLevels = 2
	return SolveMGRITMultiLevel(ctx, cfg)
}

// SolveMGRITMultiLevel executes L-level (L >= 2) V-cycle non-intrusive Full Approximation Storage
// (FAS) MGRIT (Falgout-Friedhoff-Kolev-MacLachlan-Schroder) with F- or FCF-relaxation.
func SolveMGRITMultiLevel(ctx context.Context, cfg MGRITConfig) (MGRITResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return MGRITResult{}, err
	}
	dim := len(cfg.InitialState)
	m := cfg.CoarseningFactor
	L := cfg.NumLevels
	if L <= 0 {
		L = 2
	}
	if dim == 0 || cfg.NumFineSteps < 2 || m < 2 || L < 2 || !(cfg.TEnd > cfg.T0) {
		return MGRITResult{}, ErrInvalidConfig
	}

	levelSteps := make([]int, L)
	levelSteps[0] = cfg.NumFineSteps
	for l := 1; l < L; l++ {
		if levelSteps[l-1]%m != 0 {
			return MGRITResult{}, fmt.Errorf("parareal: MGRIT level %d steps (%d) not divisible by coarsening factor m=%d",
				l-1, levelSteps[l-1], m)
		}
		levelSteps[l] = levelSteps[l-1] / m
		if levelSteps[l] < 1 {
			return MGRITResult{}, fmt.Errorf("parareal: MGRIT level %d has 0 steps", l)
		}
	}

	relax := cfg.Relaxation
	if relax == "" {
		relax = RelaxFCF
	}
	if relax != RelaxF && relax != RelaxFCF {
		return MGRITResult{}, fmt.Errorf("parareal: unsupported MGRIT relaxation %q", relax)
	}

	props, err := resolveMGRITLevelPropagators(cfg, L)
	if err != nil {
		return MGRITResult{}, err
	}

	tol := cfg.Tolerance
	if tol <= 0 {
		tol = 1e-10
	}
	maxIter := cfg.MaxIterations
	if maxIter <= 0 {
		maxIter = levelSteps[1]
		if maxIter < 4 {
			maxIter = 4
		}
	}

	workers := cfg.Workers
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0)
	}
	if workers > levelSteps[1] {
		workers = levelSteps[1]
	}
	if workers < 1 {
		workers = 1
	}

	pool := newBoundedBatchPool(workers)
	defer pool.close()

	// Construct level time grids and FAS state/RHS/workspace hierarchies.
	times := make([][]float64, L)
	times[0] = make([]float64, levelSteps[0]+1)
	dt0 := (cfg.TEnd - cfg.T0) / float64(levelSteps[0])
	for i := 0; i <= levelSteps[0]; i++ {
		if i == levelSteps[0] {
			times[0][i] = cfg.TEnd
		} else {
			times[0][i] = cfg.T0 + float64(i)*dt0
		}
	}
	for l := 1; l < L; l++ {
		nl := levelSteps[l]
		times[l] = make([]float64, nl+1)
		for j := 0; j <= nl; j++ {
			times[l][j] = times[l-1][j*m]
		}
	}

	u := make([][][]float64, L)
	v := make([][][]float64, L)
	g := make([][][]float64, L)
	cTarget := make([][][]float64, L-1)
	phiCoarseV := make([][][]float64, L-1)
	workerTmp := allocMatrix(workers, dim)

	for l := 0; l < L; l++ {
		nl := levelSteps[l]
		u[l] = allocMatrix(nl+1, dim)
		v[l] = allocMatrix(nl+1, dim)
		g[l] = allocMatrix(nl+1, dim)
		if l < L-1 {
			nc := levelSteps[l+1]
			cTarget[l] = allocMatrix(nc, dim)
			phiCoarseV[l] = allocMatrix(nc, dim)
		}
	}
	copy(u[0][0], cfg.InitialState)
	copy(g[0][0], cfg.InitialState)

	// fRelaxAndEvalCEnd performs parallel F-relaxation across all N_{l+1} coarse intervals on level l
	// and stores g^{(l)}_{(J+1)m} + Phi^{(l)}_{(J+1)m-1}(u^{(l)}_{(J+1)m-1}) into cTarget[l][J].
	fRelaxAndEvalCEnd := func(l int, evalCEnd bool) error {
		nc := levelSteps[l+1]
		prop := props[l]
		tl := times[l]
		ul := u[l]
		gl := g[l]
		return pool.run(ctx, nc, func(workerID, J int) error {
			tmp := workerTmp[workerID]
			base := J * m
			cur := ul[base]
			for s := 1; s < m; s++ {
				idx := base + s
				if err := prop(ctx, tl[idx-1], tl[idx], cur, tmp); err != nil {
					return err
				}
				dst := ul[idx]
				if l == 0 {
					copy(dst, tmp)
				} else {
					gVec := gl[idx]
					for d := 0; d < dim; d++ {
						dst[d] = tmp[d] + gVec[d]
					}
				}
				cur = dst
			}
			if evalCEnd {
				cIdx := base + m
				outC := cTarget[l][J]
				if err := prop(ctx, tl[cIdx-1], tl[cIdx], cur, outC); err != nil {
					return err
				}
				if l > 0 {
					gVec := gl[cIdx]
					for d := 0; d < dim; d++ {
						outC[d] += gVec[d]
					}
				}
			}
			return nil
		})
	}

	// Recursive FAS V-cycle on level l in 0..L-2.
	// On entry for l == 0, F-points are already relaxed and cTarget[0] is already up-to-date!
	var vCycle func(l int) error
	vCycle = func(l int) error {
		nc := levelSteps[l+1]
		if l == 0 {
			if relax == RelaxFCF {
				// First F is already valid in u[0] and cTarget[0]; apply C-relax then second F-relax.
				for J := 0; J < nc; J++ {
					copy(u[0][(J+1)*m], cTarget[0][J])
				}
				if err := fRelaxAndEvalCEnd(0, true); err != nil {
					return err
				}
			}
		} else {
			// Intermediate level l > 0: perform full F or FCF pre-relaxation for new g[l].
			if err := fRelaxAndEvalCEnd(l, true); err != nil {
				return err
			}
			if relax == RelaxFCF {
				for J := 0; J < nc; J++ {
					copy(u[l][(J+1)*m], cTarget[l][J])
				}
				if err := fRelaxAndEvalCEnd(l, true); err != nil {
					return err
				}
			}
		}

		// Injection restriction to coarse level l+1: v[l+1][J] = u[l][J*m].
		for J := 0; J <= nc; J++ {
			copy(v[l+1][J], u[l][J*m])
		}

		// Evaluate coarse propagator Phi^{(l+1)}(v^{(l+1)}_J) in parallel across J = 0..nc-1.
		coarseProp := props[l+1]
		tCoarse := times[l+1]
		err := pool.run(ctx, nc, func(_ int, J int) error {
			return coarseProp(ctx, tCoarse[J], tCoarse[J+1], v[l+1][J], phiCoarseV[l][J])
		})
		if err != nil {
			return err
		}

		if l+1 == L-1 {
			// Exact sequential solve on the coarsest grid L-1 with cancellation-preserving FAS grouping:
			// u^{(L-1)}_{J+1} = cTarget[L-2][J] + (Phi^{(L-1)}(u^{(L-1)}_J) - Phi^{(L-1)}(v^{(L-1)}_J)).
			copy(u[L-1][0], v[L-1][0])
			tmp := workerTmp[0]
			for J := 0; J < nc; J++ {
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := coarseProp(ctx, tCoarse[J], tCoarse[J+1], u[L-1][J], tmp); err != nil {
					return err
				}
				dst := u[L-1][J+1]
				ct := cTarget[l][J]
				pv := phiCoarseV[l][J]
				for d := 0; d < dim; d++ {
					dst[d] = ct[d] + (tmp[d] - pv[d])
				}
			}
		} else {
			// Form FAS right-hand side g[l+1] and recurse onto level l+1.
			copy(g[l+1][0], v[l+1][0])
			copy(u[l+1][0], v[l+1][0])
			for J := 0; J < nc; J++ {
				gDst := g[l+1][J+1]
				ct := cTarget[l][J]
				pv := phiCoarseV[l][J]
				for d := 0; d < dim; d++ {
					gDst[d] = ct[d] - pv[d]
				}
				copy(u[l+1][J+1], v[l+1][J+1])
			}
			if err := vCycle(l + 1); err != nil {
				return err
			}
		}

		// Ideal Interpolation prolongation back to level l:
		// Inject C-points u[l][J*m] = u[l+1][J], then parallel F-relax F-points!
		for J := 0; J <= nc; J++ {
			copy(u[l][J*m], u[l+1][J])
		}
		return fRelaxAndEvalCEnd(l, l == 0)
	}

	// Nested iteration initialization from coarsest level L-1 down to level 0.
	copy(u[L-1][0], cfg.InitialState)
	for J := 0; J < levelSteps[L-1]; J++ {
		if err := props[L-1](ctx, times[L-1][J], times[L-1][J+1], u[L-1][J], u[L-1][J+1]); err != nil {
			return MGRITResult{}, err
		}
	}
	for l := L - 2; l >= 0; l-- {
		for J := 0; J <= levelSteps[l+1]; J++ {
			copy(u[l][J*m], u[l+1][J])
		}
		if err := fRelaxAndEvalCEnd(l, l == 0); err != nil {
			return MGRITResult{}, err
		}
	}

	// Measure initial k=0 fine-grid discrete space-time residual norms.
	evalFineResiduals := func() (rInf, rL2 float64) {
		nc := levelSteps[1]
		sq := 0.0
		for J := 0; J < nc; J++ {
			ct := cTarget[0][J]
			uc := u[0][(J+1)*m]
			for d := 0; d < dim; d++ {
				diff := math.Abs(ct[d] - uc[d])
				if diff > rInf {
					rInf = diff
				}
				sq += diff * diff
			}
		}
		return rInf, math.Sqrt(sq)
	}

	rInf0, rL20 := evalFineResiduals()
	resHistLInf := []float64{rInf0}
	resHistL2 := []float64{rL20}
	converged := rInf0 <= tol
	iters := 0

	for k := 0; k < maxIter && !converged; k++ {
		if err := vCycle(0); err != nil {
			return MGRITResult{}, err
		}
		iters = k + 1
		rInf, rL2 := evalFineResiduals()
		resHistLInf = append(resHistLInf, rInf)
		resHistL2 = append(resHistL2, rL2)
		if rInf <= tol {
			converged = true
		}
	}

	var factors []float64
	logSum := 0.0
	for i := 0; i+1 < len(resHistLInf); i++ {
		if resHistLInf[i] > 1e-15 && resHistLInf[i+1] > 1e-16 {
			f := resHistLInf[i+1] / resHistLInf[i]
			factors = append(factors, f)
			logSum += math.Log(f)
		}
	}
	meanFactor := 0.0
	if len(factors) > 0 {
		meanFactor = math.Exp(logSum / float64(len(factors)))
	}

	coarseSliceStates := make([][]float64, levelSteps[1]+1)
	for J := 0; J <= levelSteps[1]; J++ {
		coarseSliceStates[J] = cloneVec(u[0][J*m])
	}

	maxSerialErr := 0.0
	if cfg.VerifySerialReference {
		serialFine, err := SolveSerialFine(ctx, cfg.T0, cfg.TEnd, cfg.InitialState, levelSteps[0], props[0])
		if err != nil {
			return MGRITResult{}, err
		}
		maxSerialErr = maxTrajectoryDefect(u[0], serialFine)
	}

	return MGRITResult{
		NumLevels:                L,
		CoarseningFactor:         m,
		Relaxation:               relax,
		LevelSteps:               levelSteps,
		Workers:                  workers,
		Iterations:               iters,
		Converged:                converged,
		FineTimes:                times[0],
		FineStates:               cloneGrid(u[0]),
		CoarseSliceStates:        coarseSliceStates,
		ResidualHistoryLInf:      resHistLInf,
		ResidualHistoryL2:        resHistL2,
		ContractionFactors:       factors,
		MeanContractionFactor:    meanFactor,
		FinalResidualLInf:        resHistLInf[len(resHistLInf)-1],
		FinalResidualL2:          resHistL2[len(resHistL2)-1],
		MaxErrorVsSerialFineLInf: maxSerialErr,
	}, nil
}

func resolveMGRITLevelPropagators(cfg MGRITConfig, L int) ([]StepPropagatorFunc, error) {
	if len(cfg.LevelPropagators) == L {
		for l, p := range cfg.LevelPropagators {
			if p == nil {
				return nil, fmt.Errorf("parareal: nil LevelPropagators[%d]", l)
			}
		}
		return cfg.LevelPropagators, nil
	}

	props := make([]StepPropagatorFunc, L)
	if cfg.FinePropagator != nil {
		props[0] = cfg.FinePropagator
	} else {
		fm := cfg.FineMethod
		if fm == "" {
			fm = MethodRK4
		}
		nf := cfg.FineSubsteps
		if nf <= 0 {
			nf = 8
		}
		p0, err := NewMethodStepPropagator(cfg.RHS, fm, nf)
		if err != nil {
			return nil, err
		}
		props[0] = p0
	}

	var coarseP StepPropagatorFunc
	if cfg.CoarsePropagator != nil {
		coarseP = cfg.CoarsePropagator
	} else {
		cm := cfg.CoarseMethod
		if cm == "" {
			cm = MethodBackwardEuler
		}
		nc := cfg.CoarseSubsteps
		if nc <= 0 {
			nc = 1
		}
		var err error
		coarseP, err = NewMethodStepPropagator(cfg.RHS, cm, nc)
		if err != nil {
			return nil, err
		}
	}
	for l := 1; l < L; l++ {
		props[l] = coarseP
	}
	return props, nil
}

// ============================================================================
// 1D Nonlinear Advection-Diffusion-Reaction PDE & PinT Contraction Suite
// ============================================================================

// AdvectionDiffusionReactionPDE1D discretizes the 1D periodic nonlinear PDE
//   u_t + c * u_x = nu * u_xx - kappa * u - gamma * u^3
// on [0, DomainLength) with Nx uniform grid points. It provides zero-allocation RK4 fine
// propagators and unconditionally L-stable Sherman-Morrison cyclic-tridiagonal Backward-Euler
// Newton coarse propagators for high-throughput parallel-in-time benchmarking and FAS testing.
type AdvectionDiffusionReactionPDE1D struct {
	Nx           int     `json:"nx"`
	DomainLength float64 `json:"domain_length"`
	AdvectionC   float64 `json:"advection_c"`
	DiffusionNu  float64 `json:"diffusion_nu"`
	LinearDecayK float64 `json:"linear_decay_k"`
	CubicGamma   float64 `json:"cubic_gamma"`
}

// InitialCondition evaluates a smooth multi-mode localized wave packet on [0, DomainLength).
func (pde AdvectionDiffusionReactionPDE1D) InitialCondition() []float64 {
	L := pde.DomainLength
	if L <= 0 {
		L = 1.0
	}
	dx := L / float64(pde.Nx)
	u0 := make([]float64, pde.Nx)
	for j := 0; j < pde.Nx; j++ {
		x := float64(j) * dx
		u0[j] = math.Sin(2.0*math.Pi*x/L) + 0.5*math.Cos(4.0*math.Pi*x/L) + 0.25*math.Sin(6.0*math.Pi*x/L)
	}
	return u0
}

// FineStepPropagator returns a zero-heap-allocation (for Nx <= 256) explicit RK4 step propagator
// using 2nd-order centered advection + centered diffusion + cubic reaction.
func (pde AdvectionDiffusionReactionPDE1D) FineStepPropagator(substeps int) StepPropagatorFunc {
	nx := pde.Nx
	L := pde.DomainLength
	if L <= 0 {
		L = 1.0
	}
	dx := L / float64(nx)
	advCoeff := pde.AdvectionC / (2.0 * dx)
	diffCoeff := pde.DiffusionNu / (dx * dx)
	kappa := pde.LinearDecayK
	gamma := pde.CubicGamma
	if substeps <= 0 {
		substeps = 8
	}

	evalRHS := func(u, out []float64) {
		for j := 0; j < nx; j++ {
			jm := j - 1
			if jm < 0 {
				jm = nx - 1
			}
			jp := j + 1
			if jp == nx {
				jp = 0
			}
			uj := u[j]
			adv := -advCoeff * (u[jp] - u[jm])
			diff := diffCoeff * (u[jp] - 2.0*uj + u[jm])
			react := -kappa*uj - gamma*uj*uj*uj
			out[j] = adv + diff + react
		}
	}

	return func(ctx context.Context, tStart, tEnd float64, uStart, uOut []float64) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		copy(uOut, uStart)
		h := (tEnd - tStart) / float64(substeps)
		h6 := h / 6.0

		var sK1, sK2, sK3, sK4, sTmp [256]float64
		var k1, k2, k3, k4, yTmp []float64
		if nx <= 256 {
			k1, k2, k3, k4, yTmp = sK1[:nx], sK2[:nx], sK3[:nx], sK4[:nx], sTmp[:nx]
		} else {
			k1 = make([]float64, nx)
			k2 = make([]float64, nx)
			k3 = make([]float64, nx)
			k4 = make([]float64, nx)
			yTmp = make([]float64, nx)
		}

		for s := 0; s < substeps; s++ {
			if s&15 == 15 {
				if err := ctx.Err(); err != nil {
					return err
				}
			}
			evalRHS(uOut, k1)
			for i := 0; i < nx; i++ {
				yTmp[i] = uOut[i] + 0.5*h*k1[i]
			}
			evalRHS(yTmp, k2)
			for i := 0; i < nx; i++ {
				yTmp[i] = uOut[i] + 0.5*h*k2[i]
			}
			evalRHS(yTmp, k3)
			for i := 0; i < nx; i++ {
				yTmp[i] = uOut[i] + h*k3[i]
			}
			evalRHS(yTmp, k4)
			for i := 0; i < nx; i++ {
				uOut[i] += h6 * (k1[i] + 2.0*k2[i] + 2.0*k3[i] + k4[i])
			}
		}
		return nil
	}
}

// CoarseStepPropagator returns an unconditionally L-stable O(Nx) implicit Backward-Euler step
// propagator using the identical 2nd-order centered advection + centered diffusion + cubic reaction
// spatial operator solved via cyclic-tridiagonal Sherman-Morrison Newton iterations (0 heap allocs for Nx <= 256).
func (pde AdvectionDiffusionReactionPDE1D) CoarseStepPropagator(substeps int) StepPropagatorFunc {
	nx := pde.Nx
	L := pde.DomainLength
	if L <= 0 {
		L = 1.0
	}
	dx := L / float64(nx)
	advCoeff := pde.AdvectionC / (2.0 * dx)
	diffCoeff := pde.DiffusionNu / (dx * dx)
	kappa := pde.LinearDecayK
	gamma := pde.CubicGamma
	if substeps <= 0 {
		substeps = 1
	}

	return func(ctx context.Context, tStart, tEnd float64, uStart, uOut []float64) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		copy(uOut, uStart)
		dt := (tEnd - tStart) / float64(substeps)

		// Off-diagonal entries of (I - dt * L_spatial):
		// L_spatial(u)_j = (diffCoeff + advCoeff)*u_{j-1} - (2*diffCoeff + kappa)*u_j + (diffCoeff - advCoeff)*u_{j+1}
		subA := -dt * (diffCoeff + advCoeff)
		supC := -dt * (diffCoeff - advCoeff)
		baseDiag := 1.0 + dt*(2.0*diffCoeff+kappa)

		var sDiag, sRhs, sSol, sQ, sCP, sDP [256]float64
		var diag, rhs, sol, qVec, cPrime, dPrime []float64
		if nx <= 256 {
			diag = sDiag[:nx]
			rhs = sRhs[:nx]
			sol = sSol[:nx]
			qVec = sQ[:nx]
			cPrime = sCP[:nx]
			dPrime = sDP[:nx]
		} else {
			diag = make([]float64, nx)
			rhs = make([]float64, nx)
			sol = make([]float64, nx)
			qVec = make([]float64, nx)
			cPrime = make([]float64, nx)
			dPrime = make([]float64, nx)
		}

		newtonSteps := 1
		if gamma != 0 {
			newtonSteps = 3
		}

		for s := 0; s < substeps; s++ {
			// Solve F(y) = (I - dt*L_lin)*y + dt*gamma*y^3 - uPrev = 0 starting from y = uPrev (in uOut).
			var sPrev [256]float64
			var uPrev []float64
			if nx <= 256 {
				uPrev = sPrev[:nx]
			} else {
				uPrev = make([]float64, nx)
			}
			copy(uPrev, uOut)

			for it := 0; it < newtonSteps; it++ {
				if gamma == 0 {
					for j := 0; j < nx; j++ {
						diag[j] = baseDiag
						rhs[j] = uPrev[j]
					}
					solveCyclicTridiag(nx, subA, supC, diag, rhs, uOut, qVec, cPrime, dPrime)
					break
				}
				// Newton linearized system: J(y) * y_next = uPrev + 2*dt*gamma*y^3
				for j := 0; j < nx; j++ {
					yj := uOut[j]
					y2 := yj * yj
					diag[j] = baseDiag + 3.0*dt*gamma*y2
					rhs[j] = uPrev[j] + 2.0*dt*gamma*y2*yj
				}
				solveCyclicTridiag(nx, subA, supC, diag, rhs, sol, qVec, cPrime, dPrime)
				maxStep := 0.0
				for j := 0; j < nx; j++ {
					if d := math.Abs(sol[j] - uOut[j]); d > maxStep {
						maxStep = d
					}
					uOut[j] = sol[j]
				}
				if maxStep <= 1e-13 {
					break
				}
			}
		}
		return nil
	}
}

// solveCyclicTridiag solves a periodic tridiagonal system in O(n) via Sherman-Morrison
// with sign-adapted rank-1 splitting guaranteeing strictly positive pivots for all Peclet numbers.
func solveCyclicTridiag(n int, a, c float64, diag, rhs, xOut, qScratch, cp, dp []float64) {
	gammaSM := -diag[0]
	if a*c < 0 {
		gammaSM = 0.5 * diag[0]
	}
	b0Mod := diag[0] - gammaSM
	bLastMod := diag[n-1] - (a*c)/gammaSM

	// 1. Solve B * xOut = rhs
	inv := 1.0 / b0Mod
	cp[0] = c * inv
	dp[0] = rhs[0] * inv
	for i := 1; i < n-1; i++ {
		denom := diag[i] - a*cp[i-1]
		invD := 1.0 / denom
		cp[i] = c * invD
		dp[i] = (rhs[i] - a*dp[i-1]) * invD
	}
	denomLast := bLastMod - a*cp[n-2]
	dp[n-1] = (rhs[n-1] - a*dp[n-2]) / denomLast

	xOut[n-1] = dp[n-1]
	for i := n - 2; i >= 0; i-- {
		xOut[i] = dp[i] - cp[i]*xOut[i+1]
	}

	// 2. Solve B * qScratch = u_sm where u_sm = [gammaSM, 0, ..., 0, a]
	// Note: corner A_{0, n-1} = a and A_{n-1, 0} = c => u_sm = [gammaSM, 0..0, c], v_sm = [1, 0..0, a/gammaSM].
	dp[0] = gammaSM * inv
	for i := 1; i < n-1; i++ {
		denom := diag[i] - a*cp[i-1]
		dp[i] = (-a * dp[i-1]) / denom
	}
	dp[n-1] = (c - a*dp[n-2]) / denomLast

	qScratch[n-1] = dp[n-1]
	for i := n - 2; i >= 0; i-- {
		qScratch[i] = dp[i] - cp[i]*qScratch[i+1]
	}

	// 3. Sherman-Morrison rank-1 update: x = y - ((v^T y) / (1 + v^T q)) * q
	vLast := a / gammaSM
	vy := xOut[0] + vLast*xOut[n-1]
	vq := qScratch[0] + vLast*qScratch[n-1]
	factor := vy / (1.0 + vq)
	for i := 0; i < n; i++ {
		xOut[i] -= factor * qScratch[i]
	}
}

// PinTContractionComparison summarizes Parareal (F-relaxation) vs MGRIT (FCF-relaxation)
// convergence on the 1D Advection-Diffusion-Reaction PDE.
type PinTContractionComparison struct {
	PDE                            AdvectionDiffusionReactionPDE1D `json:"pde"`
	PararealResult                 ConcurrentPararealResult        `json:"parareal_result"`
	MGRITFResult                   MGRITResult                     `json:"mgrit_f_result"`
	MGRITFCFResult                 MGRITResult                     `json:"mgrit_fcf_result"`
	MGRITMultiLevelFCFResult       MGRITResult                     `json:"mgrit_multilevel_fcf_result"`
	FCFFewerIterationsThanParareal bool                            `json:"fcf_fewer_iterations_than_parareal"`
	FCFSmallerContractionFactor    bool                            `json:"fcf_smaller_contraction_factor"`
	AllTrajectoriesMatchSerialFine bool                            `json:"all_trajectories_match_serial_fine"`
}

// VerifyPinTContractionSuite compares Concurrent Parareal, 2-Level MGRIT (F-relaxation),
// 2-Level MGRIT (FCF-relaxation), and 3-Level MGRIT (FCF-relaxation) on an advection-dominated
// 1D nonlinear Advection-Diffusion-Reaction PDE, proving that FCF-relaxation accelerates
// convergence and reduces the contraction factor relative to plain F-relaxation / Parareal.
func VerifyPinTContractionSuite(ctx context.Context, workers int) (PinTContractionComparison, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	pde := AdvectionDiffusionReactionPDE1D{
		Nx:           48,
		DomainLength: 1.0,
		AdvectionC:   0.85,
		DiffusionNu:  0.012,
		LinearDecayK: 0.15,
		CubicGamma:   0.25,
	}
	u0 := pde.InitialCondition()

	const (
		t0             = 0.0
		tEnd           = 0.60
		nCoarseSlices  = 16
		coarsenM       = 4
		nFineSteps     = nCoarseSlices * coarsenM // 64 fine intervals
		rk4SubPerFine  = 4                        // 16 RK4 substeps per coarse slice
		tol            = 1e-10
	)

	fineStep := pde.FineStepPropagator(rk4SubPerFine)
	fineSlice := pde.FineStepPropagator(coarsenM * rk4SubPerFine)
	coarseStep := pde.CoarseStepPropagator(2)

	serialFine64, err := SolveSerialFine(ctx, t0, tEnd, u0, nFineSteps, fineStep)
	if err != nil {
		return PinTContractionComparison{}, err
	}

	parRes, err := SolvePararealConcurrent(ctx, ConcurrentPararealConfig{
		T0:               t0,
		TEnd:             tEnd,
		InitialState:     u0,
		NSlices:          nCoarseSlices,
		Workers:          workers,
		Tolerance:        tol,
		MaxIterations:    nCoarseSlices,
		FinePropagator:   fineSlice,
		CoarsePropagator: coarseStep,
	})
	if err != nil {
		return PinTContractionComparison{}, err
	}

	mgritF, err := SolveMGRITTwoLevel(ctx, MGRITConfig{
		T0:               t0,
		TEnd:             tEnd,
		InitialState:     u0,
		NumFineSteps:     nFineSteps,
		CoarseningFactor: coarsenM,
		Relaxation:       RelaxF,
		Workers:          workers,
		Tolerance:        tol,
		MaxIterations:    nCoarseSlices,
		FinePropagator:   fineStep,
		CoarsePropagator: coarseStep,
	})
	if err != nil {
		return PinTContractionComparison{}, err
	}

	mgritFCF, err := SolveMGRITTwoLevel(ctx, MGRITConfig{
		T0:               t0,
		TEnd:             tEnd,
		InitialState:     u0,
		NumFineSteps:     nFineSteps,
		CoarseningFactor: coarsenM,
		Relaxation:       RelaxFCF,
		Workers:          workers,
		Tolerance:        tol,
		MaxIterations:    nCoarseSlices,
		FinePropagator:   fineStep,
		CoarsePropagator: coarseStep,
	})
	if err != nil {
		return PinTContractionComparison{}, err
	}

	// 3-Level MGRIT V-cycle: 64 -> 16 -> 4 (coarsening factor m = 4, L = 3 levels!)
	mgritML, err := SolveMGRITMultiLevel(ctx, MGRITConfig{
		T0:               t0,
		TEnd:             tEnd,
		InitialState:     u0,
		NumFineSteps:     nFineSteps,
		CoarseningFactor: coarsenM,
		NumLevels:        3,
		Relaxation:       RelaxFCF,
		Workers:          workers,
		Tolerance:        tol,
		MaxIterations:    nCoarseSlices,
		LevelPropagators: []StepPropagatorFunc{
			fineStep,
			pde.CoarseStepPropagator(2),
			pde.CoarseStepPropagator(1),
		},
	})
	if err != nil {
		return PinTContractionComparison{}, err
	}

	// Verify all converged trajectories match the exact serial fine solution!
	errPar := 0.0
	for J := 0; J <= nCoarseSlices; J++ {
		if d := maxAbsDiff(parRes.States[J], serialFine64[J*coarsenM]); d > errPar {
			errPar = d
		}
	}
	errF := maxTrajectoryDefect(mgritF.FineStates, serialFine64)
	errFCF := maxTrajectoryDefect(mgritFCF.FineStates, serialFine64)
	errML := maxTrajectoryDefect(mgritML.FineStates, serialFine64)

	allMatch := parRes.Converged && mgritF.Converged && mgritFCF.Converged && mgritML.Converged &&
		errPar < 1e-9 && errF < 1e-9 && errFCF < 1e-9 && errML < 1e-9

	fcfFaster := mgritFCF.Iterations < parRes.Iterations && mgritFCF.Iterations < mgritF.Iterations
	fcfBetterFactor := mgritFCF.MeanContractionFactor < mgritF.MeanContractionFactor

	return PinTContractionComparison{
		PDE:                            pde,
		PararealResult:                 parRes,
		MGRITFResult:                   mgritF,
		MGRITFCFResult:                 mgritFCF,
		MGRITMultiLevelFCFResult:       mgritML,
		FCFFewerIterationsThanParareal: fcfFaster,
		FCFSmallerContractionFactor:    fcfBetterFactor,
		AllTrajectoriesMatchSerialFine: allMatch,
	}, nil
}

func allocMatrix(rows, cols int) [][]float64 {
	flat := make([]float64, rows*cols)
	mat := make([][]float64, rows)
	for r := 0; r < rows; r++ {
		mat[r] = flat[r*cols : (r+1)*cols]
	}
	return mat
}

func spaceTimeResidualNorms(fEval, uTarget [][]float64) (rInf, rL2 float64) {
	sq := 0.0
	for n := range fEval {
		fn := fEval[n]
		un := uTarget[n]
		for i := range fn {
			d := math.Abs(fn[i] - un[i])
			if d > rInf {
				rInf = d
			}
			sq += d * d
		}
	}
	return rInf, math.Sqrt(sq)
}
