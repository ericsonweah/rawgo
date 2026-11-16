package scicomp

import (
	"context"
	"fmt"
	"math"

	"github.com/ericsonweah/rawgo/primitives/admm"
	"github.com/ericsonweah/rawgo/primitives/lbm"
	"github.com/ericsonweah/rawgo/primitives/sqp"
)

// ADMMSQPLBMReport summarizes the Wave 10 Scientific Computing verification suite across:
//   - admm v0.2.0: Safeguarded Type-II Anderson-Accelerated + Boyd Adaptive-Rho ADMM (AA-ADMM)
//     for ill-conditioned Lasso / Elastic-Net with Sherman-Morrison-Woodbury & KKT verification
//   - sqp v0.2.0: Filter Line-Search Sequential Quadratic Programming with Second-Order Correction (SOC)
//     and Powell Damped BFGS on Hock-Schittkowski #71 & Curved Rosenbrock-Circle (Maratos manifold)
//   - lbm v0.2.0: D2Q9 Lallemand-Luo Multiple-Relaxation-Time (MRT) Lattice Boltzmann Navier-Stokes
//     solver on Plane Poiseuille analytical channel & Lid-Driven Cavity (exact mass conservation)
type ADMMSQPLBMReport struct {
	ADMMVersion                      string  `json:"admm_version"`
	SQPVersion                       string  `json:"sqp_version"`
	LBMVersion                       string  `json:"lbm_version"`
	ADMMLassoConverged               bool    `json:"admm_lasso_converged"`
	ADMMLassoKKTVerified             bool    `json:"admm_lasso_kkt_verified"`
	ADMMPlainIterations              int     `json:"admm_plain_iterations"`
	ADMMAAIterations                 int     `json:"admm_aa_iterations"`
	ADMMAASpeedupRatio               float64 `json:"admm_aa_speedup_ratio"`
	ADMMAndersonAcceptedSteps        int     `json:"admm_anderson_accepted_steps"`
	ADMMWoodburyUsed                 bool    `json:"admm_woodbury_used"`
	SQPHS71KKTCertified              bool    `json:"sqp_hs71_kkt_certified"`
	SQPHS71Objective                 float64 `json:"sqp_hs71_objective"`
	SQPRosenbrockKKTCertified        bool    `json:"sqp_rosenbrock_kkt_certified"`
	SQPRosenbrockObjective           float64 `json:"sqp_rosenbrock_objective"`
	SQPMinPowellCurvatureRatio       float64 `json:"sqp_min_powell_curvature_ratio"`
	LBMPoiseuilleParabolicOK         bool    `json:"lbm_poiseuille_parabolic_ok"`
	LBMPoiseuilleRelativeL2Error     float64 `json:"lbm_poiseuille_relative_l2_error"`
	LBMCavityMassConserved           bool    `json:"lbm_cavity_mass_conserved"`
	LBMCavityRelativeMassError       float64 `json:"lbm_cavity_relative_mass_error"`
	AllCertified                     bool    `json:"all_certified"`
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
