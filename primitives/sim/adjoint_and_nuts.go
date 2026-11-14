package sim

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"sync"
)

var (
	// ErrInvalidAdjointConfig indicates invalid ODE state/parameter dimensions, horizon, or callbacks.
	ErrInvalidAdjointConfig = errors.New("sim: invalid Pontryagin ODE adjoint configuration")
	// ErrInvalidMCMCConfig indicates invalid NUTS/HMC chain, sample, or log-density configuration.
	ErrInvalidMCMCConfig = errors.New("sim: invalid NUTS/HMC sampler configuration")
)

// ============================================================================
// 6. Checkpointed Pontryagin Continuous-Time Adjoint ODE Sensitivity
// ============================================================================

// ODEObservation specifies a discrete observation at StepIndex in {1..Steps} contributing
// 0.5 * sum_i Weights[i] * (x[i] - Observed[i])^2 to the trajectory objective.
type ODEObservation struct {
	StepIndex int       `json:"step_index"`
	Observed  []float64 `json:"observed"`
	Weights   []float64 `json:"weights,omitempty"`
}

// ODEAdjointConfig configures O(sqrt(N))-checkpointed RK4 / Hager-Pontryagin adjoint sensitivity
// for dx/dt = RHS(t, x, theta) over [T0, T1].
type ODEAdjointConfig struct {
	T0              float64                                                `json:"t0"`
	T1              float64                                                `json:"t1"`
	Steps           int                                                    `json:"steps"`
	InitialState    []float64                                              `json:"initial_state"`
	Theta           []float64                                              `json:"theta"`
	CheckpointEvery int                                                    `json:"checkpoint_every,omitempty"` // defaults to ceil(sqrt(Steps))
	DiffStep        float64                                                `json:"diff_step,omitempty"`        // FD fallback step if JacobianX/JacobianTheta omitted
	Observations    []ODEObservation                                       `json:"observations,omitempty"`
	RHS             func(t float64, x, theta []float64) ([]float64, error) `json:"-"`
	// Optional analytical state Jacobian df/dx [dimX][dimX] and parameter Jacobian df/dtheta [dimX][dimTheta].
	// When nil, central finite differences of RHS are used automatically.
	JacobianX     func(t float64, x, theta []float64) ([][]float64, error) `json:"-"`
	JacobianTheta func(t float64, x, theta []float64) ([][]float64, error) `json:"-"`
	// Optional smooth terminal objective Phi(x(T1)) returning (loss, dPhi/dx).
	TerminalLoss func(xFinal []float64) (float64, []float64, error) `json:"-"`
}

// ODEAdjointResult reports the forward terminal state, scalar objective loss, initial-state
// costate lambda(T0) = dL/dx(T0), parameter gradient dL/dtheta, and checkpoint memory metrics.
type ODEAdjointResult struct {
	Loss               float64   `json:"loss"`
	GradTheta          []float64 `json:"grad_theta"`
	InitialCostate     []float64 `json:"initial_costate"` // lambda(T0) = dL/dx0
	FinalState         []float64 `json:"final_state"`
	Steps              int       `json:"steps"`
	CheckpointInterval int       `json:"checkpoint_interval"`
	CheckpointsStored  int       `json:"checkpoints_stored"`
	MaxSegmentBuffer   int       `json:"max_segment_buffer"`
}

type rk4StageRecord struct {
	t                  float64
	y1, y2, y3, y4     []float64
	xNext              []float64
}

// SolveODEAdjointSensitivity computes exact O(h^4) Hager-Pontryagin costates and parameter
// gradients dL/dtheta for dx/dt = f(t, x, theta) using O(sqrt(N)) forward state checkpointing:
//
//   - Forward sweep stores only coarse checkpoints every B = ceil(sqrt(N)) steps.
//   - Backward sweep reconstructs at most B local states per segment, propagates costate
//     dot(lambda) = -(df/dx)^T lambda with discrete observation jumps, and accumulates
//     dL/dtheta = integral_{T0}^{T1} (df/dtheta)^T lambda dt.
func SolveODEAdjointSensitivity(ctx context.Context, cfg ODEAdjointConfig) (*ODEAdjointResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	dimX := len(cfg.InitialState)
	dimP := len(cfg.Theta)
	if dimX == 0 || dimP == 0 || cfg.Steps <= 0 || cfg.RHS == nil || !(cfg.T1 > cfg.T0) {
		return nil, ErrInvalidAdjointConfig
	}
	for _, v := range cfg.InitialState {
		if !checkFiniteFloat(v) {
			return nil, ErrNonFiniteValue
		}
	}
	for _, v := range cfg.Theta {
		if !checkFiniteFloat(v) {
			return nil, ErrNonFiniteValue
		}
	}
	if cfg.TerminalLoss == nil && len(cfg.Observations) == 0 {
		return nil, fmt.Errorf("%w: at least one of TerminalLoss or Observations must be provided", ErrInvalidAdjointConfig)
	}

	obsByStep := make(map[int][]ODEObservation)
	for _, obs := range cfg.Observations {
		if obs.StepIndex < 0 || obs.StepIndex > cfg.Steps || len(obs.Observed) != dimX {
			return nil, ErrInvalidAdjointConfig
		}
		if len(obs.Weights) > 0 && len(obs.Weights) != dimX {
			return nil, ErrInvalidAdjointConfig
		}
		obsByStep[obs.StepIndex] = append(obsByStep[obs.StepIndex], obs)
	}

	N := cfg.Steps
	h := (cfg.T1 - cfg.T0) / float64(N)
	blockSize := cfg.CheckpointEvery
	if blockSize <= 0 {
		blockSize = int(math.Ceil(math.Sqrt(float64(N))))
		if blockSize < 1 {
			blockSize = 1
		}
	}
	diffEps := cfg.DiffStep
	if diffEps <= 0 {
		diffEps = 1e-6
	}

	evalRK4Step := func(t float64, x []float64) (rk4StageRecord, error) {
		k1, err := cfg.RHS(t, x, cfg.Theta)
		if err != nil {
			return rk4StageRecord{}, err
		}
		if len(k1) != dimX {
			return rk4StageRecord{}, ErrInvalidAdjointConfig
		}
		y2 := make([]float64, dimX)
		for i := 0; i < dimX; i++ {
			y2[i] = x[i] + 0.5*h*k1[i]
		}
		k2, err := cfg.RHS(t+0.5*h, y2, cfg.Theta)
		if err != nil {
			return rk4StageRecord{}, err
		}
		y3 := make([]float64, dimX)
		for i := 0; i < dimX; i++ {
			y3[i] = x[i] + 0.5*h*k2[i]
		}
		k3, err := cfg.RHS(t+0.5*h, y3, cfg.Theta)
		if err != nil {
			return rk4StageRecord{}, err
		}
		y4 := make([]float64, dimX)
		for i := 0; i < dimX; i++ {
			y4[i] = x[i] + h*k3[i]
		}
		k4, err := cfg.RHS(t+h, y4, cfg.Theta)
		if err != nil {
			return rk4StageRecord{}, err
		}
		xNext := make([]float64, dimX)
		for i := 0; i < dimX; i++ {
			v := x[i] + (h/6.0)*(k1[i]+2.0*k2[i]+2.0*k3[i]+k4[i])
			if !checkFiniteFloat(v) {
				return rk4StageRecord{}, ErrNonFiniteValue
			}
			xNext[i] = v
		}
		y1 := make([]float64, dimX)
		copy(y1, x)
		return rk4StageRecord{
			t:     t,
			y1:    y1,
			y2:    y2,
			y3:    y3,
			y4:    y4,
			xNext: xNext,
		}, nil
	}

	evalObsLossAndGrad := func(stepIdx int, state []float64) (float64, []float64) {
		list := obsByStep[stepIdx]
		if len(list) == 0 {
			return 0, nil
		}
		var loss float64
		gx := make([]float64, dimX)
		for _, ob := range list {
			for i := 0; i < dimX; i++ {
				w := 1.0
				if len(ob.Weights) == dimX {
					w = ob.Weights[i]
				}
				diff := state[i] - ob.Observed[i]
				loss += 0.5 * w * diff * diff
				gx[i] += w * diff
			}
		}
		return loss, gx
	}

	// 1. Checkpointed Forward Pass: store only O(N / blockSize) = O(sqrt(N)) coarse checkpoints!
	numBlocks := (N + blockSize - 1) / blockSize
	checkpoints := make([][]float64, 0, numBlocks)
	xCur := make([]float64, dimX)
	copy(xCur, cfg.InitialState)

	totalLoss := 0.0
	if l0, _ := evalObsLossAndGrad(0, xCur); l0 != 0 {
		totalLoss += l0
	}

	for k := 0; k < N; k++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if k%blockSize == 0 {
			cp := make([]float64, dimX)
			copy(cp, xCur)
			checkpoints = append(checkpoints, cp)
		}
		t := cfg.T0 + float64(k)*h
		rec, err := evalRK4Step(t, xCur)
		if err != nil {
			return nil, err
		}
		xCur = rec.xNext
		if lk, _ := evalObsLossAndGrad(k+1, xCur); lk != 0 {
			totalLoss += lk
		}
	}

	lambda := make([]float64, dimX)
	if cfg.TerminalLoss != nil {
		termL, termGrad, err := cfg.TerminalLoss(xCur)
		if err != nil {
			return nil, err
		}
		if len(termGrad) != dimX || !checkFiniteFloat(termL) {
			return nil, ErrInvalidAdjointConfig
		}
		totalLoss += termL
		for i := 0; i < dimX; i++ {
			lambda[i] += termGrad[i]
		}
	}
	if _, obsGradN := evalObsLossAndGrad(N, xCur); obsGradN != nil {
		for i := 0; i < dimX; i++ {
			lambda[i] += obsGradN[i]
		}
	}

	evalJacX := func(t float64, x []float64) ([][]float64, error) {
		if cfg.JacobianX != nil {
			return cfg.JacobianX(t, x, cfg.Theta)
		}
		J := make([][]float64, dimX)
		for i := 0; i < dimX; i++ {
			J[i] = make([]float64, dimX)
		}
		xp := make([]float64, dimX)
		copy(xp, x)
		for j := 0; j < dimX; j++ {
			orig := xp[j]
			step := diffEps * math.Max(1.0, math.Abs(orig))
			xp[j] = orig + step
			fp, err := cfg.RHS(t, xp, cfg.Theta)
			if err != nil {
				return nil, err
			}
			xp[j] = orig - step
			fm, err := cfg.RHS(t, xp, cfg.Theta)
			if err != nil {
				return nil, err
			}
			xp[j] = orig
			inv := 1.0 / (2.0 * step)
			for i := 0; i < dimX; i++ {
				J[i][j] = (fp[i] - fm[i]) * inv
			}
		}
		return J, nil
	}

	evalJacTheta := func(t float64, x []float64) ([][]float64, error) {
		if cfg.JacobianTheta != nil {
			return cfg.JacobianTheta(t, x, cfg.Theta)
		}
		J := make([][]float64, dimX)
		for i := 0; i < dimX; i++ {
			J[i] = make([]float64, dimP)
		}
		tp := make([]float64, dimP)
		copy(tp, cfg.Theta)
		for j := 0; j < dimP; j++ {
			orig := tp[j]
			step := diffEps * math.Max(1.0, math.Abs(orig))
			tp[j] = orig + step
			fp, err := cfg.RHS(t, x, tp)
			if err != nil {
				return nil, err
			}
			tp[j] = orig - step
			fm, err := cfg.RHS(t, x, tp)
			if err != nil {
				return nil, err
			}
			tp[j] = orig
			inv := 1.0 / (2.0 * step)
			for i := 0; i < dimX; i++ {
				J[i][j] = (fp[i] - fm[i]) * inv
			}
		}
		return J, nil
	}

	matTransposeVec := func(M [][]float64, v []float64, cols int) []float64 {
		out := make([]float64, cols)
		for j := 0; j < cols; j++ {
			s := 0.0
			for i := 0; i < dimX; i++ {
				s += M[i][j] * v[i]
			}
			out[j] = s
		}
		return out
	}

	// 2. Checkpointed Backward Pontryagin Sweep
	gradTheta := make([]float64, dimP)
	maxSegLen := 0

	for blk := numBlocks - 1; blk >= 0; blk-- {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		kStart := blk * blockSize
		kEnd := kStart + blockSize
		if kEnd > N {
			kEnd = N
		}
		segLen := kEnd - kStart
		if segLen > maxSegLen {
			maxSegLen = segLen
		}

		// Reconstruct forward RK4 stages strictly inside segment [kStart, kEnd)
		segRecords := make([]rk4StageRecord, segLen)
		xSeg := make([]float64, dimX)
		copy(xSeg, checkpoints[blk])
		for offset := 0; offset < segLen; offset++ {
			k := kStart + offset
			t := cfg.T0 + float64(k)*h
			rec, err := evalRK4Step(t, xSeg)
			if err != nil {
				return nil, err
			}
			segRecords[offset] = rec
			xSeg = rec.xNext
		}

		// Step backward from kEnd-1 down to kStart
		for offset := segLen - 1; offset >= 0; offset-- {
			k := kStart + offset
			rec := segRecords[offset]

			jx1, err := evalJacX(rec.t, rec.y1)
			if err != nil {
				return nil, err
			}
			jx2, err := evalJacX(rec.t+0.5*h, rec.y2)
			if err != nil {
				return nil, err
			}
			jx3, err := evalJacX(rec.t+0.5*h, rec.y3)
			if err != nil {
				return nil, err
			}
			jx4, err := evalJacX(rec.t+h, rec.y4)
			if err != nil {
				return nil, err
			}

			jt1, err := evalJacTheta(rec.t, rec.y1)
			if err != nil {
				return nil, err
			}
			jt2, err := evalJacTheta(rec.t+0.5*h, rec.y2)
			if err != nil {
				return nil, err
			}
			jt3, err := evalJacTheta(rec.t+0.5*h, rec.y3)
			if err != nil {
				return nil, err
			}
			jt4, err := evalJacTheta(rec.t+h, rec.y4)
			if err != nil {
				return nil, err
			}

			// Hager (2000) 4th-order symplectic Runge-Kutta Pontryagin stage costates
			mu4 := make([]float64, dimX)
			for i := 0; i < dimX; i++ {
				mu4[i] = (h / 6.0) * lambda[i]
			}
			jx4Tmu4 := matTransposeVec(jx4, mu4, dimX)

			mu3 := make([]float64, dimX)
			for i := 0; i < dimX; i++ {
				mu3[i] = (h/3.0)*lambda[i] + h*jx4Tmu4[i]
			}
			jx3Tmu3 := matTransposeVec(jx3, mu3, dimX)

			mu2 := make([]float64, dimX)
			for i := 0; i < dimX; i++ {
				mu2[i] = (h/3.0)*lambda[i] + 0.5*h*jx3Tmu3[i]
			}
			jx2Tmu2 := matTransposeVec(jx2, mu2, dimX)

			mu1 := make([]float64, dimX)
			for i := 0; i < dimX; i++ {
				mu1[i] = (h/6.0)*lambda[i] + 0.5*h*jx2Tmu2[i]
			}
			jx1Tmu1 := matTransposeVec(jx1, mu1, dimX)

			for i := 0; i < dimX; i++ {
				lambda[i] += jx1Tmu1[i] + jx2Tmu2[i] + jx3Tmu3[i] + jx4Tmu4[i]
			}

			gt1 := matTransposeVec(jt1, mu1, dimP)
			gt2 := matTransposeVec(jt2, mu2, dimP)
			gt3 := matTransposeVec(jt3, mu3, dimP)
			gt4 := matTransposeVec(jt4, mu4, dimP)
			for j := 0; j < dimP; j++ {
				gradTheta[j] += gt1[j] + gt2[j] + gt3[j] + gt4[j]
			}

			// Add interior observation costate jump at step k (including k == 0 for dL/dx0)
			if _, obsGradK := evalObsLossAndGrad(k, rec.y1); obsGradK != nil {
				for i := 0; i < dimX; i++ {
					lambda[i] += obsGradK[i]
				}
			}
		}
	}

	return &ODEAdjointResult{
		Loss:               totalLoss,
		GradTheta:          gradTheta,
		InitialCostate:     lambda,
		FinalState:         xCur,
		Steps:              N,
		CheckpointInterval: blockSize,
		CheckpointsStored:  len(checkpoints),
		MaxSegmentBuffer:   maxSegLen,
	}, nil
}

// ============================================================================
// 7. Hoffman-Gelman (2014) No-U-Turn Sampler (NUTS) & Hamiltonian Monte Carlo
// ============================================================================

// LogDensityGradFn evaluates unnormalized log posterior ln p(theta) and its gradient d/dtheta ln p(theta).
type LogDensityGradFn func(theta []float64) (logProb float64, grad []float64, err error)

// NUTSConfig configures multi-chain No-U-Turn Sampling with Nesterov dual-averaging step-size
// adaptation and Welford diagonal mass-matrix adaptation.
type NUTSConfig struct {
	InitialTheta    []float64        `json:"initial_theta"`
	NumSamples      int              `json:"num_samples"`                // post-warmup draws per chain (default 500)
	NumWarmup       int              `json:"num_warmup,omitempty"`       // warmup adaptation steps per chain (default 400)
	NumChains       int              `json:"num_chains,omitempty"`       // independent chains (default 4)
	TargetAccept    float64          `json:"target_accept,omitempty"`    // target Metropolis acceptance delta (default 0.80)
	InitialStepSize float64          `json:"initial_step_size,omitempty"` // 0 => Hoffman-Gelman Alg. 4 heuristic
	MaxTreeDepth    int              `json:"max_tree_depth,omitempty"`   // max binary doublings (default 10)
	AdaptMassMatrix bool             `json:"adapt_mass_matrix"`          // diagonal metric adaptation during warmup
	MaxConcurrency  int              `json:"max_concurrency,omitempty"`  // parallel chain workers (default NumChains)
	Seed            uint64           `json:"seed,omitempty"`
	LogProbGrad     LogDensityGradFn `json:"-"`
}

// HMCConfig configures fixed-trajectory Hamiltonian Monte Carlo with dual-averaging warmup.
type HMCConfig struct {
	InitialTheta     []float64        `json:"initial_theta"`
	NumSamples       int              `json:"num_samples"`
	NumWarmup        int              `json:"num_warmup,omitempty"`
	NumChains        int              `json:"num_chains,omitempty"`
	NumLeapfrogSteps int              `json:"num_leapfrog_steps,omitempty"` // default 16
	TargetAccept     float64          `json:"target_accept,omitempty"`      // default 0.75
	InitialStepSize  float64          `json:"initial_step_size,omitempty"`
	Seed             uint64           `json:"seed,omitempty"`
	LogProbGrad      LogDensityGradFn `json:"-"`
}

// MCMCResult summarizes multi-chain posterior draws, summary moments/quantiles, Vehtari-Gelman
// Split-Rhat, Geyer Initial Positive Sequence Effective Sample Size (ESS), and sampler diagnostics.
type MCMCResult struct {
	Method               string        `json:"method"` // "nuts" or "hmc"
	Dimension            int           `json:"dimension"`
	NumChains            int           `json:"num_chains"`
	NumWarmup            int           `json:"num_warmup"`
	NumSamplesPerChain   int           `json:"num_samples_per_chain"`
	TotalDraws           int           `json:"total_draws"`
	Chains               [][][]float64 `json:"chains,omitempty"` // [chain][sample][dim]
	PosteriorMean        []float64     `json:"posterior_mean"`
	PosteriorSD          []float64     `json:"posterior_sd"`
	CredibleInterval05   []float64     `json:"credible_interval_05"`
	CredibleInterval50   []float64     `json:"credible_interval_50"`
	CredibleInterval95   []float64     `json:"credible_interval_95"`
	SplitRHat            []float64     `json:"split_rhat"`
	EffectiveSampleSize  []float64     `json:"effective_sample_size"`
	AdaptedStepSizes     []float64     `json:"adapted_step_sizes"`
	InvMassDiag          []float64     `json:"inv_mass_diag"`
	MeanAcceptProb       float64       `json:"mean_accept_prob"`
	MeanTreeDepth        float64       `json:"mean_tree_depth,omitempty"`
	DivergentTransitions int           `json:"divergent_transitions"`
	ConvergedSplitRHat   bool          `json:"converged_split_rhat"` // all SplitRHat < 1.05
}

type mcmcRNG struct {
	state    uint64
	hasSpare bool
	spare    float64
}

func newMCMCRNG(seed uint64) *mcmcRNG {
	if seed == 0 {
		seed = 0xCAFEBABE98765431
	}
	return &mcmcRNG{state: seed}
}

func (r *mcmcRNG) nextUint64() uint64 {
	r.state += 0x9E3779B97F4A7C15
	z := r.state
	z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
	z = (z ^ (z >> 27)) * 0x94D049BB133111EB
	return z ^ (z >> 31)
}

func (r *mcmcRNG) uniformOpen01() float64 {
	u := (float64(r.nextUint64()>>11) + 0.5) / float64(uint64(1)<<53)
	return u
}

func (r *mcmcRNG) stdNormal() float64 {
	if r.hasSpare {
		r.hasSpare = false
		return r.spare
	}
	u1 := r.uniformOpen01()
	u2 := r.uniformOpen01()
	mag := math.Sqrt(-2.0 * math.Log(u1))
	ang := 2.0 * math.Pi * u2
	s, c := math.Sincos(ang)
	r.spare = mag * s
	r.hasSpare = true
	return mag * c
}

func sampleMomentum(rng *mcmcRNG, invMass []float64) []float64 {
	d := len(invMass)
	p := make([]float64, d)
	for i := 0; i < d; i++ {
		// r ~ N(0, M) where M = diag(1 / invMass[i])
		p[i] = rng.stdNormal() / math.Sqrt(invMass[i])
	}
	return p
}

func kineticEnergy(r, invMass []float64) float64 {
	ke := 0.0
	for i := range r {
		ke += invMass[i] * r[i] * r[i]
	}
	return 0.5 * ke
}

func leapfrogStep(theta, r, grad []float64, eps float64, invMass []float64, fn LogDensityGradFn) (thNext, rNext, gNext []float64, logP float64, valid bool) {
	d := len(theta)
	rHalf := make([]float64, d)
	thNext = make([]float64, d)
	for i := 0; i < d; i++ {
		rHalf[i] = r[i] + 0.5*eps*grad[i]
		thNext[i] = theta[i] + eps*invMass[i]*rHalf[i]
		if !checkFiniteFloat(thNext[i]) {
			return nil, nil, nil, math.Inf(-1), false
		}
	}
	lp, g, err := fn(thNext)
	if err != nil || !checkFiniteFloat(lp) || len(g) != d {
		return nil, nil, nil, math.Inf(-1), false
	}
	rNext = make([]float64, d)
	gNext = make([]float64, d)
	for i := 0; i < d; i++ {
		if !checkFiniteFloat(g[i]) {
			return nil, nil, nil, math.Inf(-1), false
		}
		gNext[i] = g[i]
		rNext[i] = rHalf[i] + 0.5*eps*g[i]
	}
	return thNext, rNext, gNext, lp, true
}

// findReasonableEpsilon implements Hoffman & Gelman (2014) Algorithm 4 to initialize step size eps.
func findReasonableEpsilon(theta, grad []float64, logP float64, invMass []float64, rng *mcmcRNG, fn LogDensityGradFn) float64 {
	eps := 1.0
	r0 := sampleMomentum(rng, invMass)
	joint0 := logP - kineticEnergy(r0, invMass)

	_, r1, _, lp1, ok := leapfrogStep(theta, r0, grad, eps, invMass, fn)
	joint1 := math.Inf(-1)
	if ok {
		joint1 = lp1 - kineticEnergy(r1, invMass)
	}
	a := -1.0
	if joint1-joint0 > math.Log(0.5) {
		a = 1.0
	}
	for iter := 0; iter < 40; iter++ {
		ratio := joint1 - joint0
		if a*ratio <= -a*math.Log(2.0) {
			break
		}
		eps = math.Pow(2.0, a) * eps
		if eps < 1e-7 || eps > 1e3 {
			break
		}
		_, rTry, _, lpTry, okTry := leapfrogStep(theta, r0, grad, eps, invMass, fn)
		if !okTry {
			if a > 0 {
				eps *= 0.5
				break
			}
			joint1 = math.Inf(-1)
			continue
		}
		joint1 = lpTry - kineticEnergy(rTry, invMass)
	}
	if eps < 1e-6 {
		eps = 1e-4
	}
	if eps > 10.0 {
		eps = 1.0
	}
	return eps
}

func checkNoUTurnMetric(thMinus, thPlus, rMinus, rPlus, invMass []float64) bool {
	var dotMinus, dotPlus float64
	for i := range thMinus {
		dth := thPlus[i] - thMinus[i]
		dotMinus += dth * invMass[i] * rMinus[i]
		dotPlus += dth * invMass[i] * rPlus[i]
	}
	return dotMinus >= 0 && dotPlus >= 0
}

type nutsSubtree struct {
	thMinus, rMinus, gMinus []float64
	thPlus, rPlus, gPlus    []float64
	thProp, gProp           []float64
	lpProp                  float64
	nValid                  int
	stopOK                  bool
	alphaSum                float64
	nAlpha                  int
	divergent               bool
}

const nutsDeltaMax = 1000.0

func buildNUTSTree(
	theta, r, grad []float64,
	logSlice float64,
	dir int,
	depth int,
	eps float64,
	joint0 float64,
	invMass []float64,
	rng *mcmcRNG,
	fn LogDensityGradFn,
) nutsSubtree {
	if depth == 0 {
		th1, r1, g1, lp1, ok := leapfrogStep(theta, r, grad, float64(dir)*eps, invMass, fn)
		if !ok {
			return nutsSubtree{
				thMinus: theta, rMinus: r, gMinus: grad,
				thPlus: theta, rPlus: r, gPlus: grad,
				thProp: theta, gProp: grad,
				nValid: 0, stopOK: false, alphaSum: 0, nAlpha: 1, divergent: true,
			}
		}
		joint1 := lp1 - kineticEnergy(r1, invMass)
		nVal := 0
		if logSlice <= joint1 {
			nVal = 1
		}
		notDiv := (joint1 - logSlice) > -nutsDeltaMax
		alpha := 1.0
		if joint1-joint0 < 0 {
			alpha = math.Exp(joint1 - joint0)
		}
		return nutsSubtree{
			thMinus: th1, rMinus: r1, gMinus: g1,
			thPlus: th1, rPlus: r1, gPlus: g1,
			thProp: th1, gProp: g1, lpProp: lp1,
			nValid: nVal, stopOK: notDiv, alphaSum: alpha, nAlpha: 1, divergent: !notDiv,
		}
	}

	first := buildNUTSTree(theta, r, grad, logSlice, dir, depth-1, eps, joint0, invMass, rng, fn)
	if !first.stopOK {
		return first
	}

	var second nutsSubtree
	if dir == -1 {
		second = buildNUTSTree(first.thMinus, first.rMinus, first.gMinus, logSlice, dir, depth-1, eps, joint0, invMass, rng, fn)
		first.thMinus, first.rMinus, first.gMinus = second.thMinus, second.rMinus, second.gMinus
	} else {
		second = buildNUTSTree(first.thPlus, first.rPlus, first.gPlus, logSlice, dir, depth-1, eps, joint0, invMass, rng, fn)
		first.thPlus, first.rPlus, first.gPlus = second.thPlus, second.rPlus, second.gPlus
	}

	totalValid := first.nValid + second.nValid
	if totalValid > 0 && second.nValid > 0 {
		if rng.uniformOpen01() < float64(second.nValid)/float64(totalValid) {
			first.thProp = second.thProp
			first.gProp = second.gProp
			first.lpProp = second.lpProp
		}
	}
	noUTurn := checkNoUTurnMetric(first.thMinus, first.thPlus, first.rMinus, first.rPlus, invMass)
	first.nValid = totalValid
	first.alphaSum += second.alphaSum
	first.nAlpha += second.nAlpha
	first.divergent = first.divergent || second.divergent
	first.stopOK = second.stopOK && noUTurn
	return first
}

type dualAveragingState struct {
	mu         float64
	logEpsBar  float64
	hBar       float64
	gamma      float64
	t0         float64
	kappa      float64
	targetAcc  float64
	stepCount  int
}

func newDualAveraging(eps0, targetAccept float64) dualAveragingState {
	return dualAveragingState{
		mu:        math.Log(10.0 * eps0),
		logEpsBar: math.Log(eps0),
		hBar:      0,
		gamma:     0.05,
		t0:        10.0,
		kappa:     0.75,
		targetAcc: targetAccept,
	}
}

func (da *dualAveragingState) update(acceptStat float64) float64 {
	da.stepCount++
	m := float64(da.stepCount)
	eta := 1.0 / (m + da.t0)
	da.hBar = (1.0-eta)*da.hBar + eta*(da.targetAcc-acceptStat)
	logEps := da.mu - (math.Sqrt(m)/da.gamma)*da.hBar
	mPow := math.Pow(m, -da.kappa)
	da.logEpsBar = mPow*logEps + (1.0-mPow)*da.logEpsBar
	eps := math.Exp(logEps)
	if eps < 1e-6 {
		eps = 1e-6
	}
	if eps > 20.0 {
		eps = 20.0
	}
	return eps
}

func (da *dualAveragingState) finalStepSize() float64 {
	eps := math.Exp(da.logEpsBar)
	if eps < 1e-6 {
		eps = 1e-6
	}
	return eps
}

// SampleNUTS executes multi-chain Hoffman-Gelman (2014) No-U-Turn Sampling with Nesterov dual
// averaging, optional Welford diagonal metric adaptation, and Vehtari-Gelman Split-Rhat / ESS diagnostics.
func SampleNUTS(ctx context.Context, cfg NUTSConfig) (*MCMCResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	d := len(cfg.InitialTheta)
	if d == 0 || cfg.LogProbGrad == nil {
		return nil, ErrInvalidMCMCConfig
	}
	for _, v := range cfg.InitialTheta {
		if !checkFiniteFloat(v) {
			return nil, ErrNonFiniteValue
		}
	}
	numSamples := cfg.NumSamples
	if numSamples <= 0 {
		numSamples = 500
	}
	numWarmup := cfg.NumWarmup
	if numWarmup < 0 {
		return nil, ErrInvalidMCMCConfig
	}
	if numWarmup == 0 {
		numWarmup = 400
	}
	numChains := cfg.NumChains
	if numChains <= 0 {
		numChains = 4
	}
	targetAcc := cfg.TargetAccept
	if targetAcc <= 0 || targetAcc >= 1.0 {
		targetAcc = 0.80
	}
	maxDepth := cfg.MaxTreeDepth
	if maxDepth <= 0 {
		maxDepth = 10
	}
	baseSeed := cfg.Seed
	if baseSeed == 0 {
		baseSeed = 0x517CC1B727220A95
	}

	// Verify initial point evaluates cleanly
	if lp0, g0, err := cfg.LogProbGrad(append([]float64(nil), cfg.InitialTheta...)); err != nil || !checkFiniteFloat(lp0) || len(g0) != d {
		return nil, fmt.Errorf("%w: initial_theta failed log-density evaluation", ErrInvalidMCMCConfig)
	}

	type chainOutcome struct {
		draws      [][]float64
		epsAdapted float64
		invMass    []float64
		accSum     float64
		depthSum   float64
		divergent  int
		err        error
	}

	outcomes := make([]chainOutcome, numChains)
	maxConc := cfg.MaxConcurrency
	if maxConc <= 0 || maxConc > numChains {
		maxConc = numChains
	}
	sem := make(chan struct{}, maxConc)
	var wg sync.WaitGroup

	for cIdx := 0; cIdx < numChains; cIdx++ {
		wg.Add(1)
		go func(chainID int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			rng := newMCMCRNG(baseSeed + uint64(chainID+1)*0x9E3779B97F4A7C15)
			theta := make([]float64, d)
			for i := 0; i < d; i++ {
				jitter := 0.0
				if chainID > 0 {
					jitter = 0.05 * rng.stdNormal() * math.Max(1.0, math.Abs(cfg.InitialTheta[i]))
				}
				theta[i] = cfg.InitialTheta[i] + jitter
			}
			logP, grad, err := cfg.LogProbGrad(theta)
			if err != nil || !checkFiniteFloat(logP) {
				copy(theta, cfg.InitialTheta)
				logP, grad, err = cfg.LogProbGrad(theta)
				if err != nil {
					outcomes[chainID] = chainOutcome{err: err}
					return
				}
			}

			invMass := make([]float64, d)
			for i := 0; i < d; i++ {
				invMass[i] = 1.0
			}

			eps := cfg.InitialStepSize
			if eps <= 0 {
				eps = findReasonableEpsilon(theta, grad, logP, invMass, rng, cfg.LogProbGrad)
			}
			da := newDualAveraging(eps, targetAcc)

			// Welford online variance accumulators for middle-window diagonal mass adaptation
			winStart := int(0.15 * float64(numWarmup))
			winEnd := int(0.85 * float64(numWarmup))
			wCount := 0
			wMean := make([]float64, d)
			wM2 := make([]float64, d)

			draws := make([][]float64, 0, numSamples)
			totalIters := numWarmup + numSamples
			var accPost, depthPost float64
			divPost := 0

			for iter := 1; iter <= totalIters; iter++ {
				if iter&15 == 0 {
					if cErr := ctx.Err(); cErr != nil {
						outcomes[chainID] = chainOutcome{err: cErr}
						return
					}
				}

				r0 := sampleMomentum(rng, invMass)
				joint0 := logP - kineticEnergy(r0, invMass)
				logSlice := joint0 + math.Log(rng.uniformOpen01())

				thMinus := append([]float64(nil), theta...)
				thPlus := append([]float64(nil), theta...)
				rMinus := append([]float64(nil), r0...)
				rPlus := append([]float64(nil), r0...)
				gMinus := append([]float64(nil), grad...)
				gPlus := append([]float64(nil), grad...)

				depth := 0
				nValid := 1
				stopOK := true
				var alphaTree float64
				var nAlphaTree int
				iterDiv := false

				for stopOK && depth < maxDepth {
					dir := 1
					if rng.uniformOpen01() < 0.5 {
						dir = -1
					}
					var sub nutsSubtree
					if dir == -1 {
						sub = buildNUTSTree(thMinus, rMinus, gMinus, logSlice, dir, depth, eps, joint0, invMass, rng, cfg.LogProbGrad)
						thMinus, rMinus, gMinus = sub.thMinus, sub.rMinus, sub.gMinus
					} else {
						sub = buildNUTSTree(thPlus, rPlus, gPlus, logSlice, dir, depth, eps, joint0, invMass, rng, cfg.LogProbGrad)
						thPlus, rPlus, gPlus = sub.thPlus, sub.rPlus, sub.gPlus
					}

					if sub.stopOK && sub.nValid > 0 {
						acceptProb := float64(sub.nValid) / float64(nValid)
						if acceptProb >= 1.0 || rng.uniformOpen01() < acceptProb {
							theta = sub.thProp
							grad = sub.gProp
							logP = sub.lpProp
						}
					}
					nValid += sub.nValid
					alphaTree = sub.alphaSum
					nAlphaTree = sub.nAlpha
					if sub.divergent {
						iterDiv = true
					}
					stopOK = sub.stopOK && checkNoUTurnMetric(thMinus, thPlus, rMinus, rPlus, invMass)
					depth++
				}

				meanAlpha := 0.0
				if nAlphaTree > 0 {
					meanAlpha = alphaTree / float64(nAlphaTree)
				}

				if iter <= numWarmup {
					if cfg.AdaptMassMatrix && numWarmup >= 80 && iter >= winStart && iter <= winEnd {
						wCount++
						for i := 0; i < d; i++ {
							delta := theta[i] - wMean[i]
							wMean[i] += delta / float64(wCount)
							wM2[i] += delta * (theta[i] - wMean[i])
						}
						if iter == winEnd && wCount >= 10 {
							shrink := float64(wCount) / float64(wCount+5)
							for i := 0; i < d; i++ {
								sampleVar := wM2[i] / float64(wCount-1)
								v := shrink*sampleVar + (1.0-shrink)*1e-3
								if v < 1e-4 {
									v = 1e-4
								}
								if v > 1e4 {
									v = 1e4
								}
								invMass[i] = v
							}
							eps = findReasonableEpsilon(theta, grad, logP, invMass, rng, cfg.LogProbGrad)
							da = newDualAveraging(eps, targetAcc)
							continue
						}
					}
					eps = da.update(meanAlpha)
					if iter == numWarmup {
						eps = da.finalStepSize()
					}
				} else {
					cp := make([]float64, d)
					copy(cp, theta)
					draws = append(draws, cp)
					accPost += meanAlpha
					depthPost += float64(depth)
					if iterDiv {
						divPost++
					}
				}
			}

			outcomes[chainID] = chainOutcome{
				draws:      draws,
				epsAdapted: eps,
				invMass:    invMass,
				accSum:     accPost / float64(numSamples),
				depthSum:   depthPost / float64(numSamples),
				divergent:  divPost,
			}
		}(cIdx)
	}
	wg.Wait()

	chains := make([][][]float64, numChains)
	epsSizes := make([]float64, numChains)
	avgInvMass := make([]float64, d)
	var totalAcc, totalDepth float64
	totalDiv := 0
	for c := 0; c < numChains; c++ {
		if outcomes[c].err != nil {
			return nil, outcomes[c].err
		}
		chains[c] = outcomes[c].draws
		epsSizes[c] = outcomes[c].epsAdapted
		totalAcc += outcomes[c].accSum
		totalDepth += outcomes[c].depthSum
		totalDiv += outcomes[c].divergent
		for i := 0; i < d; i++ {
			avgInvMass[i] += outcomes[c].invMass[i] / float64(numChains)
		}
	}

	return summarizeMCMCChains("nuts", chains, numWarmup, epsSizes, avgInvMass, totalAcc/float64(numChains), totalDepth/float64(numChains), totalDiv), nil
}

// SampleHMC executes multi-chain fixed-leapfrog Hamiltonian Monte Carlo with Nesterov dual-averaging
// warmup and Vehtari-Gelman Split-Rhat / ESS diagnostics.
func SampleHMC(ctx context.Context, cfg HMCConfig) (*MCMCResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	d := len(cfg.InitialTheta)
	if d == 0 || cfg.LogProbGrad == nil {
		return nil, ErrInvalidMCMCConfig
	}
	numSamples := cfg.NumSamples
	if numSamples <= 0 {
		numSamples = 500
	}
	numWarmup := cfg.NumWarmup
	if numWarmup == 0 {
		numWarmup = 300
	}
	numChains := cfg.NumChains
	if numChains <= 0 {
		numChains = 4
	}
	leapSteps := cfg.NumLeapfrogSteps
	if leapSteps <= 0 {
		leapSteps = 16
	}
	targetAcc := cfg.TargetAccept
	if targetAcc <= 0 || targetAcc >= 1.0 {
		targetAcc = 0.75
	}
	baseSeed := cfg.Seed
	if baseSeed == 0 {
		baseSeed = 0x243F6A8885A308D3
	}

	invMass := make([]float64, d)
	for i := 0; i < d; i++ {
		invMass[i] = 1.0
	}

	chains := make([][][]float64, numChains)
	epsSizes := make([]float64, numChains)
	var totalAcc float64
	totalDiv := 0

	for c := 0; c < numChains; c++ {
		rng := newMCMCRNG(baseSeed + uint64(c+1)*0x9E3779B97F4A7C15)
		theta := append([]float64(nil), cfg.InitialTheta...)
		if c > 0 {
			for i := 0; i < d; i++ {
				theta[i] += 0.05 * rng.stdNormal() * math.Max(1.0, math.Abs(theta[i]))
			}
		}
		logP, grad, err := cfg.LogProbGrad(theta)
		if err != nil || !checkFiniteFloat(logP) || len(grad) != d {
			return nil, ErrInvalidMCMCConfig
		}
		eps := cfg.InitialStepSize
		if eps <= 0 {
			eps = findReasonableEpsilon(theta, grad, logP, invMass, rng, cfg.LogProbGrad)
		}
		da := newDualAveraging(eps, targetAcc)
		draws := make([][]float64, 0, numSamples)
		accPost := 0.0

		for iter := 1; iter <= numWarmup+numSamples; iter++ {
			if iter&15 == 0 {
				if cErr := ctx.Err(); cErr != nil {
					return nil, cErr
				}
			}
			r0 := sampleMomentum(rng, invMass)
			joint0 := logP - kineticEnergy(r0, invMass)

			thProp := theta
			rProp := r0
			gProp := grad
			var lpProp float64
			ok := true
			for lf := 0; lf < leapSteps; lf++ {
				thProp, rProp, gProp, lpProp, ok = leapfrogStep(thProp, rProp, gProp, eps, invMass, cfg.LogProbGrad)
				if !ok {
					break
				}
			}

			accProb := 0.0
			div := !ok
			if ok {
				jointProp := lpProp - kineticEnergy(rProp, invMass)
				if joint0-jointProp > nutsDeltaMax {
					div = true
				}
				if jointProp >= joint0 {
					accProb = 1.0
				} else {
					accProb = math.Exp(jointProp - joint0)
				}
				if rng.uniformOpen01() < accProb {
					theta = thProp
					grad = gProp
					logP = lpProp
				}
			}

			if iter <= numWarmup {
				eps = da.update(accProb)
				if iter == numWarmup {
					eps = da.finalStepSize()
				}
			} else {
				cp := make([]float64, d)
				copy(cp, theta)
				draws = append(draws, cp)
				accPost += accProb
				if div {
					totalDiv++
				}
			}
		}
		chains[c] = draws
		epsSizes[c] = eps
		totalAcc += accPost / float64(numSamples)
	}

	return summarizeMCMCChains("hmc", chains, numWarmup, epsSizes, invMass, totalAcc/float64(numChains), 0, totalDiv), nil
}

func summarizeMCMCChains(
	method string,
	chains [][][]float64,
	numWarmup int,
	epsSizes []float64,
	invMass []float64,
	meanAcc float64,
	meanDepth float64,
	divergences int,
) *MCMCResult {
	numChains := len(chains)
	samplesPerChain := len(chains[0])
	d := len(chains[0][0])
	totalDraws := numChains * samplesPerChain

	mean := make([]float64, d)
	sd := make([]float64, d)
	q05 := make([]float64, d)
	q50 := make([]float64, d)
	q95 := make([]float64, d)
	splitRHat := make([]float64, d)
	ess := make([]float64, d)
	allConverged := true

	for dim := 0; dim < d; dim++ {
		pooled := make([]float64, 0, totalDraws)
		for c := 0; c < numChains; c++ {
			for s := 0; s < samplesPerChain; s++ {
				pooled = append(pooled, chains[c][s][dim])
			}
		}
		var sum float64
		for _, v := range pooled {
			sum += v
		}
		mu := sum / float64(totalDraws)
		var varSum float64
		for _, v := range pooled {
			diff := v - mu
			varSum += diff * diff
		}
		mean[dim] = mu
		if totalDraws > 1 {
			sd[dim] = math.Sqrt(varSum / float64(totalDraws-1))
		}

		sorted := append([]float64(nil), pooled...)
		sort.Float64s(sorted)
		quantileAt := func(p float64) float64 {
			pos := p * float64(len(sorted)-1)
			lo := int(math.Floor(pos))
			hi := int(math.Ceil(pos))
			if lo == hi {
				return sorted[lo]
			}
			frac := pos - float64(lo)
			return sorted[lo]*(1.0-frac) + sorted[hi]*frac
		}
		q05[dim] = quantileAt(0.05)
		q50[dim] = quantileAt(0.50)
		q95[dim] = quantileAt(0.95)

		rhatVal, essVal := computeSplitRHatAndESS(chains, dim)
		splitRHat[dim] = rhatVal
		ess[dim] = essVal
		if rhatVal >= 1.05 || math.IsNaN(rhatVal) {
			allConverged = false
		}
	}

	return &MCMCResult{
		Method:               method,
		Dimension:            d,
		NumChains:            numChains,
		NumWarmup:            numWarmup,
		NumSamplesPerChain:   samplesPerChain,
		TotalDraws:           totalDraws,
		Chains:               chains,
		PosteriorMean:        mean,
		PosteriorSD:          sd,
		CredibleInterval05:   q05,
		CredibleInterval50:   q50,
		CredibleInterval95:   q95,
		SplitRHat:            splitRHat,
		EffectiveSampleSize:  ess,
		AdaptedStepSizes:     epsSizes,
		InvMassDiag:          invMass,
		MeanAcceptProb:       meanAcc,
		MeanTreeDepth:        meanDepth,
		DivergentTransitions: divergences,
		ConvergedSplitRHat:   allConverged,
	}
}

// computeSplitRHatAndESS computes Vehtari-Gelman (2021) Split-Rhat and Geyer's Initial Positive
// Sequence Effective Sample Size across 2*M split half-chains.
func computeSplitRHatAndESS(chains [][][]float64, dim int) (rhat float64, ess float64) {
	numChains := len(chains)
	fullLen := len(chains[0])
	nHalf := fullLen / 2
	if nHalf < 4 {
		return 1.0, float64(numChains * fullLen)
	}

	// Build M_split = 2 * numChains half-chains of length nHalf
	mSplit := 2 * numChains
	splitChains := make([][]float64, mSplit)
	for c := 0; c < numChains; c++ {
		first := make([]float64, nHalf)
		second := make([]float64, nHalf)
		for t := 0; t < nHalf; t++ {
			first[t] = chains[c][t][dim]
			second[t] = chains[c][fullLen-nHalf+t][dim]
		}
		splitChains[2*c] = first
		splitChains[2*c+1] = second
	}

	chainMeans := make([]float64, mSplit)
	chainVars := make([]float64, mSplit)
	var grandMean float64
	for m := 0; m < mSplit; m++ {
		var s float64
		for _, v := range splitChains[m] {
			s += v
		}
		mu := s / float64(nHalf)
		chainMeans[m] = mu
		grandMean += mu
	}
	grandMean /= float64(mSplit)

	var W, B float64
	for m := 0; m < mSplit; m++ {
		var sv float64
		mu := chainMeans[m]
		for _, v := range splitChains[m] {
			d := v - mu
			sv += d * d
		}
		chainVars[m] = sv / float64(nHalf-1)
		W += chainVars[m]
		dm := mu - grandMean
		B += dm * dm
	}
	W /= float64(mSplit)
	B = (float64(nHalf) / float64(mSplit-1)) * B

	if W <= 1e-30 {
		return 1.0, float64(mSplit * nHalf)
	}
	varPlus := (float64(nHalf-1)/float64(nHalf))*W + B/float64(nHalf)
	rhat = math.Sqrt(varPlus / W)

	// Geyer's Initial Positive Sequence autocorrelation tau_hat = -1 + 2 * sum_{k>=0} P_k
	maxLag := nHalf - 2
	if maxLag > 250 {
		maxLag = 250
	}
	rhoAt := func(lag int) float64 {
		if lag == 0 {
			return 1.0
		}
		var gammaMean float64
		for m := 0; m < mSplit; m++ {
			mu := chainMeans[m]
			seq := splitChains[m]
			var cov float64
			for t := 0; t < nHalf-lag; t++ {
				cov += (seq[t] - mu) * (seq[t+lag] - mu)
			}
			gammaMean += cov / float64(nHalf)
		}
		gammaMean /= float64(mSplit)
		return 1.0 - (W-gammaMean)/varPlus
	}

	sumPairs := 0.0
	prevPair := math.MaxFloat64
	for k := 0; 2*k+1 <= maxLag; k++ {
		pair := rhoAt(2*k) + rhoAt(2*k+1)
		if pair <= 0 {
			break
		}
		if pair > prevPair {
			pair = prevPair // Geyer initial monotone sequence enforcement
		}
		sumPairs += pair
		prevPair = pair
	}
	tau := -1.0 + 2.0*sumPairs
	total := float64(mSplit * nHalf)
	if tau < 1.0/(1.0+math.Log10(total)) {
		tau = 1.0 / (1.0 + math.Log10(total))
	}
	ess = total / tau
	return rhat, ess
}
