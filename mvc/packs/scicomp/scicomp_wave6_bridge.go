package scicomp

import (
	"context"
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/dg"
	"github.com/ericsonweah/rawgo/primitives/parareal"
	"github.com/ericsonweah/rawgo/primitives/unified"
)

// LiquidityShockWaveSummary provides a compact JSON-friendly summary of the Nodal DG + HLLC + TVB
// Stoker liquidity dam-break wave simulation without serializing full element nodal grids.
type LiquidityShockWaveSummary struct {
	NumElements              int                      `json:"num_elements"`
	OrderP                   int                      `json:"order_p"`
	Steps                    int                      `json:"steps"`
	ExactStoker              dg.StokerDamBreakSolution `json:"exact_stoker"`
	StokerL1ErrorDepth       float64                  `json:"stoker_l1_error_depth"`
	StokerL2ErrorDepth       float64                  `json:"stoker_l2_error_depth"`
	StokerL1ErrorVelocity    float64                  `json:"stoker_l1_error_velocity"`
	MassDriftAbs             float64                  `json:"mass_drift_abs"`
	MinNodalDepth            float64                  `json:"min_nodal_depth"`
	MaxOvershootDepth        float64                  `json:"max_overshoot_depth"`
	MaxUndershootDepth       float64                  `json:"max_undershoot_depth"`
	PositivityVerified       bool                     `json:"positivity_verified"`
	MassConservationVerified bool                     `json:"mass_conservation_verified"`
	NonOscillatoryVerified   bool                     `json:"non_oscillatory_verified"`
	StokerAgreementVerified  bool                     `json:"stoker_agreement_verified"`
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
	DGVersion           string                      `json:"dg_version"`
	PararealVersion     string                      `json:"parareal_version"`
	SpectralConvergence dg.SpectralConvergenceReport `json:"spectral_convergence"`
	LiquidityShockWave  LiquidityShockWaveSummary   `json:"liquidity_shock_wave"`
	PinTContraction     PinTContractionSummary      `json:"pint_contraction"`
	CPUBudgetSnapshot   any                         `json:"cpu_budget_snapshot"`
	AllVerified         bool                        `json:"all_verified"`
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
