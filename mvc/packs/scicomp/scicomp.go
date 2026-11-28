// Package scicomp provides the 7th opt-in Differentiable Scientific Computing,
// Pontryagin Adjoint ODE, Pure-Go NUTS/HMC Bayesian Calibration & Symplectic Chaos
// domain composition pack for RawGo's lean Core MVC Kernel (github.com/ericsonweah/rawgo/mvc/core).
package scicomp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/infogeo"
	"github.com/ericsonweah/rawgo/primitives/ode"
	"github.com/ericsonweah/rawgo/primitives/sde"
	"github.com/ericsonweah/rawgo/primitives/sim"
	"github.com/ericsonweah/rawgo/primitives/symplectic"
	"github.com/ericsonweah/rawgo/primitives/tensor"
	"github.com/ericsonweah/rawgo/primitives/unified"
)

// Options configures the Differentiable Scientific Computing domain pack.
type Options struct {
	CPUConfig *unified.CPUExecutionConfig
}

// Pack attaches tensor (v0.3.0), sim (v0.3.0), symplectic (v0.2.0), ode, sde (v0.2.0),
// and unified CPUExecutionBudget admission guards onto a core.App instance.
type Pack struct {
	opts      Options
	app       *core.App
	CPUBudget *unified.CPUExecutionBudget
}

// New creates an opt-in Scientific Computing Extension pack for core.App.
func New(opts ...Options) *Pack {
	var cfg Options
	if len(opts) > 0 {
		cfg = opts[0]
	}
	var cpuCfg unified.CPUExecutionConfig
	if cfg.CPUConfig != nil {
		cpuCfg = *cfg.CPUConfig
	} else {
		cpuCfg = unified.DefaultCPUExecutionConfig()
		if cpuCfg.QueueTimeout < 2*time.Second {
			cpuCfg.QueueTimeout = 2 * time.Second
		}
	}
	return &Pack{
		opts:      cfg,
		CPUBudget: unified.NewCPUExecutionBudget(cpuCfg),
	}
}

func (p *Pack) Name() string { return "scicomp" }

func (p *Pack) Primitives() []core.PrimitiveRef {
	return []core.PrimitiveRef{
		{Name: "tensor", ModulePath: "github.com/ericsonweah/rawgo/primitives/tensor", Version: "v0.3.0"},
		{Name: "sim", ModulePath: "github.com/ericsonweah/rawgo/primitives/sim", Version: "v0.3.1"},
		{Name: "symplectic", ModulePath: "github.com/ericsonweah/rawgo/primitives/symplectic", Version: "v0.2.0"},
		{Name: "ode", ModulePath: "github.com/ericsonweah/rawgo/primitives/ode", Version: "v0.1.0"},
		{Name: "sde", ModulePath: "github.com/ericsonweah/rawgo/primitives/sde", Version: "v0.4.1"},
		{Name: "infogeo", ModulePath: "github.com/ericsonweah/rawgo/primitives/infogeo", Version: "v0.2.0"},
		{Name: "eikonal", ModulePath: "github.com/ericsonweah/rawgo/primitives/eikonal", Version: "v0.2.0"},
		{Name: "fem", ModulePath: "github.com/ericsonweah/rawgo/primitives/fem", Version: "v0.3.0"},
		{Name: "tda", ModulePath: "github.com/ericsonweah/rawgo/primitives/tda", Version: "v0.3.1"},
		{Name: "sinkhorn", ModulePath: "github.com/ericsonweah/rawgo/primitives/sinkhorn", Version: "v0.3.1"},
		{Name: "control", ModulePath: "github.com/ericsonweah/rawgo/primitives/control", Version: "v0.3.1"},
		{Name: "dg", ModulePath: "github.com/ericsonweah/rawgo/primitives/dg", Version: "v0.2.0"},
		{Name: "parareal", ModulePath: "github.com/ericsonweah/rawgo/primitives/parareal", Version: "v0.2.0"},
		{Name: "fmm", ModulePath: "github.com/ericsonweah/rawgo/primitives/fmm", Version: "v0.2.0"},
		{Name: "etdrk4", ModulePath: "github.com/ericsonweah/rawgo/primitives/etdrk4", Version: "v0.2.0"},
		{Name: "tucker", ModulePath: "github.com/ericsonweah/rawgo/primitives/tucker", Version: "v0.2.0"},
		{Name: "multigrid", ModulePath: "github.com/ericsonweah/rawgo/primitives/multigrid", Version: "v0.2.0"},
		{Name: "weno", ModulePath: "github.com/ericsonweah/rawgo/primitives/weno", Version: "v0.2.0"},
		{Name: "sdp", ModulePath: "github.com/ericsonweah/rawgo/primitives/sdp", Version: "v0.2.0"},
		{Name: "pdhg", ModulePath: "github.com/ericsonweah/rawgo/primitives/pdhg", Version: "v0.2.0"},
		{Name: "fvm", ModulePath: "github.com/ericsonweah/rawgo/primitives/fvm", Version: "v0.2.0"},
		{Name: "admm", ModulePath: "github.com/ericsonweah/rawgo/primitives/admm", Version: "v0.2.0"},
		{Name: "sqp", ModulePath: "github.com/ericsonweah/rawgo/primitives/sqp", Version: "v0.2.0"},
		{Name: "lbm", ModulePath: "github.com/ericsonweah/rawgo/primitives/lbm", Version: "v0.2.0"},
		{Name: "unified", ModulePath: "github.com/ericsonweah/rawgo/primitives/unified", Version: "v0.12.1"},
		{Name: "aaa", ModulePath: "github.com/ericsonweah/rawgo/primitives/aaa", Version: "v0.1.0"},
		{Name: "aitken", ModulePath: "github.com/ericsonweah/rawgo/primitives/aitken", Version: "v0.1.0"},
		{Name: "barycentric", ModulePath: "github.com/ericsonweah/rawgo/primitives/barycentric", Version: "v0.1.0"},
		{Name: "bicg", ModulePath: "github.com/ericsonweah/rawgo/primitives/bicg", Version: "v0.1.0"},
		{Name: "borwein", ModulePath: "github.com/ericsonweah/rawgo/primitives/borwein", Version: "v0.1.0"},
		{Name: "brent", ModulePath: "github.com/ericsonweah/rawgo/primitives/brent", Version: "v0.1.0"},
		{Name: "brezinshanks", ModulePath: "github.com/ericsonweah/rawgo/primitives/brezinshanks", Version: "v0.1.0"},
		{Name: "brezinskiepsilon", ModulePath: "github.com/ericsonweah/rawgo/primitives/brezinskiepsilon", Version: "v0.1.0"},
		{Name: "brezinskilevin", ModulePath: "github.com/ericsonweah/rawgo/primitives/brezinskilevin", Version: "v0.1.0"},
		{Name: "brezinskitheta", ModulePath: "github.com/ericsonweah/rawgo/primitives/brezinskitheta", Version: "v0.1.0"},
		{Name: "brezinskithiele", ModulePath: "github.com/ericsonweah/rawgo/primitives/brezinskithiele", Version: "v0.1.0"},
		{Name: "bulirschstoer", ModulePath: "github.com/ericsonweah/rawgo/primitives/bulirschstoer", Version: "v0.1.0"},
		{Name: "cgs", ModulePath: "github.com/ericsonweah/rawgo/primitives/cgs", Version: "v0.1.0"},
		{Name: "cholesky", ModulePath: "github.com/ericsonweah/rawgo/primitives/cholesky", Version: "v0.1.0"},
		{Name: "clenshawcurtis", ModulePath: "github.com/ericsonweah/rawgo/primitives/clenshawcurtis", Version: "v0.1.0"},
		{Name: "conjugategrad", ModulePath: "github.com/ericsonweah/rawgo/primitives/conjugategrad", Version: "v0.1.0"},
		{Name: "conjugateresidual", ModulePath: "github.com/ericsonweah/rawgo/primitives/conjugateresidual", Version: "v0.1.0"},
		{Name: "convexhull", ModulePath: "github.com/ericsonweah/rawgo/primitives/convexhull", Version: "v0.1.0"},
		{Name: "dekkerroot", ModulePath: "github.com/ericsonweah/rawgo/primitives/dekkerroot", Version: "v0.1.0"},
		{Name: "drummondlevin", ModulePath: "github.com/ericsonweah/rawgo/primitives/drummondlevin", Version: "v0.1.0"},
		{Name: "fejer", ModulePath: "github.com/ericsonweah/rawgo/primitives/fejer", Version: "v0.1.0"},
		{Name: "filonquad", ModulePath: "github.com/ericsonweah/rawgo/primitives/filonquad", Version: "v0.1.0"},
		{Name: "floaterhormann", ModulePath: "github.com/ericsonweah/rawgo/primitives/floaterhormann", Version: "v0.1.0"},
		{Name: "fordsidi", ModulePath: "github.com/ericsonweah/rawgo/primitives/fordsidi", Version: "v0.1.0"},
		{Name: "gausschebyshev", ModulePath: "github.com/ericsonweah/rawgo/primitives/gausschebyshev", Version: "v0.1.0"},
		{Name: "gausshermite", ModulePath: "github.com/ericsonweah/rawgo/primitives/gausshermite", Version: "v0.1.0"},
		{Name: "gaussjacobi", ModulePath: "github.com/ericsonweah/rawgo/primitives/gaussjacobi", Version: "v0.1.0"},
		{Name: "gausskronrod", ModulePath: "github.com/ericsonweah/rawgo/primitives/gausskronrod", Version: "v0.1.0"},
		{Name: "gausslaguerre", ModulePath: "github.com/ericsonweah/rawgo/primitives/gausslaguerre", Version: "v0.1.0"},
		{Name: "gausslobatto", ModulePath: "github.com/ericsonweah/rawgo/primitives/gausslobatto", Version: "v0.1.0"},
		{Name: "gaussradau", ModulePath: "github.com/ericsonweah/rawgo/primitives/gaussradau", Version: "v0.1.0"},
		{Name: "gcr", ModulePath: "github.com/ericsonweah/rawgo/primitives/gcr", Version: "v0.1.0"},
		{Name: "gmres", ModulePath: "github.com/ericsonweah/rawgo/primitives/gmres", Version: "v0.1.0"},
		{Name: "graggbulirsch", ModulePath: "github.com/ericsonweah/rawgo/primitives/graggbulirsch", Version: "v0.1.0"},
		{Name: "halleyroot", ModulePath: "github.com/ericsonweah/rawgo/primitives/halleyroot", Version: "v0.1.0"},
		{Name: "hinfinity", ModulePath: "github.com/ericsonweah/rawgo/primitives/hinfinity", Version: "v0.1.0"},
		{Name: "hjireach", ModulePath: "github.com/ericsonweah/rawgo/primitives/hjireach", Version: "v0.1.0"},
		{Name: "homeier", ModulePath: "github.com/ericsonweah/rawgo/primitives/homeier", Version: "v0.1.0"},
		{Name: "homeierjtrans", ModulePath: "github.com/ericsonweah/rawgo/primitives/homeierjtrans", Version: "v0.1.0"},
		{Name: "idrs", ModulePath: "github.com/ericsonweah/rawgo/primitives/idrs", Version: "v0.1.0"},
		{Name: "illinoisroot", ModulePath: "github.com/ericsonweah/rawgo/primitives/illinoisroot", Version: "v0.1.0"},
		{Name: "intervalode", ModulePath: "github.com/ericsonweah/rawgo/primitives/intervalode", Version: "v0.1.0"},
		{Name: "kaczmarz", ModulePath: "github.com/ericsonweah/rawgo/primitives/kaczmarz", Version: "v0.1.0"},
		{Name: "koopman", ModulePath: "github.com/ericsonweah/rawgo/primitives/koopman", Version: "v0.1.0"},
		{Name: "levinson", ModulePath: "github.com/ericsonweah/rawgo/primitives/levinson", Version: "v0.1.0"},
		{Name: "levinu", ModulePath: "github.com/ericsonweah/rawgo/primitives/levinu", Version: "v0.1.0"},
		{Name: "levinutrans", ModulePath: "github.com/ericsonweah/rawgo/primitives/levinutrans", Version: "v0.1.0"},
		{Name: "levinutransform", ModulePath: "github.com/ericsonweah/rawgo/primitives/levinutransform", Version: "v0.1.0"},
		{Name: "levinvtrans", ModulePath: "github.com/ericsonweah/rawgo/primitives/levinvtrans", Version: "v0.1.0"},
		{Name: "levinweniger", ModulePath: "github.com/ericsonweah/rawgo/primitives/levinweniger", Version: "v0.1.0"},
		{Name: "lsmr", ModulePath: "github.com/ericsonweah/rawgo/primitives/lsmr", Version: "v0.1.0"},
		{Name: "lsqr", ModulePath: "github.com/ericsonweah/rawgo/primitives/lsqr", Version: "v0.1.0"},
		{Name: "lubkinw", ModulePath: "github.com/ericsonweah/rawgo/primitives/lubkinw", Version: "v0.1.0"},
		{Name: "meanfield", ModulePath: "github.com/ericsonweah/rawgo/primitives/meanfield", Version: "v0.1.0"},
		{Name: "minres", ModulePath: "github.com/ericsonweah/rawgo/primitives/minres", Version: "v0.1.0"},
		{Name: "mullerroot", ModulePath: "github.com/ericsonweah/rawgo/primitives/mullerroot", Version: "v0.1.0"},
		{Name: "newtoncotes", ModulePath: "github.com/ericsonweah/rawgo/primitives/newtoncotes", Version: "v0.1.0"},
		{Name: "overholtprocess", ModulePath: "github.com/ericsonweah/rawgo/primitives/overholtprocess", Version: "v0.1.0"},
		{Name: "pontryagin", ModulePath: "github.com/ericsonweah/rawgo/primitives/pontryagin", Version: "v0.1.0"},
		{Name: "qmr", ModulePath: "github.com/ericsonweah/rawgo/primitives/qmr", Version: "v0.1.0"},
		{Name: "qrhouseholder", ModulePath: "github.com/ericsonweah/rawgo/primitives/qrhouseholder", Version: "v0.1.0"},
		{Name: "remez", ModulePath: "github.com/ericsonweah/rawgo/primitives/remez", Version: "v0.1.0"},
		{Name: "rhmpc", ModulePath: "github.com/ericsonweah/rawgo/primitives/rhmpc", Version: "v0.1.0"},
		{Name: "ridderroot", ModulePath: "github.com/ericsonweah/rawgo/primitives/ridderroot", Version: "v0.1.0"},
		{Name: "romberg", ModulePath: "github.com/ericsonweah/rawgo/primitives/romberg", Version: "v0.1.0"},
		{Name: "roughpath", ModulePath: "github.com/ericsonweah/rawgo/primitives/roughpath", Version: "v0.1.0"},
		{Name: "sididtrans", ModulePath: "github.com/ericsonweah/rawgo/primitives/sididtrans", Version: "v0.1.0"},
		{Name: "sidiw", ModulePath: "github.com/ericsonweah/rawgo/primitives/sidiw", Version: "v0.1.0"},
		{Name: "simpsonquad", ModulePath: "github.com/ericsonweah/rawgo/primitives/simpsonquad", Version: "v0.1.0"},
		{Name: "sinkhornknopp", ModulePath: "github.com/ericsonweah/rawgo/primitives/sinkhornknopp", Version: "v0.1.0"},
		{Name: "sosprog", ModulePath: "github.com/ericsonweah/rawgo/primitives/sosprog", Version: "v0.1.0"},
		{Name: "steffensen", ModulePath: "github.com/ericsonweah/rawgo/primitives/steffensen", Version: "v0.1.0"},
		{Name: "stoerneville", ModulePath: "github.com/ericsonweah/rawgo/primitives/stoerneville", Version: "v0.1.0"},
		{Name: "symmlq", ModulePath: "github.com/ericsonweah/rawgo/primitives/symmlq", Version: "v0.1.0"},
		{Name: "tanhsinh", ModulePath: "github.com/ericsonweah/rawgo/primitives/tanhsinh", Version: "v0.1.0"},
		{Name: "tfqmr", ModulePath: "github.com/ericsonweah/rawgo/primitives/tfqmr", Version: "v0.1.0"},
		{Name: "thiele", ModulePath: "github.com/ericsonweah/rawgo/primitives/thiele", Version: "v0.1.0"},
		{Name: "waveletrg", ModulePath: "github.com/ericsonweah/rawgo/primitives/waveletrg", Version: "v0.1.0"},
		{Name: "weniger", ModulePath: "github.com/ericsonweah/rawgo/primitives/weniger", Version: "v0.1.0"},
		{Name: "wynnepsilon", ModulePath: "github.com/ericsonweah/rawgo/primitives/wynnepsilon", Version: "v0.1.0"},
		{Name: "wynnrho", ModulePath: "github.com/ericsonweah/rawgo/primitives/wynnrho", Version: "v0.1.0"},
		{Name: "zonotope", ModulePath: "github.com/ericsonweah/rawgo/primitives/zonotope", Version: "v0.1.0"},
	}
}

// BayesianLinearNUTSRequest configures Bayesian linear regression y = X * beta + N(0, sigma^2)
// posterior inference via Hoffman-Gelman (2014) No-U-Turn Sampling.
type BayesianLinearNUTSRequest struct {
	DesignMatrix    [][]float64 `json:"design_matrix"`
	ObservedY       []float64   `json:"observed_y"`
	NoiseSD         float64     `json:"noise_sd,omitempty"`
	PriorSD         float64     `json:"prior_sd,omitempty"`
	NumWarmup       int         `json:"num_warmup,omitempty"`
	NumSamples      int         `json:"num_samples,omitempty"`
	NumChains       int         `json:"num_chains,omitempty"`
	AdaptMassMatrix bool        `json:"adapt_mass_matrix"`
	Seed            uint64      `json:"seed,omitempty"`
}

// LotkaVolterraAdjointRequest configures O(sqrt(N))-checkpointed Pontryagin adjoint sensitivity
// for the Lotka-Volterra dynamical system dx0/dt = a*x0 - b*x0*x1, dx1/dt = d*x0*x1 - g*x1.
type LotkaVolterraAdjointRequest struct {
	InitialState []float64            `json:"initial_state"`
	Theta        []float64            `json:"theta"` // [alpha, beta, delta, gamma]
	Horizon      float64              `json:"horizon,omitempty"`
	Steps        int                  `json:"steps,omitempty"`
	Observations []sim.ODEObservation `json:"observations,omitempty"`
	TargetFinal  []float64            `json:"target_final,omitempty"`
}

// GPMarginalGradRequest configures differentiable Gaussian Process factor covariance
// S(F) = F @ F^T + jitter*I marginal negative log-likelihood & HyperDual Hessian diagnostics.
type GPMarginalGradRequest struct {
	FactorShape []int     `json:"factor_shape"` // [N, K]
	FactorData  []float64 `json:"factor_data"`
	ObservedY   []float64 `json:"observed_y"`
	Jitter      float64   `json:"jitter,omitempty"`
}

// GPMarginalGradResult reports the NLL scalar, implicit LinearSolve + CholeskyLogDet gradients,
// and exact HyperDual second-order scalar curvature diagnostic.
type GPMarginalGradResult struct {
	NegativeLogLikelihood float64     `json:"negative_log_likelihood"`
	GradFactor            []float64   `json:"grad_factor"`
	GradObservedY         []float64   `json:"grad_observed_y"`
	HyperDualCurvature2D  [][]float64 `json:"hyper_dual_curvature_2d"`
}

// RunBayesianLinearNUTS executes bounded-CPU multi-chain NUTS posterior inference.
func (p *Pack) RunBayesianLinearNUTS(ctx context.Context, req BayesianLinearNUTSRequest) (*sim.MCMCResult, error) {
	nObs := len(req.DesignMatrix)
	if nObs == 0 || len(req.ObservedY) != nObs {
		return nil, fmt.Errorf("scicomp: design_matrix and observed_y must be non-empty and match in length")
	}
	dim := len(req.DesignMatrix[0])
	if dim == 0 {
		return nil, fmt.Errorf("scicomp: design_matrix must have at least 1 feature column")
	}
	for r := 0; r < nObs; r++ {
		if len(req.DesignMatrix[r]) != dim {
			return nil, fmt.Errorf("scicomp: ragged design_matrix at row %d", r)
		}
	}
	sigma := req.NoiseSD
	if sigma <= 0 {
		sigma = 0.5
	}
	priorSD := req.PriorSD
	if priorSD <= 0 {
		priorSD = 5.0
	}
	invVar := 1.0 / (sigma * sigma)
	invPriorVar := 1.0 / (priorSD * priorSD)

	lpGrad := func(beta []float64) (float64, []float64, error) {
		lp := 0.0
		grad := make([]float64, dim)
		for j := 0; j < dim; j++ {
			lp -= 0.5 * invPriorVar * beta[j] * beta[j]
			grad[j] = -invPriorVar * beta[j]
		}
		for i := 0; i < nObs; i++ {
			pred := 0.0
			row := req.DesignMatrix[i]
			for j := 0; j < dim; j++ {
				pred += row[j] * beta[j]
			}
			res := req.ObservedY[i] - pred
			lp -= 0.5 * invVar * res * res
			scale := invVar * res
			for j := 0; j < dim; j++ {
				grad[j] += scale * row[j]
			}
		}
		return lp, grad, nil
	}

	numWarmup := req.NumWarmup
	if numWarmup <= 0 {
		numWarmup = 250
	}
	numSamples := req.NumSamples
	if numSamples <= 0 {
		numSamples = 300
	}
	numChains := req.NumChains
	if numChains <= 0 {
		numChains = 4
	}

	var out *sim.MCMCResult
	err := p.CPUBudget.Execute(ctx, func(runCtx context.Context) error {
		var sErr error
		out, sErr = sim.SampleNUTS(runCtx, sim.NUTSConfig{
			InitialTheta:    make([]float64, dim),
			NumWarmup:       numWarmup,
			NumSamples:      numSamples,
			NumChains:       numChains,
			AdaptMassMatrix: req.AdaptMassMatrix,
			MaxConcurrency:  1, // keep chain workers inside the acquired CPUExecutionBudget slot
			Seed:            req.Seed,
			LogProbGrad:     lpGrad,
		})
		return sErr
	})
	return out, err
}

// RunLotkaVolterraAdjoint executes bounded-CPU O(sqrt(N))-checkpointed Pontryagin adjoint sensitivity.
func (p *Pack) RunLotkaVolterraAdjoint(ctx context.Context, req LotkaVolterraAdjointRequest) (*sim.ODEAdjointResult, error) {
	if len(req.InitialState) != 2 || len(req.Theta) != 4 {
		return nil, fmt.Errorf("scicomp: Lotka-Volterra adjoint expects initial_state[2] and theta[4]")
	}
	horizon := req.Horizon
	if horizon <= 0 {
		horizon = 3.0
	}
	steps := req.Steps
	if steps <= 0 {
		steps = 225
	}

	rhs := func(_ float64, x, th []float64) ([]float64, error) {
		return []float64{
			th[0]*x[0] - th[1]*x[0]*x[1],
			th[2]*x[0]*x[1] - th[3]*x[1],
		}, nil
	}
	jacX := func(_ float64, x, th []float64) ([][]float64, error) {
		return [][]float64{
			{th[0] - th[1]*x[1], -th[1] * x[0]},
			{th[2] * x[1], th[2]*x[0] - th[3]},
		}, nil
	}
	jacTheta := func(_ float64, x, _ []float64) ([][]float64, error) {
		return [][]float64{
			{x[0], -x[0] * x[1], 0, 0},
			{0, 0, x[0] * x[1], -x[1]},
		}, nil
	}

	var termLoss func([]float64) (float64, []float64, error)
	if len(req.TargetFinal) == 2 || len(req.Observations) == 0 {
		target := []float64{1.2, 0.9}
		if len(req.TargetFinal) == 2 {
			target = req.TargetFinal
		}
		termLoss = func(xf []float64) (float64, []float64, error) {
			d0 := xf[0] - target[0]
			d1 := xf[1] - target[1]
			return 0.5 * (d0*d0 + d1*d1), []float64{d0, d1}, nil
		}
	}

	var out *sim.ODEAdjointResult
	err := p.CPUBudget.Execute(ctx, func(runCtx context.Context) error {
		var aErr error
		out, aErr = sim.SolveODEAdjointSensitivity(runCtx, sim.ODEAdjointConfig{
			T0:            0,
			T1:            horizon,
			Steps:         steps,
			InitialState:  req.InitialState,
			Theta:         req.Theta,
			Observations:  req.Observations,
			RHS:           rhs,
			JacobianX:     jacX,
			JacobianTheta: jacTheta,
			TerminalLoss:  termLoss,
		})
		return aErr
	})
	return out, err
}

// RunSymplecticLyapunov executes bounded-CPU Benettin QR Lyapunov spectrum analysis.
func (p *Pack) RunSymplecticLyapunov(ctx context.Context, req symplectic.LyapunovRequest) (*symplectic.LyapunovSpectrumResult, error) {
	var out *symplectic.LyapunovSpectrumResult
	err := p.CPUBudget.Execute(ctx, func(runCtx context.Context) error {
		if err := runCtx.Err(); err != nil {
			return err
		}
		var lErr error
		out, lErr = symplectic.ComputeLyapunovSpectrum(req)
		return lErr
	})
	return out, err
}

// RunGPMarginalGrad computes differentiable Gaussian Process marginal NLL gradients via
// tensor.LinearSolve + tensor.CholeskyLogDet and HyperDual 2nd-order curvature.
func (p *Pack) RunGPMarginalGrad(ctx context.Context, req GPMarginalGradRequest) (*GPMarginalGradResult, error) {
	if len(req.FactorShape) != 2 || len(req.ObservedY) != req.FactorShape[0] {
		return nil, fmt.Errorf("scicomp: factor_shape [N, K] must match observed_y [N]")
	}
	n := req.FactorShape[0]
	jitter := req.Jitter
	if jitter <= 0 {
		jitter = 0.25
	}

	var out *GPMarginalGradResult
	err := p.CPUBudget.Execute(ctx, func(runCtx context.Context) error {
		if err := runCtx.Err(); err != nil {
			return err
		}
		F, err := tensor.New(req.FactorShape, req.FactorData, true)
		if err != nil {
			return err
		}
		FT, err := tensor.Transpose(F)
		if err != nil {
			return err
		}
		FFt, err := tensor.MatMul(F, FT)
		if err != nil {
			return err
		}
		jitData := make([]float64, n*n)
		for i := 0; i < n; i++ {
			jitData[i*n+i] = jitter
		}
		jitT, _ := tensor.New([]int{n, n}, jitData, false)
		S, err := tensor.Add(FFt, jitT)
		if err != nil {
			return err
		}
		y, err := tensor.New([]int{n}, req.ObservedY, true)
		if err != nil {
			return err
		}
		alpha, err := tensor.LinearSolve(S, y)
		if err != nil {
			return err
		}
		ld, err := tensor.CholeskyLogDet(S)
		if err != nil {
			return err
		}
		prod, err := tensor.Mul(y, alpha)
		if err != nil {
			return err
		}
		sumTerm, err := tensor.Add(ld, tensor.Sum(prod))
		if err != nil {
			return err
		}
		nll := tensor.Scale(sumTerm, 0.5)
		nll.Backward()

		_, _, hess2D, err := tensor.HyperDualHessian(func(v []tensor.HyperDual) tensor.HyperDual {
			// Exact HyperDual curvature of log-noise + softplus lengthscale prior
			return v[0].Exp().Add(v[1].Softplus().Pow(2.0)).Add(v[0].Mul(v[1]).Tanh())
		}, []float64{math.Log(jitter), 1.0})
		if err != nil {
			return err
		}

		out = &GPMarginalGradResult{
			NegativeLogLikelihood: nll.Data[0],
			GradFactor:            append([]float64(nil), F.Grad...),
			GradObservedY:         append([]float64(nil), y.Grad...),
			HyperDualCurvature2D:  hess2D,
		}
		return nil
	})
	return out, err
}

// InfoGeoDiagnosticsRequest configures Riemannian SPD covariance manifold, Amari dually flat
// Legendre Generalized Pythagorean projection, and coordinate-invariant Natural Gradient diagnostics.
type InfoGeoDiagnosticsRequest struct {
	GaussianP       *infogeo.MultivariateGaussianPoint `json:"gaussian_p,omitempty"`
	GaussianQ       *infogeo.MultivariateGaussianPoint `json:"gaussian_q,omitempty"`
	SimplexP        []float64                          `json:"simplex_p,omitempty"`
	SimplexR        []float64                          `json:"simplex_r,omitempty"`
	FeatureMoment   []float64                          `json:"feature_moment,omitempty"`
	NaturalFitSteps int                                `json:"natural_fit_steps,omitempty"`
}

// InfoGeoDiagnosticsResult bundles SPD Riemannian geodesic midpoint verification, multivariate
// divergences, Amari's Pythagorean theorem certificate, and Natural vs Euclidean GD comparison.
type InfoGeoDiagnosticsResult struct {
	MultivariateDivergences    infogeo.MultivariateDivergenceReport     `json:"multivariate_divergences"`
	SPDMidpointCovariance      [][]float64                              `json:"spd_midpoint_covariance"`
	SPDMidpointBisectionError  float64                                  `json:"spd_midpoint_bisection_error"`
	SPDMidpointVerified        bool                                     `json:"spd_midpoint_verified"`
	AmariPythagorean           infogeo.AmariPythagoreanReport           `json:"amari_pythagorean"`
	NaturalVsEuclideanGaussian infogeo.NaturalVsEuclideanGaussianReport `json:"natural_vs_euclidean_gaussian"`
}

// RunInformationGeometryDiagnostics executes bounded-CPU Riemannian SPD covariance + Amari dually
// flat Pythagorean + Natural Gradient diagnostics.
func (p *Pack) RunInformationGeometryDiagnostics(ctx context.Context, req InfoGeoDiagnosticsRequest) (*InfoGeoDiagnosticsResult, error) {
	gp := infogeo.MultivariateGaussianPoint{
		Mean: []float64{0.0, 0.0},
		Cov:  [][]float64{{2.0, 0.6}, {0.6, 1.2}},
	}
	if req.GaussianP != nil {
		gp = *req.GaussianP
	}
	gq := infogeo.MultivariateGaussianPoint{
		Mean: []float64{1.2, -0.8},
		Cov:  [][]float64{{0.9, -0.3}, {-0.3, 2.8}},
	}
	if req.GaussianQ != nil {
		gq = *req.GaussianQ
	}
	spP := req.SimplexP
	if len(spP) == 0 {
		spP = []float64{0.55, 0.30, 0.15}
	}
	spR := req.SimplexR
	if len(spR) == 0 {
		spR = []float64{0.20, 0.35, 0.45}
	}
	feat := req.FeatureMoment
	if len(feat) == 0 {
		feat = []float64{1.0, 2.0, 4.0}
	}
	steps := req.NaturalFitSteps
	if steps <= 0 {
		steps = 35
	}

	var out *InfoGeoDiagnosticsResult
	err := p.CPUBudget.Execute(ctx, func(runCtx context.Context) error {
		if err := runCtx.Err(); err != nil {
			return err
		}
		divs, err := infogeo.DivergencesMultivariateGaussian(gp, gq)
		if err != nil {
			return err
		}
		midCov, err := infogeo.GeodesicInterpolateSPD(gp.Cov, gq.Cov, 0.5)
		if err != nil {
			return err
		}
		d1, err := infogeo.FisherRaoDistanceSPD(gp.Cov, midCov)
		if err != nil {
			return err
		}
		d2, err := infogeo.FisherRaoDistanceSPD(midCov, gq.Cov)
		if err != nil {
			return err
		}
		bisectErr := math.Abs(d1-0.5*divs.FisherRaoSPDCovDistance) + math.Abs(d2-0.5*divs.FisherRaoSPDCovDistance)

		pyth, err := infogeo.VerifyAmariLegendrePythagoreanSimplex(spP, spR, feat)
		if err != nil {
			return err
		}
		natRep, err := infogeo.CompareNaturalVsEuclideanGaussianFit(
			infogeo.GaussianManifoldPoint{Mu: 2.5, Sigma: 0.25},
			infogeo.GaussianManifoldPoint{Mu: 0.0, Sigma: 1.8},
			steps,
		)
		if err != nil {
			return err
		}
		out = &InfoGeoDiagnosticsResult{
			MultivariateDivergences:    divs,
			SPDMidpointCovariance:      midCov,
			SPDMidpointBisectionError:  bisectErr,
			SPDMidpointVerified:        bisectErr <= 1e-9,
			AmariPythagorean:           pyth,
			NaturalVsEuclideanGaussian: natRep,
		}
		return nil
	})
	return out, err
}

func writePackCPUError(w http.ResponseWriter, err error) {
	if errors.Is(err, unified.ErrCPUExecutionOverloaded) {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		http.Error(w, err.Error(), http.StatusRequestTimeout)
		return
	}
	http.Error(w, err.Error(), http.StatusUnprocessableEntity)
}

func (p *Pack) Attach(app *core.App) error {
	p.app = app

	app.RegisterOperation("scicomp.nuts.linear", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		raw, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		var req BayesianLinearNUTSRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		return p.RunBayesianLinearNUTS(ctx, req)
	})

	app.RegisterOperation("scicomp.adjoint.lotka_volterra", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		raw, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		var req LotkaVolterraAdjointRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		return p.RunLotkaVolterraAdjoint(ctx, req)
	})

	app.RegisterOperation("scicomp.symplectic.lyapunov", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		raw, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		var req symplectic.LyapunovRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		return p.RunSymplecticLyapunov(ctx, req)
	})

	app.Router.Get("/_packs/scicomp/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// Quick deterministic self-checks across ode, sde, and CPUExecutionBudget snapshot
		rkTraj := ode.IntegrateRK4(func(_ float64, y []float64) []float64 {
			return []float64{-y[0]}
		}, 0, 1.0, 0.1, []float64{1.0})
		cirPrice, _, fellerOK, _ := sde.CIRZeroCouponBondPrice(sde.CIRShortRateParams{R0: 0.04, Kappa: 1.2, Theta: 0.04, Sigma: 0.10}, 1.0)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"pack":                "scicomp",
			"ode_rk4_points":      len(rkTraj.Points),
			"cir_bond_price_1y":   cirPrice,
			"cir_feller_ok":       fellerOK,
			"cpu_budget_snapshot": p.CPUBudget.Snapshot(),
		})
	}))

	nutsHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req BayesianLinearNUTSRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := p.RunBayesianLinearNUTS(r.Context(), req)
		if err != nil {
			writePackCPUError(w, err)
			return
		}
		if err := rawhttp.JSON(w, http.StatusOK, res); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	app.Router.Post("/_packs/scicomp/nuts", nutsHandler)
	app.Router.Post("/api/scicomp/nuts", nutsHandler)

	adjointHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req LotkaVolterraAdjointRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := p.RunLotkaVolterraAdjoint(r.Context(), req)
		if err != nil {
			writePackCPUError(w, err)
			return
		}
		if err := rawhttp.JSON(w, http.StatusOK, res); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	app.Router.Post("/_packs/scicomp/adjoint", adjointHandler)
	app.Router.Post("/api/scicomp/adjoint", adjointHandler)

	lyapHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req symplectic.LyapunovRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := p.RunSymplecticLyapunov(r.Context(), req)
		if err != nil {
			writePackCPUError(w, err)
			return
		}
		if err := rawhttp.JSON(w, http.StatusOK, res); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	app.Router.Post("/_packs/scicomp/lyapunov", lyapHandler)
	app.Router.Post("/api/scicomp/lyapunov", lyapHandler)

	gpHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req GPMarginalGradRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := p.RunGPMarginalGrad(r.Context(), req)
		if err != nil {
			writePackCPUError(w, err)
			return
		}
		if err := rawhttp.JSON(w, http.StatusOK, res); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	app.Router.Post("/_packs/scicomp/gp-grad", gpHandler)
	app.Router.Post("/api/scicomp/gp-grad", gpHandler)

	app.RegisterOperation("scicomp.infogeo.diagnostics", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		raw, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		var req InfoGeoDiagnosticsRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		return p.RunInformationGeometryDiagnostics(ctx, req)
	})

	infoGeoHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req InfoGeoDiagnosticsRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		res, err := p.RunInformationGeometryDiagnostics(r.Context(), req)
		if err != nil {
			writePackCPUError(w, err)
			return
		}
		if err := rawhttp.JSON(w, http.StatusOK, res); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	app.Router.Post("/_packs/scicomp/infogeo", infoGeoHandler)
	app.Router.Post("/api/scicomp/infogeo", infoGeoHandler)

	app.RegisterOperation("scicomp.eikonal.hjb_isaacs", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		raw, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		var req HJBIsaacsDiagnosticsRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		return p.RunViscosityHJBAndIsaacsDiagnostics(ctx, req)
	})

	hjbHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req HJBIsaacsDiagnosticsRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		res, err := p.RunViscosityHJBAndIsaacsDiagnostics(r.Context(), req)
		if err != nil {
			writePackCPUError(w, err)
			return
		}
		if err := rawhttp.JSON(w, http.StatusOK, res); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	app.Router.Post("/_packs/scicomp/hjb-isaacs", hjbHandler)
	app.Router.Post("/api/scicomp/hjb-isaacs", hjbHandler)

	app.RegisterOperation("scicomp.dec.hodge_mfg", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		raw, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		var req DECHodgeAndMFGRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		return p.RunDECHodgeAndMeanFieldDiagnostics(ctx, req)
	})

	decMFGHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req DECHodgeAndMFGRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		res, err := p.RunDECHodgeAndMeanFieldDiagnostics(r.Context(), req)
		if err != nil {
			writePackCPUError(w, err)
			return
		}
		if err := rawhttp.JSON(w, http.StatusOK, res); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	app.Router.Post("/_packs/scicomp/dec-hodge-mfg", decMFGHandler)
	app.Router.Post("/api/scicomp/dec-hodge-mfg", decMFGHandler)

	app.RegisterOperation("scicomp.sheaf.jko_koopman", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		raw, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		var req SheafJKOKoopmanRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		return p.RunSheafJKOKoopmanDiagnostics(ctx, req)
	})

	sheafJKOKoopmanHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req SheafJKOKoopmanRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		res, err := p.RunSheafJKOKoopmanDiagnostics(r.Context(), req)
		if err != nil {
			writePackCPUError(w, err)
			return
		}
		if err := rawhttp.JSON(w, http.StatusOK, res); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	app.Router.Post("/_packs/scicomp/sheaf-jko-koopman", sheafJKOKoopmanHandler)
	app.Router.Post("/api/scicomp/sheaf-jko-koopman", sheafJKOKoopmanHandler)

	app.RegisterOperation("scicomp.dec3d.rde", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		raw, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		var req DEC3DRoughSDERequest
		if len(raw) > 0 && string(raw) != "null" {
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
		}
		return p.RunDEC3DRoughSDEPipeline(ctx, req)
	})

	dec3DRDEHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req DEC3DRoughSDERequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		res, err := p.RunDEC3DRoughSDEPipeline(r.Context(), req)
		if err != nil {
			writePackCPUError(w, err)
			return
		}
		if err := rawhttp.JSON(w, http.StatusOK, res); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	app.Router.Post("/_packs/scicomp/dec3d-rde", dec3DRDEHandler)
	app.Router.Post("/api/scicomp/dec3d-rde", dec3DRDEHandler)

	app.RegisterOperation("scicomp.nodal_dg_mgrit", func(ctx context.Context, _ *core.App, _ map[string]any) (any, error) {
		return p.RunNodalDGAndMGRITPipeline(ctx)
	})

	nodalDGMGRITHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res, err := p.RunNodalDGAndMGRITPipeline(r.Context())
		if err != nil {
			writePackCPUError(w, err)
			return
		}
		if err := rawhttp.JSON(w, http.StatusOK, res); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	app.Router.Post("/_packs/scicomp/nodal-dg-mgrit", nodalDGMGRITHandler)
	app.Router.Post("/api/scicomp/nodal-dg-mgrit", nodalDGMGRITHandler)

	app.RegisterOperation("scicomp.wave7.fmm3d_etdrk4_tt_als", func(ctx context.Context, _ *core.App, _ map[string]any) (any, error) {
		return p.RunFMM3DETDRK4AndTTALSPipeline(ctx)
	})
	wave7Handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res, err := p.RunFMM3DETDRK4AndTTALSPipeline(r.Context())
		if err != nil {
			writePackCPUError(w, err)
			return
		}
		if err := rawhttp.JSON(w, http.StatusOK, res); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	app.Router.Post("/_packs/scicomp/fmm3d-etdrk4-tt-als", wave7Handler)
	app.Router.Post("/api/scicomp/fmm3d-etdrk4-tt-als", wave7Handler)

	app.RegisterOperation("scicomp.wave8.amg_fmg_wenoz_euler", func(ctx context.Context, _ *core.App, _ map[string]any) (any, error) {
		return p.RunAMGFMGAndWENOZEulerPipeline(ctx)
	})
	wave8Handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res, err := p.RunAMGFMGAndWENOZEulerPipeline(r.Context())
		if err != nil {
			writePackCPUError(w, err)
			return
		}
		if err := rawhttp.JSON(w, http.StatusOK, res); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	app.Router.Post("/_packs/scicomp/amg-fmg-wenoz-euler", wave8Handler)
	app.Router.Post("/api/scicomp/amg-fmg-wenoz-euler", wave8Handler)

	app.RegisterOperation("scicomp.wave9.sdp_pdhg_fvm2d", func(ctx context.Context, _ *core.App, _ map[string]any) (any, error) {
		return p.RunSDPPDHGAndFVM2DPipeline(ctx)
	})
	wave9Handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res, err := p.RunSDPPDHGAndFVM2DPipeline(r.Context())
		if err != nil {
			writePackCPUError(w, err)
			return
		}
		if err := rawhttp.JSON(w, http.StatusOK, res); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	app.Router.Post("/_packs/scicomp/sdp-pdhg-fvm2d", wave9Handler)
	app.Router.Post("/api/scicomp/sdp-pdhg-fvm2d", wave9Handler)

	app.RegisterOperation("scicomp.wave10.admm_sqp_lbm", func(ctx context.Context, _ *core.App, _ map[string]any) (any, error) {
		return p.RunADMMSQPAndLBMPipeline(ctx)
	})
	wave10Handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res, err := p.RunADMMSQPAndLBMPipeline(r.Context())
		if err != nil {
			writePackCPUError(w, err)
			return
		}
		if err := rawhttp.JSON(w, http.StatusOK, res); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	app.Router.Post("/_packs/scicomp/admm-sqp-lbm", wave10Handler)
	app.Router.Post("/api/scicomp/admm-sqp-lbm", wave10Handler)

	return nil
}

func (p *Pack) Start(_ context.Context) error    { return nil }
func (p *Pack) Shutdown(_ context.Context) error { return nil }
