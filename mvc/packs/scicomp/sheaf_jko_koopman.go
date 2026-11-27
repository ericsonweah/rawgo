package scicomp

import (
	"context"
	"math"

	"github.com/ericsonweah/rawgo/primitives/control"
	"github.com/ericsonweah/rawgo/primitives/sinkhorn"
	"github.com/ericsonweah/rawgo/primitives/tda"
)

// SheafJKOKoopmanRequest configures Cellular Sheaf Cohomology & Heat Diffusion,
// Jordan-Kinderlehrer-Otto (JKO) Variational Wasserstein-2 Fokker-Planck Flows,
// and Spectral Koopman Extended Dynamic Mode Decomposition (EDMD) under CPU admission control.
type SheafJKOKoopmanRequest struct {
	SheafCycleNodes     int `json:"sheaf_cycle_nodes,omitempty"`
	JKOSupportGrid      int `json:"jko_support_grid,omitempty"`
	JKOSteps            int `json:"jko_steps,omitempty"`
	KoopmanHorizonSteps int `json:"koopman_horizon_steps,omitempty"`
}

// SheafJKOKoopmanResult summarizes verified sheaf cohomology & heat diffusion,
// JKO Wasserstein-2 gradient-flow Gibbs relaxation, and exact Koopman slow-manifold prediction.
type SheafJKOKoopmanResult struct {
	ConstantComplexCohomology  tda.SheafCohomologyReport `json:"constant_complex_cohomology"`
	TwistedCycleCohomology     tda.SheafCohomologyReport `json:"twisted_cycle_cohomology"`
	SheafDiffusion             tda.SheafDiffusionResult  `json:"sheaf_diffusion"`
	JKOFlow                    sinkhorn.JKOFlowResult    `json:"jko_flow"`
	KoopmanStateDim            int                       `json:"koopman_state_dim"`
	KoopmanLiftedDim           int                       `json:"koopman_lifted_dim"`
	KoopmanSpectralRadius      float64                   `json:"koopman_spectral_radius"`
	KoopmanLiftedResidual      float64                   `json:"koopman_lifted_residual"`
	KoopmanPredictedTrajectory [][]float64               `json:"koopman_predicted_trajectory"`
	KoopmanMaxPredictionErr    float64                   `json:"koopman_max_prediction_err"`
	AllCertified               bool                      `json:"all_certified"`
}

// RunSheafJKOKoopmanDiagnostics executes Hansen-Ghrist cellular sheaf cohomology & diffusion,
// JKO variational Wasserstein-2 Fokker-Planck relaxation, and Koopman EDMD nonlinear
// slow-manifold spectral prediction inside p.CPUBudget.
func (p *Pack) RunSheafJKOKoopmanDiagnostics(ctx context.Context, req SheafJKOKoopmanRequest) (*SheafJKOKoopmanResult, error) {
	var out *SheafJKOKoopmanResult
	err := p.CPUBudget.Execute(ctx, func(_ context.Context) error {
		nCycle := req.SheafCycleNodes
		if nCycle < 3 || nCycle > 16 {
			nCycle = 6
		}
		nGrid := req.JKOSupportGrid
		if nGrid < 9 || nGrid > 31 {
			nGrid = 17
		}
		jkoSteps := req.JKOSteps
		if jkoSteps < 18 || jkoSteps > 60 {
			jkoSteps = 24
		}
		kSteps := req.KoopmanHorizonSteps
		if kSteps < 5 || kSteps > 60 {
			kSteps = 25
		}

		// 1. 2D Simplicial Cellular Sheaf with 2D vector stalks over two filled triangles:
		//    verifies delta^1 o delta^0 = 0, dim H^0 = 2, dim H^1 = 0, and monotone sheaf heat diffusion.
		constSheaf, err := tda.NewConstantSheaf(
			4,
			2,
			[][2]int{{0, 1}, {1, 2}, {0, 2}, {2, 3}, {0, 3}},
			[][3]int{{0, 1, 2}, {0, 2, 3}},
		)
		if err != nil {
			return err
		}
		constCohom, err := tda.ComputeSheafCohomology(constSheaf, 1e-9)
		if err != nil {
			return err
		}
		diffRes, err := tda.SimulateSheafDiffusion(
			constSheaf,
			[]float64{1.2, -0.8, -0.4, 0.9, 0.5, -0.3, -1.3, 0.2},
			0.12,
			45,
		)
		if err != nil {
			return err
		}

		// Twisted Mobius sign-cycle sheaf augmented with diagonal chord (0 -> 2): dim H^0 = 0, dim H^1 = 1
		twistedSheaf, err := tda.NewTwistedSignCycleSheaf(nCycle, nCycle-1)
		if err != nil {
			return err
		}
		twistedSheaf.Edges = append(twistedSheaf.Edges, tda.SheafEdge{
			U:            0,
			V:            2,
			StalkDim:     1,
			RestrictionU: [][]float64{{1.0}},
			RestrictionV: [][]float64{{1.0}},
		})
		twistedCohom, err := tda.ComputeSheafCohomology(twistedSheaf, 1e-9)
		if err != nil {
			return err
		}

		// 2. JKO Variational Wasserstein-2 Fokker-Planck relaxation to exact Gibbs-Boltzmann equilibrium
		pts := make([][]float64, nGrid)
		pot := make([]float64, nGrid)
		rho0 := make([]float64, nGrid)
		var sum0 float64
		for i := 0; i < nGrid; i++ {
			x := -2.0 + 4.0*float64(i)/float64(nGrid-1)
			pts[i] = []float64{x}
			pot[i] = 0.5 * x * x
			w := math.Exp(-((x + 0.85) * (x + 0.85)) / 0.22)
			rho0[i] = w
			sum0 += w
		}
		for i := range rho0 {
			rho0[i] /= sum0
		}
		dx := 4.0 / float64(nGrid-1)
		eps := math.Max(0.05, 0.9*dx*dx)
		jkoRes, err := sinkhorn.SolveJKOWassersteinFlow(sinkhorn.JKOFlowRequest{
			Points:         pts,
			InitialDensity: rho0,
			Potential:      pot,
			DiffusionD:     0.35,
			Tau:            0.25,
			NumSteps:       jkoSteps,
			Epsilon:        eps,
			Tolerance:      1e-10,
		})
		if err != nil {
			return err
		}

		// 3. Spectral Koopman Operator EDMD on quadratic nonlinear slow-manifold dynamics:
		//    x1_{t+1} = mu * x1_t
		//    x2_{t+1} = lam * (x2_t - x1_t^2) + mu^2 * x1_t^2
		//    Spans an exact finite-dimensional Koopman-invariant subspace in [x1, x2, 1, x1^2, x1*x2, x2^2]!
		const mu = 0.88
		const lam = 0.62
		stepNonlinear := func(x []float64) []float64 {
			x1, x2 := x[0], x[1]
			return []float64{
				mu * x1,
				lam*(x2-x1*x1) + (mu*mu)*x1*x1,
			}
		}
		dict, err := control.NewPolynomialDictionary(2, 2)
		if err != nil {
			return err
		}
		var snapX, snapY [][]float64
		for i := -3; i <= 3; i++ {
			for j := -3; j <= 3; j++ {
				x := []float64{0.3*float64(i) + 0.05, 0.3*float64(j) - 0.04}
				snapX = append(snapX, x)
				snapY = append(snapY, stepNonlinear(x))
			}
		}
		edmdModel, err := control.FitKoopmanEDMD(control.KoopmanEDMDRequest{
			SnapshotsX:  snapX,
			SnapshotsY:  snapY,
			Dictionary:  dict,
			RidgeLambda: 0.0,
		})
		if err != nil {
			return err
		}
		xInit := []float64{0.85, -0.55}
		predTraj, err := edmdModel.PredictTrajectory(xInit, kSteps)
		if err != nil {
			return err
		}
		maxPredErr := 0.0
		curTrue := append([]float64(nil), xInit...)
		for t := 0; t <= kSteps; t++ {
			dx0 := predTraj[t][0] - curTrue[0]
			dx1 := predTraj[t][1] - curTrue[1]
			errNorm := math.Hypot(dx0, dx1)
			if errNorm > maxPredErr {
				maxPredErr = errNorm
			}
			curTrue = stepNonlinear(curTrue)
		}

		allOK := constCohom.ChainComplexExact &&
			constCohom.MaxDelta1Delta0Norm < 1e-12 &&
			constCohom.DimH0 == 2 &&
			constCohom.DimH1 == 0 &&
			diffRes.MonotoneNonIncreasing &&
			diffRes.ProjectionResidualL2 < 1e-3 &&
			twistedCohom.DimH0 == 0 &&
			twistedCohom.DimH1 == 1 &&
			jkoRes.FreeEnergyMonotone &&
			jkoRes.MassConservationMaxErr < 1e-11 &&
			jkoRes.StationaryGibbsL1Error < 0.08 &&
			edmdModel.LiftedRelativeResidual < 0.10 &&
			maxPredErr < 1e-10

		out = &SheafJKOKoopmanResult{
			ConstantComplexCohomology:  constCohom,
			TwistedCycleCohomology:     twistedCohom,
			SheafDiffusion:             diffRes,
			JKOFlow:                    jkoRes,
			KoopmanStateDim:            edmdModel.StateDim,
			KoopmanLiftedDim:           edmdModel.LiftedDim,
			KoopmanSpectralRadius:      edmdModel.SpectralRadius,
			KoopmanLiftedResidual:      edmdModel.LiftedRelativeResidual,
			KoopmanPredictedTrajectory: predTraj,
			KoopmanMaxPredictionErr:    maxPredErr,
			AllCertified:               allOK,
		}
		return nil
	})
	return out, err
}
