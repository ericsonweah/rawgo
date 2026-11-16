package scicomp

import (
	"context"
	"fmt"
	"math"

	"github.com/ericsonweah/rawgo/primitives/multigrid"
	"github.com/ericsonweah/rawgo/primitives/weno"
)

// AMGFMGWENOZEulerReport summarizes end-to-end verification of SciComp Pack Wave 8:
//   - multigrid v0.2.0 (Ruge-Stuben AMG + AMGCG on 10^4:1 high-contrast 2D elliptic PDE + Bicubic Geometric FMG O(h^2))
//   - weno v0.2.0 (Borges 5th-order WENO-Z reconstruction + 1D Compressible Euler HLLC + SSP-RK3 Sod shock tube)
type AMGFMGWENOZEulerReport struct {
	MultigridVersion              string  `json:"multigrid_version"`
	WENOVersion                   string  `json:"weno_version"`
	AMGLevels                     int     `json:"amg_levels"`
	AMGOperatorComplexity         float64 `json:"amg_operator_complexity"`
	AMGStandaloneIterations       int     `json:"amg_standalone_iterations"`
	AMGCGIterations               int     `json:"amgcg_iterations"`
	AMGCGRelativeResidual         float64 `json:"amgcg_relative_residual"`
	AMGCGConverged                bool    `json:"amgcg_converged"`
	FMGFinestGridSize             int     `json:"fmg_finest_grid_size"`
	FMGDiscretizationL2Error      float64 `json:"fmg_discretization_l2_error"`
	FMGScaledH2ErrorRatio         float64 `json:"fmg_scaled_h2_error_ratio"`
	WENOZLinearInterfaceExact     bool    `json:"wenoz_linear_interface_exact"`
	EulerNumCells                 int     `json:"euler_num_cells"`
	EulerSteps                    int     `json:"euler_steps"`
	EulerPositivityPreserved      bool    `json:"euler_positivity_preserved"`
	EulerMaxConservationDefect    float64 `json:"euler_max_conservation_defect"`
	EulerSodDensityL1Error        float64 `json:"euler_sod_density_l1_error"`
	AllCertified                  bool    `json:"all_certified"`
}

// RunAMGFMGAndWENOZEulerPipeline executes the SciComp Wave 8 pipeline inside the pack's CPUExecutionBudget.
func (p *Pack) RunAMGFMGAndWENOZEulerPipeline(ctx context.Context) (*AMGFMGWENOZEulerReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var out *AMGFMGWENOZEulerReport
	err := p.CPUBudget.Execute(ctx, func(runCtx context.Context) error {
		var rErr error
		out, rErr = ExecuteAMGFMGAndWENOZEulerSuite(runCtx)
		return rErr
	})
	return out, err
}

// ExecuteAMGFMGAndWENOZEulerSuite runs the standalone SciComp Wave 8 multigrid and hyperbolic conservation-law suite.
func ExecuteAMGFMGAndWENOZEulerSuite(ctx context.Context) (*AMGFMGWENOZEulerReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// 1. Multigrid v0.2.0: Ruge-Stuben AMG + AMGCG on 10^4:1 high-contrast 2D elliptic operator + Bicubic FMG2D.
	kappa := func(x, y float64) float64 {
		if x >= 0.25 && x <= 0.75 && y >= 0.25 && y <= 0.75 {
			return 1e4
		}
		return 1.0
	}
	A := multigrid.BuildHighContrastElliptic2DCSR(24, 24, kappa)
	rhs := make([]float64, A.Rows)
	for i := range rhs {
		rhs[i] = 1.0 + 0.5*math.Sin(float64(i+1)*0.11)
	}

	amgH, err := multigrid.BuildAMGHierarchy(A, multigrid.AMGConfig{
		Theta:         0.25,
		PreSmooth:     1,
		PostSmooth:    1,
		MaxIterations: 60,
		Tolerance:     1e-10,
	})
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave8: BuildAMGHierarchy: %w", err)
	}
	amgRes, err := multigrid.SolveAMG(amgH, rhs, nil)
	if err != nil || !amgRes.Converged || amgRes.RelativeResidual >= 1e-9 {
		return nil, fmt.Errorf("scicomp/wave8: SolveAMG failed: res=%+v err=%v", amgRes, err)
	}
	amgcgRes, err := multigrid.SolveAMGCG(amgH, rhs, nil)
	if err != nil || !amgcgRes.Converged || amgcgRes.RelativeResidual >= 1e-10 {
		return nil, fmt.Errorf("scicomp/wave8: SolveAMGCG failed: res=%+v err=%v", amgcgRes, err)
	}

	fmgRes, err := multigrid.SolveFMG2D(multigrid.FMG2DRequest{
		Levels:           5,
		VCyclesPerLevel:  1,
		PreSmooth:        2,
		PostSmooth:       2,
		FMGInterpolation: "bicubic",
		ModeX:            1,
		ModeY:            1,
	})
	if err != nil || fmgRes.FinestGridSize != 33 || fmgRes.DiscretizationL2Error >= 1e-3 {
		return nil, fmt.Errorf("scicomp/wave8: SolveFMG2D failed: res=%+v err=%v", fmgRes, err)
	}

	// 2. WENO v0.2.0: 5th-order Borges WENO-Z interface reconstruction + 1D Euler HLLC + SSP-RK3 Sod shock tube.
	wenoInterface := weno.ReconstructWENOZ5(1.0, 2.0, 3.0, 4.0, 5.0, 1e-14)
	wenoExact := math.Abs(wenoInterface-3.5) < 1e-12
	if !wenoExact {
		return nil, fmt.Errorf("scicomp/wave8: ReconstructWENOZ5 linear interface got %.15f, want 3.5", wenoInterface)
	}

	eulerRes, err := weno.SolveEuler1DWENOZ(weno.Euler1DConfig{
		NumCells:       200,
		FinalTime:      0.16,
		CFL:            0.45,
		Gamma:          1.4,
		Boundary:       "outflow",
		Reconstruction: "characteristic",
	})
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave8: SolveEuler1DWENOZ: %w", err)
	}
	exactSod, err := weno.ExactSodRiemannSolution(eulerRes.CellCenters, eulerRes.FinalTime)
	if err != nil || len(exactSod) != len(eulerRes.Density) {
		return nil, fmt.Errorf("scicomp/wave8: ExactSodRiemannSolution: %w", err)
	}
	sodDensityL1 := 0.0
	for i, ex := range exactSod {
		sodDensityL1 += math.Abs(eulerRes.Density[i]-ex.Rho) * eulerRes.DX
	}
	if !eulerRes.PositivityPreserved || eulerRes.MaxInteriorConservationDefect >= 1e-11 || sodDensityL1 >= 0.025 {
		return nil, fmt.Errorf("scicomp/wave8: Euler1DWENOZ Sod verification failed: pos=%v defect=%e l1=%e",
			eulerRes.PositivityPreserved, eulerRes.MaxInteriorConservationDefect, sodDensityL1)
	}

	allOK := amgRes.Converged && amgcgRes.Converged && fmgRes.DiscretizationL2Error < 1e-3 &&
		wenoExact && eulerRes.PositivityPreserved && sodDensityL1 < 0.025

	return &AMGFMGWENOZEulerReport{
		MultigridVersion:           multigrid.Version,
		WENOVersion:                weno.Version,
		AMGLevels:                  amgcgRes.Levels,
		AMGOperatorComplexity:      amgcgRes.OperatorComplexity,
		AMGStandaloneIterations:    amgRes.Iterations,
		AMGCGIterations:            amgcgRes.Iterations,
		AMGCGRelativeResidual:      amgcgRes.RelativeResidual,
		AMGCGConverged:             amgcgRes.Converged,
		FMGFinestGridSize:          fmgRes.FinestGridSize,
		FMGDiscretizationL2Error:   fmgRes.DiscretizationL2Error,
		FMGScaledH2ErrorRatio:      fmgRes.ScaledH2ErrorRatio,
		WENOZLinearInterfaceExact:  wenoExact,
		EulerNumCells:              eulerRes.NumCells,
		EulerSteps:                 eulerRes.Steps,
		EulerPositivityPreserved:   eulerRes.PositivityPreserved,
		EulerMaxConservationDefect: eulerRes.MaxInteriorConservationDefect,
		EulerSodDensityL1Error:     sodDensityL1,
		AllCertified:               allOK,
	}, nil
}
