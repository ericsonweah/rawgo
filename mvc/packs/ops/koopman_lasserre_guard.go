package ops

import (
	"math"

	"github.com/ericsonweah/rawgo/primitives/control"
	"github.com/ericsonweah/rawgo/primitives/mehrotra"
)

// KoopmanLasserreGuardRequest configures Data-Driven Koopman-LQR Nonlinear Stabilization
// and Lasserre Moment-SOS Constrained Semialgebraic Safety Certification.
type KoopmanLasserreGuardRequest struct {
	ClosedLoopSteps int     `json:"closed_loop_steps,omitempty"`
	BallRadiusSq    float64 `json:"ball_radius_sq,omitempty"`
}

// KoopmanLasserreGuardReport summarizes closed-loop Koopman-LQR stabilization of an
// open-loop unstable quadratically coupled plant alongside constrained Lasserre Moment-SOS
// global optimization and Curto-Fialkow flat-extension certification.
type KoopmanLasserreGuardReport struct {
	LiftedDim              int                              `json:"lifted_dim"`
	ActiveSubspaceDim      int                              `json:"active_subspace_dim"`
	RiccatiResidual        float64                          `json:"riccati_residual"`
	OpenLoopTerminalNorm   float64                          `json:"open_loop_terminal_norm"`
	ClosedLoopInitialNorm  float64                          `json:"closed_loop_initial_norm"`
	ClosedLoopTerminalNorm float64                          `json:"closed_loop_terminal_norm"`
	ClosedLoopTrajectory   [][]float64                      `json:"closed_loop_trajectory"`
	KoopmanStabilized      bool                             `json:"koopman_stabilized"`
	ConstrainedLasserre    mehrotra.LasserreHierarchyResult `json:"constrained_lasserre"`
	AllCertified           bool                             `json:"all_certified"`
}

// VerifyKoopmanLQRAndLasserreGuard fits a Koopman-with-Control (EDMDc) lifted model from
// nonlinear state-input snapshots, synthesizes a Krylov-projected Discrete Algebraic Riccati
// Koopman-LQR feedback law stabilizing an open-loop unstable plant, and certifies constrained
// semialgebraic global optimality via Lasserre's Moment-SOS hierarchy.
func VerifyKoopmanLQRAndLasserreGuard(req KoopmanLasserreGuardRequest) (KoopmanLasserreGuardReport, error) {
	steps := req.ClosedLoopSteps
	if steps < 35 || steps > 80 {
		steps = 40
	}
	rSq := req.BallRadiusSq
	if !(rSq > 0) {
		rSq = 1.0
	}

	// 1. Open-loop unstable quadratically coupled nonlinear plant:
	//    x1_{t+1} = 0.75 * x1_t
	//    x2_{t+1} = 1.08 * x2_t - 0.40 * x1_t^2 + u_t
	stepPlant := func(x []float64, u float64) []float64 {
		return []float64{
			0.75 * x[0],
			1.08*x[1] - 0.40*x[0]*x[0] + u,
		}
	}

	dict, err := control.NewPolynomialDictionary(2, 2)
	if err != nil {
		return KoopmanLasserreGuardReport{}, err
	}

	var snapX, snapU, snapY [][]float64
	idx := 0
	for i := -4; i <= 4; i++ {
		for j := -4; j <= 4; j++ {
			for k := -2; k <= 2; k++ {
				x := []float64{0.6 * float64(i), 0.6 * float64(j)}
				u := 0.5*float64(k) + 0.03*math.Sin(float64(idx+1))
				snapX = append(snapX, x)
				snapU = append(snapU, []float64{u})
				snapY = append(snapY, stepPlant(x, u))
				idx++
			}
		}
	}

	ctrlModel, err := control.FitKoopmanWithControl(control.KoopmanControlRequest{
		SnapshotsX:  snapX,
		SnapshotsU:  snapU,
		SnapshotsY:  snapY,
		Dictionary:  dict,
		RidgeLambda: 1e-10,
	})
	if err != nil {
		return KoopmanLasserreGuardReport{}, err
	}

	lqrCtrl, err := control.SynthesizeKoopmanLQR(
		ctrlModel,
		[][]float64{{1.0, 0.0}, {0.0, 20.0}},
		[][]float64{{0.20}},
		1e-6,
	)
	if err != nil {
		return KoopmanLasserreGuardReport{}, err
	}

	x0 := []float64{1.6, 1.2}
	initNorm := math.Hypot(x0[0], x0[1])

	openState := append([]float64(nil), x0...)
	closedState := append([]float64(nil), x0...)
	closedTraj := make([][]float64, steps+1)
	closedTraj[0] = append([]float64(nil), x0...)

	for t := 1; t <= steps; t++ {
		openState = stepPlant(openState, 0.0)
		uAct := lqrCtrl.ControlAction(closedState)
		closedState = stepPlant(closedState, uAct[0])
		closedTraj[t] = append([]float64(nil), closedState...)
	}

	openTermNorm := math.Hypot(openState[0], openState[1])
	closedTermNorm := math.Hypot(closedState[0], closedState[1])
	stabilized := openTermNorm > 5.0 && closedTermNorm < 1e-3 && lqrCtrl.RiccatiResidual < 1e-8

	// 2. Constrained semialgebraic Lasserre Moment-SOS hierarchy (Order 2):
	//    minimize    p(x1, x2) = -x1 - x2
	//    subject to  g1(x1, x2) = rSq - x1^2 - x2^2 >= 0
	//    Exact analytical global minimum: -sqrt(2 * rSq) at (sqrt(rSq/2), sqrt(rSq/2)).
	lassRes, err := mehrotra.SolveLasserreMomentHierarchy(mehrotra.LasserreHierarchyRequest{
		Objective: mehrotra.MultivariatePoly{
			NumVars: 2,
			Terms: []mehrotra.MultiMonomialTerm{
				{Exponents: []int{1, 0}, Coeff: -1.0},
				{Exponents: []int{0, 1}, Coeff: -1.0},
			},
		},
		Constraints: []mehrotra.SemialgebraicConstraint{
			{
				Name: "safety_disk",
				Poly: mehrotra.MultivariatePoly{
					NumVars: 2,
					Terms: []mehrotra.MultiMonomialTerm{
						{Exponents: []int{0, 0}, Coeff: rSq},
						{Exponents: []int{2, 0}, Coeff: -1.0},
						{Exponents: []int{0, 2}, Coeff: -1.0},
					},
				},
			},
		},
		Order:         2,
		RankTolerance: 1e-4,
		Tolerance:     1e-9,
	})
	if err != nil {
		return KoopmanLasserreGuardReport{}, err
	}

	wantBound := -math.Sqrt(2.0 * rSq)
	lassOK := lassRes.GlobalOptimalityCertified &&
		lassRes.FlatExtensionCertified &&
		lassRes.RankMd == 1 &&
		len(lassRes.ExtractedMinimizers) == 1 &&
		math.Abs(lassRes.MomentLowerBound-wantBound) < 1e-5 &&
		lassRes.HierarchyDualityGap < 1e-7

	return KoopmanLasserreGuardReport{
		LiftedDim:              lqrCtrl.LiftedDim,
		ActiveSubspaceDim:      lqrCtrl.ActiveSubspaceDim,
		RiccatiResidual:        lqrCtrl.RiccatiResidual,
		OpenLoopTerminalNorm:   openTermNorm,
		ClosedLoopInitialNorm:  initNorm,
		ClosedLoopTerminalNorm: closedTermNorm,
		ClosedLoopTrajectory:   closedTraj,
		KoopmanStabilized:      stabilized,
		ConstrainedLasserre:    lassRes,
		AllCertified:           stabilized && lassOK,
	}, nil
}
