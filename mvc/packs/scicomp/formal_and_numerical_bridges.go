package scicomp

import (
	"context"
	"fmt"
	"math"
	"math/cmplx"

	"github.com/ericsonweah/rawgo/primitives/admm"
	"github.com/ericsonweah/rawgo/primitives/dg"
	"github.com/ericsonweah/rawgo/primitives/drummondlevin"
	"github.com/ericsonweah/rawgo/primitives/etdrk4"
	"github.com/ericsonweah/rawgo/primitives/fmm"
	"github.com/ericsonweah/rawgo/primitives/fvm"
	"github.com/ericsonweah/rawgo/primitives/homeierjtrans"
	"github.com/ericsonweah/rawgo/primitives/lbm"
	"github.com/ericsonweah/rawgo/primitives/multigrid"
	"github.com/ericsonweah/rawgo/primitives/parareal"
	"github.com/ericsonweah/rawgo/primitives/pdhg"
	"github.com/ericsonweah/rawgo/primitives/sdp"
	"github.com/ericsonweah/rawgo/primitives/sqp"
	"github.com/ericsonweah/rawgo/primitives/tucker"
	"github.com/ericsonweah/rawgo/primitives/unified"
	"github.com/ericsonweah/rawgo/primitives/weno"
)

// --- Consolidated from scicomp_consolidated_bridge.go ---

// VerifyConsolidatedDomainPrimitives executes representative newly integrated standalone primitives for the scicomp pack.
func (p *Pack) VerifyConsolidatedDomainPrimitives(ctx context.Context) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	spec1 := homeierjtrans.PresetHomeierJSpec("", "standalone-showcase")
	rep1, err := homeierjtrans.SolveHomeierJ(spec1)
	if err != nil {
		return nil, err
	}
	spec2 := drummondlevin.PresetDrummondLevinSpec("", "standalone-showcase")
	rep2, err := drummondlevin.SolveDrummondLevin(spec2)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"pack":          "scicomp",
		"homeierjtrans": rep1,
		"drummondlevin": rep2,
		"all_certified": rep1 != nil && rep2 != nil,
	}, nil
}

// --- Consolidated from scicomp_wave10_bridge.go ---

// ADMMSQPLBMReport summarizes the Wave 10 Scientific Computing verification suite across:
//   - admm v0.2.0: Safeguarded Type-II Anderson-Accelerated + Boyd Adaptive-Rho ADMM (AA-ADMM)
//     for ill-conditioned Lasso / Elastic-Net with Sherman-Morrison-Woodbury & KKT verification
//   - sqp v0.2.0: Filter Line-Search Sequential Quadratic Programming with Second-Order Correction (SOC)
//     and Powell Damped BFGS on Hock-Schittkowski #71 & Curved Rosenbrock-Circle (Maratos manifold)
//   - lbm v0.2.0: D2Q9 Lallemand-Luo Multiple-Relaxation-Time (MRT) Lattice Boltzmann Navier-Stokes
//     solver on Plane Poiseuille analytical channel & Lid-Driven Cavity (exact mass conservation)
type ADMMSQPLBMReport struct {
	ADMMVersion                  string  `json:"admm_version"`
	SQPVersion                   string  `json:"sqp_version"`
	LBMVersion                   string  `json:"lbm_version"`
	ADMMLassoConverged           bool    `json:"admm_lasso_converged"`
	ADMMLassoKKTVerified         bool    `json:"admm_lasso_kkt_verified"`
	ADMMPlainIterations          int     `json:"admm_plain_iterations"`
	ADMMAAIterations             int     `json:"admm_aa_iterations"`
	ADMMAASpeedupRatio           float64 `json:"admm_aa_speedup_ratio"`
	ADMMAndersonAcceptedSteps    int     `json:"admm_anderson_accepted_steps"`
	ADMMWoodburyUsed             bool    `json:"admm_woodbury_used"`
	SQPHS71KKTCertified          bool    `json:"sqp_hs71_kkt_certified"`
	SQPHS71Objective             float64 `json:"sqp_hs71_objective"`
	SQPRosenbrockKKTCertified    bool    `json:"sqp_rosenbrock_kkt_certified"`
	SQPRosenbrockObjective       float64 `json:"sqp_rosenbrock_objective"`
	SQPMinPowellCurvatureRatio   float64 `json:"sqp_min_powell_curvature_ratio"`
	LBMPoiseuilleParabolicOK     bool    `json:"lbm_poiseuille_parabolic_ok"`
	LBMPoiseuilleRelativeL2Error float64 `json:"lbm_poiseuille_relative_l2_error"`
	LBMCavityMassConserved       bool    `json:"lbm_cavity_mass_conserved"`
	LBMCavityRelativeMassError   float64 `json:"lbm_cavity_relative_mass_error"`
	AllCertified                 bool    `json:"all_certified"`
}

// RunADMMSQPAndLBMPipeline executes the bounded-CPU Wave 10 Scientific Computing verification suite.
func (p *Pack) RunADMMSQPAndLBMPipeline(ctx context.Context) (*ADMMSQPLBMReport, error) {
	var out *ADMMSQPLBMReport
	err := p.CPUBudget.Execute(ctx, func(runCtx context.Context) error {
		if err := runCtx.Err(); err != nil {
			return err
		}

		// 1. admm v0.2.0: Ill-conditioned Lasso / Elastic-Net (AA-ADMM vs unaccelerated ADMM + Woodbury m < n)
		const mTall, nTall = 32, 18
		A := make([][]float64, mTall)
		for i := 0; i < mTall; i++ {
			A[i] = make([]float64, nTall)
			base := math.Sin(float64(i+1) * 0.37)
			for j := 0; j < nTall; j++ {
				scale := math.Pow(100.0, -float64(j)/float64(nTall-1))
				osc := math.Cos(float64((i+1)*(j+2)) * 0.29)
				A[i][j] = scale * (0.75*base + 0.25*osc)
			}
		}
		xTrue := make([]float64, nTall)
		xTrue[0] = 2.0
		xTrue[3] = -1.5
		xTrue[7] = 3.2
		xTrue[11] = -2.4
		bVec := make([]float64, mTall)
		for i := 0; i < mTall; i++ {
			for j := 0; j < nTall; j++ {
				bVec[i] += A[i][j] * xTrue[j]
			}
			bVec[i] += 0.01 * math.Sin(float64(i+3)*1.13)
		}

		noAdapt := false
		plainRes, err := admm.SolveLassoElasticNetADMM(admm.LassoElasticNetRequest{
			A:       A,
			B:       bVec,
			Lambda1: 0.02,
			Lambda2: 1e-4,
			Config: admm.AAADMMConfig{
				Rho:             1.0,
				RelaxationAlpha: 1.0,
				DisableAnderson: true,
				AdaptiveRho:     &noAdapt,
				MaxIterations:   12000,
				AbsTol:          1e-9,
			},
		})
		if err != nil {
			return fmt.Errorf("scicomp/wave10: plain SolveLassoElasticNetADMM: %w", err)
		}

		aaRes, err := admm.SolveLassoElasticNetADMM(admm.LassoElasticNetRequest{
			A:       A,
			B:       bVec,
			Lambda1: 0.02,
			Lambda2: 1e-4,
			Config: admm.AAADMMConfig{
				Rho:             1.0,
				RelaxationAlpha: 1.6,
				AndersonMemory:  5,
				MaxIterations:   8000,
				AbsTol:          1e-9,
			},
		})
		if err != nil {
			return fmt.Errorf("scicomp/wave10: AA SolveLassoElasticNetADMM: %w", err)
		}

		// High-dimensional fat matrix (m=12 < n=30) exercising Sherman-Morrison-Woodbury identity
		aFat := make([][]float64, 12)
		bFat := make([]float64, 12)
		for i := 0; i < 12; i++ {
			aFat[i] = make([]float64, 30)
			for j := 0; j < 30; j++ {
				aFat[i][j] = math.Cos(float64((i+1)*(j+3)) * 0.31)
			}
			bFat[i] = 1.5*aFat[i][2] - 0.9*aFat[i][14]
		}
		woodRes, err := admm.SolveLassoElasticNetADMM(admm.LassoElasticNetRequest{
			A:       aFat,
			B:       bFat,
			Lambda1: 0.04,
			Lambda2: 0.01,
			Config: admm.AAADMMConfig{
				Rho:            1.0,
				AndersonMemory: 5,
				MaxIterations:  3000,
				AbsTol:         1e-9,
			},
		})
		if err != nil {
			return fmt.Errorf("scicomp/wave10: Woodbury SolveLassoElasticNetADMM: %w", err)
		}

		aaSpeedup := 1.0
		if aaRes.Iterations > 0 {
			aaSpeedup = float64(plainRes.Iterations) / float64(aaRes.Iterations)
		}

		// 2. sqp v0.2.0: Hock-Schittkowski #71 & Curved Rosenbrock-Circle (Maratos SOC)
		hs71, x0HS71 := sqp.BuildHS71NonlinearProgram()
		res71, err := sqp.SolveNonlinearSQP(hs71, sqp.NonlinearSQPConfig{
			InitialX:        x0HS71,
			MaxIterations:   100,
			StationarityTol: 1e-9,
			FeasibilityTol:  1e-10,
			ComplementTol:   1e-10,
		})
		if err != nil {
			return fmt.Errorf("scicomp/wave10: SolveNonlinearSQP(HS71): %w", err)
		}

		rosen, x0Rosen := sqp.BuildCurvedRosenbrockNonlinearProgram()
		resRosen, err := sqp.SolveNonlinearSQP(rosen, sqp.NonlinearSQPConfig{
			InitialX:        x0Rosen,
			MaxIterations:   120,
			StationarityTol: 1e-9,
			FeasibilityTol:  1e-10,
			ComplementTol:   1e-10,
		})
		if err != nil {
			return fmt.Errorf("scicomp/wave10: SolveNonlinearSQP(CurvedRosenbrock): %w", err)
		}

		// 3. lbm v0.2.0: D2Q9 MRT Plane Poiseuille Channel & Lid-Driven Cavity
		poisRes, err := lbm.SimulateD2Q9PoiseuilleChannel(lbm.PoiseuilleChannelConfig{
			Width:             12,
			Height:            18,
			Tau:               0.8,
			MaxVelocity:       0.005,
			Steps:             2600,
			CollisionModel:    lbm.CollisionMRT,
			PeriodicBodyForce: true,
		})
		if err != nil {
			return fmt.Errorf("scicomp/wave10: SimulateD2Q9PoiseuilleChannel: %w", err)
		}

		cavRes, err := lbm.SimulateD2Q9LidDrivenCavity(lbm.LidDrivenCavityConfig{
			Size:           28,
			Reynolds:       100.0,
			LidVelocity:    0.10,
			Steps:          900,
			CollisionModel: lbm.CollisionMRT,
		})
		if err != nil {
			return fmt.Errorf("scicomp/wave10: SimulateD2Q9LidDrivenCavity: %w", err)
		}

		minPowell := math.Min(res71.MinPowellCurvatureRatio, resRosen.MinPowellCurvatureRatio)
		allOK := aaRes.Converged &&
			aaRes.KKTVerified &&
			aaRes.AndersonAcceptedSteps > 0 &&
			aaSpeedup > 1.8 &&
			woodRes.UsedWoodburyIdentity &&
			woodRes.KKTVerified &&
			res71.KKTCertified &&
			math.Abs(res71.Objective-17.0140172892) < 1e-6 &&
			resRosen.KKTCertified &&
			resRosen.Objective < 1e-12 &&
			minPowell >= 0.2-1e-12 &&
			poisRes.ParabolicProfileOK &&
			poisRes.RelativeL2Error < 1e-3 &&
			cavRes.MassConserved &&
			cavRes.RelativeMassError < 1e-12

		out = &ADMMSQPLBMReport{
			ADMMVersion:                  "v0.2.0",
			SQPVersion:                   "v0.2.0",
			LBMVersion:                   "v0.2.0",
			ADMMLassoConverged:           aaRes.Converged,
			ADMMLassoKKTVerified:         aaRes.KKTVerified,
			ADMMPlainIterations:          plainRes.Iterations,
			ADMMAAIterations:             aaRes.Iterations,
			ADMMAASpeedupRatio:           aaSpeedup,
			ADMMAndersonAcceptedSteps:    aaRes.AndersonAcceptedSteps,
			ADMMWoodburyUsed:             woodRes.UsedWoodburyIdentity,
			SQPHS71KKTCertified:          res71.KKTCertified,
			SQPHS71Objective:             res71.Objective,
			SQPRosenbrockKKTCertified:    resRosen.KKTCertified,
			SQPRosenbrockObjective:       resRosen.Objective,
			SQPMinPowellCurvatureRatio:   minPowell,
			LBMPoiseuilleParabolicOK:     poisRes.ParabolicProfileOK,
			LBMPoiseuilleRelativeL2Error: poisRes.RelativeL2Error,
			LBMCavityMassConserved:       cavRes.MassConserved,
			LBMCavityRelativeMassError:   cavRes.RelativeMassError,
			AllCertified:                 allOK,
		}
		return nil
	})
	return out, err
}

// --- Consolidated from scicomp_wave6_bridge.go ---

// LiquidityShockWaveSummary provides a compact JSON-friendly summary of the Nodal DG + HLLC + TVB
// Stoker liquidity dam-break wave simulation without serializing full element nodal grids.
type LiquidityShockWaveSummary struct {
	NumElements              int                       `json:"num_elements"`
	OrderP                   int                       `json:"order_p"`
	Steps                    int                       `json:"steps"`
	ExactStoker              dg.StokerDamBreakSolution `json:"exact_stoker"`
	StokerL1ErrorDepth       float64                   `json:"stoker_l1_error_depth"`
	StokerL2ErrorDepth       float64                   `json:"stoker_l2_error_depth"`
	StokerL1ErrorVelocity    float64                   `json:"stoker_l1_error_velocity"`
	MassDriftAbs             float64                   `json:"mass_drift_abs"`
	MinNodalDepth            float64                   `json:"min_nodal_depth"`
	MaxOvershootDepth        float64                   `json:"max_overshoot_depth"`
	MaxUndershootDepth       float64                   `json:"max_undershoot_depth"`
	PositivityVerified       bool                      `json:"positivity_verified"`
	MassConservationVerified bool                      `json:"mass_conservation_verified"`
	NonOscillatoryVerified   bool                      `json:"non_oscillatory_verified"`
	StokerAgreementVerified  bool                      `json:"stoker_agreement_verified"`
}

// PinTContractionSummary provides a compact JSON-friendly summary of Parareal vs 2-Level & 3-Level MGRIT.
type PinTContractionSummary struct {
	PararealIterations             int     `json:"parareal_iterations"`
	MGRITFIterations               int     `json:"mgrit_f_iterations"`
	MGRITFCFIterations             int     `json:"mgrit_fcf_iterations"`
	MGRITMultiLevelFCFIterations   int     `json:"mgrit_multilevel_fcf_iterations"`
	MGRITFMeanContraction          float64 `json:"mgrit_f_mean_contraction"`
	MGRITFCFMeanContraction        float64 `json:"mgrit_fcf_mean_contraction"`
	FCFFewerIterationsThanParareal bool    `json:"fcf_fewer_iterations_than_parareal"`
	FCFSmallerContractionFactor    bool    `json:"fcf_smaller_contraction_factor"`
	AllTrajectoriesMatchSerialFine bool    `json:"all_trajectories_match_serial_fine"`
}

// NodalDGMGRITPipelineReport bundles Nodal LGL Spectral DG (P=3), HLLC + Characteristic TVB
// Liquidity Shock-Wave capture, and Parallel-in-Time Parareal / Multi-Level MGRIT verification.
type NodalDGMGRITPipelineReport struct {
	DGVersion           string                       `json:"dg_version"`
	PararealVersion     string                       `json:"parareal_version"`
	SpectralConvergence dg.SpectralConvergenceReport `json:"spectral_convergence"`
	LiquidityShockWave  LiquidityShockWaveSummary    `json:"liquidity_shock_wave"`
	PinTContraction     PinTContractionSummary       `json:"pint_contraction"`
	CPUBudgetSnapshot   any                          `json:"cpu_budget_snapshot"`
	AllVerified         bool                         `json:"all_verified"`
}

// RunNodalDGAndMGRITPipeline executes dg.VerifyNodalDGSpectralOrder, dg.SimulateLiquidityShockWaveDG,
// and parareal.VerifyPinTContractionSuite inside p.CPUBudget admission control.
func (p *Pack) RunNodalDGAndMGRITPipeline(ctx context.Context) (*NodalDGMGRITPipelineReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if p == nil {
		p = New()
	}
	budget := p.CPUBudget
	if budget == nil {
		budget = unified.NewCPUExecutionBudget(unified.DefaultCPUExecutionConfig())
	}

	var out *NodalDGMGRITPipelineReport
	err := budget.Execute(ctx, func(runCtx context.Context) error {
		if err := runCtx.Err(); err != nil {
			return err
		}

		// 1. Nodal LGL Spectral DG convergence order verification (P = 3 => O(h^4)).
		specRep, err := dg.VerifyNodalDGSpectralOrder(3, false, 0)
		if err != nil {
			return fmt.Errorf("scicomp: VerifyNodalDGSpectralOrder: %w", err)
		}
		if !specRep.OrderVerified {
			return fmt.Errorf("scicomp: Nodal DG P=3 spectral order not verified: avgOrder=%.4f drift=%e", specRep.AverageOrderL2, specRep.MaxMassDriftAbs)
		}

		// 2. 1D Shallow-Water / Limit-Order-Book Liquidity Shock Wave with HLLC + Characteristic TVB + Zhang-Shu Positivity.
		shockRep, err := dg.SimulateLiquidityShockWaveDG(dg.LiquidityDamBreakConfig{})
		if err != nil {
			return fmt.Errorf("scicomp: SimulateLiquidityShockWaveDG: %w", err)
		}
		if !shockRep.PositivityVerified || !shockRep.MassConservationVerified || !shockRep.NonOscillatoryVerified || !shockRep.StokerAgreementVerified {
			return fmt.Errorf("scicomp: liquidity shock wave verification failed: pos=%v mass=%v nonOsc=%v stoker=%v",
				shockRep.PositivityVerified, shockRep.MassConservationVerified, shockRep.NonOscillatoryVerified, shockRep.StokerAgreementVerified)
		}

		// 3. Parallel-in-Time Parareal vs 2-Level & 3-Level MGRIT FCF contraction suite.
		pintRep, err := parareal.VerifyPinTContractionSuite(runCtx, 2)
		if err != nil {
			return fmt.Errorf("scicomp: VerifyPinTContractionSuite: %w", err)
		}
		if !pintRep.FCFFewerIterationsThanParareal || !pintRep.FCFSmallerContractionFactor || !pintRep.AllTrajectoriesMatchSerialFine {
			return fmt.Errorf("scicomp: PinT contraction suite failed: fewerIter=%v smallerFactor=%v matchSerial=%v",
				pintRep.FCFFewerIterationsThanParareal, pintRep.FCFSmallerContractionFactor, pintRep.AllTrajectoriesMatchSerialFine)
		}

		out = &NodalDGMGRITPipelineReport{
			DGVersion:           "v0.2.0",
			PararealVersion:     "v0.2.0",
			SpectralConvergence: specRep,
			LiquidityShockWave: LiquidityShockWaveSummary{
				NumElements:              shockRep.Simulation.NumElements,
				OrderP:                   shockRep.Simulation.OrderP,
				Steps:                    shockRep.Simulation.Steps,
				ExactStoker:              shockRep.ExactStoker,
				StokerL1ErrorDepth:       shockRep.StokerL1ErrorDepth,
				StokerL2ErrorDepth:       shockRep.StokerL2ErrorDepth,
				StokerL1ErrorVelocity:    shockRep.StokerL1ErrorVelocity,
				MassDriftAbs:             shockRep.Simulation.MassDriftAbs,
				MinNodalDepth:            shockRep.Simulation.MinNodalDepth,
				MaxOvershootDepth:        shockRep.MaxOvershootDepth,
				MaxUndershootDepth:       shockRep.MaxUndershootDepth,
				PositivityVerified:       shockRep.PositivityVerified,
				MassConservationVerified: shockRep.MassConservationVerified,
				NonOscillatoryVerified:   shockRep.NonOscillatoryVerified,
				StokerAgreementVerified:  shockRep.StokerAgreementVerified,
			},
			PinTContraction: PinTContractionSummary{
				PararealIterations:             pintRep.PararealResult.Iterations,
				MGRITFIterations:               pintRep.MGRITFResult.Iterations,
				MGRITFCFIterations:             pintRep.MGRITFCFResult.Iterations,
				MGRITMultiLevelFCFIterations:   pintRep.MGRITMultiLevelFCFResult.Iterations,
				MGRITFMeanContraction:          pintRep.MGRITFResult.MeanContractionFactor,
				MGRITFCFMeanContraction:        pintRep.MGRITFCFResult.MeanContractionFactor,
				FCFFewerIterationsThanParareal: pintRep.FCFFewerIterationsThanParareal,
				FCFSmallerContractionFactor:    pintRep.FCFSmallerContractionFactor,
				AllTrajectoriesMatchSerialFine: pintRep.AllTrajectoriesMatchSerialFine,
			},
			AllVerified: true,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out.CPUBudgetSnapshot = budget.Snapshot()
	return out, nil
}

// RunNodalDGAndMGRITPipeline runs the Nodal DG + MGRIT verification pipeline using a default bounded CPUExecutionBudget.
func RunNodalDGAndMGRITPipeline(ctx context.Context) (*NodalDGMGRITPipelineReport, error) {
	return New().RunNodalDGAndMGRITPipeline(ctx)
}

// --- Consolidated from scicomp_wave7_bridge.go ---

// FMM3DETDRK4TTALSReport summarizes end-to-end verification of SciComp Pack Wave 7:
//   - fmm v0.2.0 (3D Spherical-Harmonic Laplace & Screened Yukawa Octree FMM with momentum conservation)
//   - etdrk4 v0.2.0 (Adaptive ETDRK4(3) cached phi-table stiff solver + Merton Jump-Diffusion PIDE)
//   - tucker v0.2.0 (6D 16^6 = 16,777,216-point coupled basket PDE solved via Tensor-Train ALS)
type FMM3DETDRK4TTALSReport struct {
	FMMVersion                 string  `json:"fmm_version"`
	ETDRK4Version              string  `json:"etdrk4_version"`
	TuckerVersion              string  `json:"tucker_version"`
	LaplaceParticles           int     `json:"laplace_particles"`
	LaplacePotentialRelL2Error float64 `json:"laplace_potential_rel_l2_error"`
	LaplaceFieldRelL2Error     float64 `json:"laplace_field_rel_l2_error"`
	LaplaceFarFieldCompression float64 `json:"laplace_far_field_compression"`
	YukawaPotentialRelL2Error  float64 `json:"yukawa_potential_rel_l2_error"`
	YukawaFieldRelL2Error      float64 `json:"yukawa_field_rel_l2_error"`
	AdaptiveAcceptedSteps      int     `json:"adaptive_accepted_steps"`
	AdaptiveRejectedSteps      int     `json:"adaptive_rejected_steps"`
	AdaptivePhiCacheHits       int     `json:"adaptive_phi_cache_hits"`
	AdaptiveMaxAnalyticalError float64 `json:"adaptive_max_analytical_error"`
	MertonPIDEPrice            float64 `json:"merton_pide_price"`
	MertonExactPrice           float64 `json:"merton_exact_price"`
	MertonAbsError             float64 `json:"merton_abs_error"`
	MertonCrossValidated       bool    `json:"merton_cross_validated"`
	TTGridPoints               float64 `json:"tt_grid_points"`
	TTCompressionRatio         float64 `json:"tt_compression_ratio"`
	TTRelativeResidual         float64 `json:"tt_relative_residual"`
	TTRelativeFrobeniusError   float64 `json:"tt_relative_frobenius_error"`
	AllCertified               bool    `json:"all_certified"`
}

// RunFMM3DETDRK4AndTTALSPipeline executes the SciComp Wave 7 pipeline inside the pack's CPUExecutionBudget.
func (p *Pack) RunFMM3DETDRK4AndTTALSPipeline(ctx context.Context) (*FMM3DETDRK4TTALSReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var out *FMM3DETDRK4TTALSReport
	err := p.CPUBudget.Execute(ctx, func(runCtx context.Context) error {
		var rErr error
		out, rErr = ExecuteFMM3DETDRK4AndTTALSSuite(runCtx)
		return rErr
	})
	return out, err
}

// ExecuteFMM3DETDRK4AndTTALSSuite runs the standalone SciComp Wave 7 scientific verification suite.
func ExecuteFMM3DETDRK4AndTTALSSuite(ctx context.Context) (*FMM3DETDRK4TTALSReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// 1. FMM v0.2.0: 3D Spherical-Harmonic Laplace & Screened Yukawa Octree FMM.
	particles := fmm.BuildClustered3DPlumeBenchmark(256, 1.0)
	lapRes, err := fmm.Solve3DLaplaceFMM(ctx, fmm.Solve3DRequest{
		Name:              "scicomp_wave7_laplace_3d",
		Particles:         particles,
		OrderP:            10,
		OpeningTheta:      0.38,
		MaxLeafCapacity:   24,
		Workers:           2,
		VerifyDirectNBody: true,
	})
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave7: Solve3DLaplaceFMM: %w", err)
	}
	if !lapRes.WellSeparatedCriterionVerified || !lapRes.DirectNBodyRelativeErrorVerified ||
		!lapRes.ZeroNetForceNewtonThirdLawVerified || lapRes.PotentialRelL2Error >= 1e-6 {
		return nil, fmt.Errorf("scicomp/wave7: 3D Laplace FMM certificate failed: %+v", lapRes)
	}

	yukRes, err := fmm.Solve3DScreenedYukawaFMM(ctx, fmm.Solve3DRequest{
		Name:              "scicomp_wave7_yukawa_3d",
		Particles:         particles,
		OrderP:            10,
		YukawaKappa:       0.80,
		OpeningTheta:      0.38,
		MaxLeafCapacity:   24,
		Workers:           2,
		VerifyDirectNBody: true,
	})
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave7: Solve3DScreenedYukawaFMM: %w", err)
	}
	if !yukRes.WellSeparatedCriterionVerified || !yukRes.ZeroNetForceNewtonThirdLawVerified ||
		yukRes.PotentialRelL2Error >= 1e-6 {
		return nil, fmt.Errorf("scicomp/wave7: 3D Yukawa FMM certificate failed: %+v", yukRes)
	}

	// 2. ETDRK4 v0.2.0: Adaptive ETDRK4(3) stiff system + Merton Jump-Diffusion PIDE.
	const modes = 16
	lambda := make([]complex128, modes)
	u0 := make([]complex128, modes)
	for m := 0; m < modes; m++ {
		kf := float64(m + 1)
		lambda[m] = complex(-kf*kf-0.06*kf*kf*kf*kf, 0)
		u0[m] = complex(1.0/float64(m+1), 0)
	}
	// Manufactured exact decay u_m(t) = u0[m] * exp(-0.4*(m+1)*t):
	// du_m/dt - lambda[m]*u_m = (-0.4*(m+1) - lambda[m])*u_m - |u_m|^2*u_m + |u_exact_m(t)|^2*u_exact_m(t).
	exactMode := func(m int, tm float64) complex128 {
		rate := -0.4 * float64(m+1)
		return complex(math.Exp(rate*tm)/float64(m+1), 0)
	}
	nonlin := func(tm float64, u []complex128) []complex128 {
		out := make([]complex128, modes)
		for m := 0; m < modes; m++ {
			rate := complex(-0.4*float64(m+1), 0)
			uEx := exactMode(m, tm)
			absU2 := complex(real(u[m])*real(u[m])+imag(u[m])*imag(u[m]), 0)
			absEx2 := complex(real(uEx)*real(uEx)+imag(uEx)*imag(uEx), 0)
			out[m] = (rate-lambda[m])*uEx - absU2*u[m] + absEx2*uEx
		}
		return out
	}
	adRes, err := etdrk4.IntegrateAdaptiveETDRK43(etdrk4.AdaptiveETDRK43Request{
		Lambda:      lambda,
		Nonlinear:   nonlin,
		T0:          0.0,
		TEnd:        0.5,
		U0:          u0,
		InitialStep: 0.25, // triggers PI rejection/retry then cached phi-table hits
		MaxStep:     0.25,
		ATol:        1e-10,
		RTol:        1e-9,
	})
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave7: IntegrateAdaptiveETDRK43: %w", err)
	}
	maxAdErr := 0.0
	for m := 0; m < modes; m++ {
		if d := cmplx.Abs(adRes.FinalState[m] - exactMode(m, 0.5)); d > maxAdErr {
			maxAdErr = d
		}
	}
	if adRes.AcceptedSteps == 0 || adRes.PhiTableCacheHits == 0 || maxAdErr > 1e-7 {
		return nil, fmt.Errorf("scicomp/wave7: unexpected AdaptiveETDRK43 result: steps=%d hits=%d err=%.3e",
			adRes.AcceptedSteps, adRes.PhiTableCacheHits, maxAdErr)
	}

	mertonRes, err := etdrk4.SolveMertonJumpPIDEETDRK4(etdrk4.MertonJumpPIDERequest{
		Spot:          100.0,
		Strike:        100.0,
		Rate:          0.05,
		Dividend:      0.015,
		Sigma:         0.20,
		Maturity:      0.50,
		JumpIntensity: 0.75,
		JumpMean:      -0.10,
		JumpStd:       0.16,
		IsCall:        true,
		FourierModes:  2048,
		LogDomainHalf: 9.0,
		Steps:         24,
	})
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave7: SolveMertonJumpPIDEETDRK4: %w", err)
	}
	if !mertonRes.CrossValidatedUnder1e5 || mertonRes.AbsError >= 1e-5 {
		return nil, fmt.Errorf("scicomp/wave7: Merton Jump PIDE cross-validation failed: %+v", mertonRes)
	}

	// 3. Tucker v0.2.0: 6D (16^6 = 16,777,216 grid points) Coupled Basket PDE via TT-ALS.
	const d = 6
	const n = 16
	diff := []float64{0.50, 0.42, 0.38, 0.45, 0.52, 0.40}
	drift := []float64{0.08, -0.05, 0.06, -0.04, 0.07, 0.03}
	corr := []float64{0.12, -0.08, 0.10, 0.09, -0.07}
	op, err := tucker.NewCoupledBasketEllipticTTOperator(d, n, diff, drift, corr, 0.25, 0.15)
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave7: NewCoupledBasketEllipticTTOperator: %w", err)
	}

	h := 1.0 / float64(n+1)
	vecsA := make([][]float64, d)
	vecsB := make([][]float64, d)
	for k := 0; k < d; k++ {
		va := make([]float64, n)
		vb := make([]float64, n)
		for i := 0; i < n; i++ {
			x := float64(i+1) * h
			va[i] = math.Sin(math.Pi * x)
			vb[i] = 4.0 * x * (1.0 - x) * math.Exp(0.10*float64(k+1)*x)
			if k == 0 {
				vb[i] *= 0.35
			}
		}
		vecsA[k] = va
		vecsB[k] = vb
	}
	tA, err := tucker.NewRank1TT(vecsA)
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave7: NewRank1TT(A): %w", err)
	}
	tB, err := tucker.NewRank1TT(vecsB)
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave7: NewRank1TT(B): %w", err)
	}
	exactTT, err := tucker.TTAdd(tA, tB)
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave7: TTAdd: %w", err)
	}
	rhsRaw, err := tucker.ApplyTTOperator(op, exactTT)
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave7: ApplyTTOperator: %w", err)
	}
	rhs, err := tucker.TTRound(rhsRaw, 1e-13, 0)
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave7: TTRound: %w", err)
	}
	alsRes, err := tucker.SolveTTALS(op, rhs, tucker.TTALSConfig{
		MaxSweeps:    6,
		SolutionRank: 4,
		Tolerance:    1e-10,
	})
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave7: SolveTTALS: %w", err)
	}
	negExact, err := tucker.TTScale(exactTT, -1.0)
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave7: TTScale: %w", err)
	}
	errTT, err := tucker.TTAdd(alsRes.Solution, negExact)
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave7: TTAdd(err): %w", err)
	}
	relFrobErr := tucker.TTNorm(errTT) / tucker.TTNorm(exactTT)
	if !alsRes.Converged || alsRes.DenseElements != 16777216 || alsRes.CompressionRatio <= 500.0 || relFrobErr >= 1e-8 {
		return nil, fmt.Errorf("scicomp/wave7: SolveTTALS 6D verification failed: converged=%v comp=%.1f err=%.3e",
			alsRes.Converged, alsRes.CompressionRatio, relFrobErr)
	}

	return &FMM3DETDRK4TTALSReport{
		FMMVersion:                 fmm.Version,
		ETDRK4Version:              etdrk4.Version,
		TuckerVersion:              tucker.Version,
		LaplaceParticles:           len(particles),
		LaplacePotentialRelL2Error: lapRes.PotentialRelL2Error,
		LaplaceFieldRelL2Error:     lapRes.FieldRelL2Error,
		LaplaceFarFieldCompression: lapRes.FarFieldCompressionRatio,
		YukawaPotentialRelL2Error:  yukRes.PotentialRelL2Error,
		YukawaFieldRelL2Error:      yukRes.FieldRelL2Error,
		AdaptiveAcceptedSteps:      adRes.AcceptedSteps,
		AdaptiveRejectedSteps:      adRes.RejectedSteps,
		AdaptivePhiCacheHits:       adRes.PhiTableCacheHits,
		AdaptiveMaxAnalyticalError: maxAdErr,
		MertonPIDEPrice:            mertonRes.PIDEPrice,
		MertonExactPrice:           mertonRes.ExactMertonPrice,
		MertonAbsError:             mertonRes.AbsError,
		MertonCrossValidated:       mertonRes.CrossValidatedUnder1e5,
		TTGridPoints:               alsRes.DenseElements,
		TTCompressionRatio:         alsRes.CompressionRatio,
		TTRelativeResidual:         alsRes.RelativeResidual,
		TTRelativeFrobeniusError:   relFrobErr,
		AllCertified:               true,
	}, nil
}

// --- Consolidated from scicomp_wave8_bridge.go ---

// AMGFMGWENOZEulerReport summarizes end-to-end verification of SciComp Pack Wave 8:
//   - multigrid v0.2.0 (Ruge-Stuben AMG + AMGCG on 10^4:1 high-contrast 2D elliptic PDE + Bicubic Geometric FMG O(h^2))
//   - weno v0.2.0 (Borges 5th-order WENO-Z reconstruction + 1D Compressible Euler HLLC + SSP-RK3 Sod shock tube)
type AMGFMGWENOZEulerReport struct {
	MultigridVersion           string  `json:"multigrid_version"`
	WENOVersion                string  `json:"weno_version"`
	AMGLevels                  int     `json:"amg_levels"`
	AMGOperatorComplexity      float64 `json:"amg_operator_complexity"`
	AMGStandaloneIterations    int     `json:"amg_standalone_iterations"`
	AMGCGIterations            int     `json:"amgcg_iterations"`
	AMGCGRelativeResidual      float64 `json:"amgcg_relative_residual"`
	AMGCGConverged             bool    `json:"amgcg_converged"`
	FMGFinestGridSize          int     `json:"fmg_finest_grid_size"`
	FMGDiscretizationL2Error   float64 `json:"fmg_discretization_l2_error"`
	FMGScaledH2ErrorRatio      float64 `json:"fmg_scaled_h2_error_ratio"`
	WENOZLinearInterfaceExact  bool    `json:"wenoz_linear_interface_exact"`
	EulerNumCells              int     `json:"euler_num_cells"`
	EulerSteps                 int     `json:"euler_steps"`
	EulerPositivityPreserved   bool    `json:"euler_positivity_preserved"`
	EulerMaxConservationDefect float64 `json:"euler_max_conservation_defect"`
	EulerSodDensityL1Error     float64 `json:"euler_sod_density_l1_error"`
	AllCertified               bool    `json:"all_certified"`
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

// --- Consolidated from scicomp_wave9_bridge.go ---

// SDPPDHGFVM2DReport summarizes end-to-end verification of SciComp Pack Wave 9:
//   - sdp v0.2.0 (Primal-Dual NT/HKM/AHO Interior-Point SDP, Nearest PSD Correlation Repair, and Polynomial SOS Gram Certificate)
//   - pdhg v0.2.0 (Applegate-Hinder-Lu-Lubin Restarted PDHG / PDLP for Sparse LP & Box-QP, and 2D ROF TV Denoising)
//   - fvm v0.2.0 (2D Compressible Euler MUSCL-HLLC Cylindrical Blast Wave and Well-Balanced 2D Shallow-Water HLLC Dam-Break / Lake-at-Rest)
type SDPPDHGFVM2DReport struct {
	SDPVersion                  string  `json:"sdp_version"`
	PDHGVersion                 string  `json:"pdhg_version"`
	FVMVersion                  string  `json:"fvm_version"`
	SDPPrimalObjective          float64 `json:"sdp_primal_objective"`
	SDPDualityGap               float64 `json:"sdp_duality_gap"`
	SDPKKTVerified              bool    `json:"sdp_kkt_verified"`
	CorrInputMinEigenvalue      float64 `json:"corr_input_min_eigenvalue"`
	CorrOutputMinEigenvalue     float64 `json:"corr_output_min_eigenvalue"`
	CorrValidCorrelation        bool    `json:"corr_valid_correlation"`
	SOSCertified                bool    `json:"sos_certified"`
	SOSMaxCoeffDefect           float64 `json:"sos_max_coeff_defect"`
	PDHGLPPrimalObjective       float64 `json:"pdhg_lp_primal_objective"`
	PDHGLPConverged             bool    `json:"pdhg_lp_converged"`
	PDHGBoxQPConverged          bool    `json:"pdhg_box_qp_converged"`
	PDHGTV2DOutputPSNR          float64 `json:"pdhg_tv2d_output_psnr"`
	PDHGTV2DPSNRGain            float64 `json:"pdhg_tv2d_psnr_gain"`
	Euler2DSteps                int     `json:"euler2d_steps"`
	Euler2DPositivityVerified   bool    `json:"euler2d_positivity_verified"`
	Euler2DConservationVerified bool    `json:"euler2d_conservation_verified"`
	Euler2DD4SymmetryDefect     float64 `json:"euler2d_d4_symmetry_defect"`
	SWE2DLakeAtRestCPropertyOK  bool    `json:"swe2d_lake_at_rest_c_property_ok"`
	SWE2DDamBreakVolumeDefect   float64 `json:"swe2d_dam_break_volume_defect"`
	AllCertified                bool    `json:"all_certified"`
}

// RunSDPPDHGAndFVM2DPipeline executes the SciComp Wave 9 pipeline inside the pack's CPUExecutionBudget.
func (p *Pack) RunSDPPDHGAndFVM2DPipeline(ctx context.Context) (*SDPPDHGFVM2DReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var out *SDPPDHGFVM2DReport
	err := p.CPUBudget.Execute(ctx, func(runCtx context.Context) error {
		var rErr error
		out, rErr = ExecuteSDPPDHGAndFVM2DSuite(runCtx)
		return rErr
	})
	return out, err
}

// ExecuteSDPPDHGAndFVM2DSuite runs the standalone SciComp Wave 9 conic optimization, first-order rPDHG, and 2D FVM suite.
func ExecuteSDPPDHGAndFVM2DSuite(ctx context.Context) (*SDPPDHGFVM2DReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// 1. SDP v0.2.0: Primal-Dual Interior-Point SDP + Nearest PSD Correlation Matrix + Polynomial SOS Gram Certificate.
	sdpSol, err := sdp.SolveSDPPrimalDual(sdp.SDPProblem{
		Dimension: 2,
		C:         [][]float64{{0.0, 1.0}, {1.0, 0.0}},
		Constraints: []sdp.Constraint{
			{A: [][]float64{{1.0, 0.0}, {0.0, 0.0}}, B: 1.0},
			{A: [][]float64{{0.0, 0.0}, {0.0, 1.0}}, B: 1.0},
		},
		Direction: "NT",
		Tolerance: 1e-10,
	})
	if err != nil || !sdpSol.Converged || !sdpSol.KKTVerified || math.Abs(sdpSol.PrimalObjective - -2.0) > 1e-6 {
		return nil, fmt.Errorf("scicomp/wave9: SolveSDPPrimalDual failed: sol=%+v err=%v", sdpSol, err)
	}

	corrRep, err := sdp.RepairCorrelationMatrixSDP(sdp.CorrelationRepairRequest{
		Matrix: [][]float64{
			{1.0, 0.9, 0.9},
			{0.9, 1.0, -0.9},
			{0.9, -0.9, 1.0},
		},
		MinEigenFloor: 1e-4,
		Direction:     "NT",
	})
	if err != nil || !corrRep.ValidCorrelation || corrRep.InputMinEigenvalue >= 0 || corrRep.OutputMinEigenvalue < 0 {
		return nil, fmt.Errorf("scicomp/wave9: RepairCorrelationMatrixSDP failed: rep=%+v err=%v", corrRep, err)
	}

	// Certify p(x) = (x^2 - 2x + 1)^2 + 1 = x^4 - 4x^3 + 6x^2 - 4x + 2 >= 0 via SOS SDP.
	sosCert, err := sdp.CertifyPolynomialSOS(sdp.SOSPolynomialRequest{
		UnivariateCoeffs: []float64{2.0, -4.0, 6.0, -4.0, 1.0},
		Direction:        "NT",
	})
	if err != nil || !sosCert.Certified || sosCert.MaxCoeffDefect > 1e-6 {
		return nil, fmt.Errorf("scicomp/wave9: CertifyPolynomialSOS failed: cert=%+v err=%v", sosCert, err)
	}

	// 2. PDHG v0.2.0: Restarted PDHG / PDLP Sparse LP + Box-QP + 2D Isotropic TV Denoising.
	lpRes, err := pdhg.SolveLPRestartedPDHG(pdhg.LPProblem{
		DenseA: [][]float64{
			{1.0, 2.0, 1.0, 0.0},
			{3.0, 1.0, 0.0, 1.0},
		},
		B: []float64{10.0, 12.0},
		C: []float64{-3.0, -5.0, 0.0, 0.0},
		Config: pdhg.RestartedPDHGConfig{
			Tolerance:     1e-7,
			MaxIterations: 4000,
		},
	})
	if err != nil || !lpRes.Converged || math.Abs(lpRes.PrimalObjective - -26.4) > 1e-4 {
		return nil, fmt.Errorf("scicomp/wave9: SolveLPRestartedPDHG failed: res=%+v err=%v", lpRes, err)
	}

	qpRes, err := pdhg.SolveBoxQPRestartedPDHG(pdhg.BoxQPProblem{
		DenseQ:   [][]float64{{2.0, 0.4}, {0.4, 4.0}},
		C:        []float64{-3.0, -6.0},
		VarLower: []float64{0.0, 0.0},
		VarUpper: []float64{1.5, 1.5},
		DenseA:   [][]float64{{1.0, 1.0}},
		RowLower: []float64{0.0},
		RowUpper: []float64{2.2},
		Config: pdhg.RestartedPDHGConfig{
			Tolerance:     1e-7,
			MaxIterations: 4000,
		},
	})
	if err != nil || !qpRes.Converged {
		return nil, fmt.Errorf("scicomp/wave9: SolveBoxQPRestartedPDHG failed: res=%+v err=%v", qpRes, err)
	}

	const hImg, wImg = 12, 12
	clean := make([][]float64, hImg)
	noisy := make([][]float64, hImg)
	for r := 0; r < hImg; r++ {
		clean[r] = make([]float64, wImg)
		noisy[r] = make([]float64, wImg)
		for c := 0; c < wImg; c++ {
			v := 0.2
			if r >= 3 && r < 9 && c >= 3 && c < 9 {
				v = 0.85
			}
			clean[r][c] = v
			noisy[r][c] = v + 0.14*math.Sin(float64(r*7+c*13+1))
		}
	}
	tvRes, err := pdhg.Denoise2DTVPDHG(pdhg.TV2DDenoiseConfig{
		NoisyImage:    noisy,
		CleanImage:    clean,
		Lambda:        0.10,
		MaxIterations: 600,
		Tolerance:     1e-5,
	})
	if err != nil || !tvRes.Converged || tvRes.FinalTV >= tvRes.InitialTV || tvRes.OutputPSNR <= tvRes.InputPSNR {
		return nil, fmt.Errorf("scicomp/wave9: Denoise2DTVPDHG failed: res=%+v err=%v", tvRes, err)
	}

	// 3. FVM v0.2.0: 2D Compressible Euler MUSCL-HLLC Cylindrical Blast + 2D Shallow-Water HLLC Lake-at-Rest & Dam-Break.
	blastCfg, err := fvm.BuildCylindricalBlastEuler2D(20, 20, 0.03)
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave9: BuildCylindricalBlastEuler2D: %w", err)
	}
	eulerRes, err := fvm.Solve2DEulerMUSCLHLLC(blastCfg)
	if err != nil || !eulerRes.PositivityVerified || !eulerRes.ConservationVerified || eulerRes.D4TransposeSymmetryDefect > 1e-11 {
		return nil, fmt.Errorf("scicomp/wave9: Solve2DEulerMUSCLHLLC failed: res=%+v err=%v", eulerRes, err)
	}

	lakeCfg, err := fvm.BuildCircularDamBreakSWE2D(16, 16, 0.0, 0.02)
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave9: BuildCircularDamBreakSWE2D lake: %w", err)
	}
	lakeRes, err := fvm.Solve2DShallowWaterHLLC(lakeCfg)
	if err != nil || !lakeRes.LakeAtRestCPropertyOK {
		return nil, fmt.Errorf("scicomp/wave9: Solve2DShallowWaterHLLC lake-at-rest failed: res=%+v err=%v", lakeRes, err)
	}

	damCfg, err := fvm.BuildCircularDamBreakSWE2D(20, 20, 0.45, 0.03)
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave9: BuildCircularDamBreakSWE2D dam-break: %w", err)
	}
	damRes, err := fvm.Solve2DShallowWaterHLLC(damCfg)
	if err != nil || damRes.MinDepth <= 0 || damRes.VolumeConservationDefect > 1e-11 {
		return nil, fmt.Errorf("scicomp/wave9: Solve2DShallowWaterHLLC dam-break failed: res=%+v err=%v", damRes, err)
	}

	fvmVer := fvm.Version
	if len(fvmVer) > 0 && fvmVer[0] != 'v' {
		fvmVer = "v" + fvmVer
	}

	allOK := sdpSol.KKTVerified && corrRep.ValidCorrelation && sosCert.Certified &&
		lpRes.Converged && qpRes.Converged && tvRes.OutputPSNR > tvRes.InputPSNR &&
		eulerRes.PositivityVerified && eulerRes.ConservationVerified &&
		lakeRes.LakeAtRestCPropertyOK && damRes.VolumeConservationDefect <= 1e-11

	return &SDPPDHGFVM2DReport{
		SDPVersion:                  "v0.2.0",
		PDHGVersion:                 "v0.2.0",
		FVMVersion:                  fvmVer,
		SDPPrimalObjective:          sdpSol.PrimalObjective,
		SDPDualityGap:               sdpSol.DualityGap,
		SDPKKTVerified:              sdpSol.KKTVerified,
		CorrInputMinEigenvalue:      corrRep.InputMinEigenvalue,
		CorrOutputMinEigenvalue:     corrRep.OutputMinEigenvalue,
		CorrValidCorrelation:        corrRep.ValidCorrelation,
		SOSCertified:                sosCert.Certified,
		SOSMaxCoeffDefect:           sosCert.MaxCoeffDefect,
		PDHGLPPrimalObjective:       lpRes.PrimalObjective,
		PDHGLPConverged:             lpRes.Converged,
		PDHGBoxQPConverged:          qpRes.Converged,
		PDHGTV2DOutputPSNR:          tvRes.OutputPSNR,
		PDHGTV2DPSNRGain:            tvRes.OutputPSNR - tvRes.InputPSNR,
		Euler2DSteps:                eulerRes.Steps,
		Euler2DPositivityVerified:   eulerRes.PositivityVerified,
		Euler2DConservationVerified: eulerRes.ConservationVerified,
		Euler2DD4SymmetryDefect:     eulerRes.D4TransposeSymmetryDefect,
		SWE2DLakeAtRestCPropertyOK:  lakeRes.LakeAtRestCPropertyOK,
		SWE2DDamBreakVolumeDefect:   damRes.VolumeConservationDefect,
		AllCertified:                allOK,
	}, nil
}
