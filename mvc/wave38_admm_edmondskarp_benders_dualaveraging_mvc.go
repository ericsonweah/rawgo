package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/admmconvex"
	"github.com/ericsonweah/rawgo/primitives/bendersdecomp"
	"github.com/ericsonweah/rawgo/primitives/dualaveraging"
	"github.com/ericsonweah/rawgo/primitives/edmondskarp"
)

// Wave38AssuranceBundle composes Alternating Direction Method of Multipliers (ADMM),
// Edmonds-Karp & Dinic Maximum-Flow / Minimum-Cut Certification,
// Two-Stage Stochastic Benders Decomposition, and
// Xiao-Nesterov Regularized Primal-Dual Averaging via standalone public APIs.
type Wave38AssuranceBundle struct {
	ADMMConvex    *admmconvex.ADMMConvexReport
	EdmondsKarp   *edmondskarp.EdmondsKarpReport
	BendersDecomp *bendersdecomp.BendersDecompReport
	DualAveraging *dualaveraging.DualAveragingReport
	AllPassed     bool
}

// VerifyWave38Assurance executes all four Wave 38 verifiers across MVC.
func VerifyWave38Assurance(
	admSpec admmconvex.ADMMConvexSpec,
	ekfSpec edmondskarp.EdmondsKarpSpec,
	bndSpec bendersdecomp.BendersDecompSpec,
	davSpec dualaveraging.DualAveragingSpec,
) (*Wave38AssuranceBundle, error) {
	admRep, err := admmconvex.SolveADMMConvex(admSpec)
	if err != nil {
		return nil, err
	}
	ekfRep, err := edmondskarp.CertifyEdmondsKarpMaxFlow(ekfSpec)
	if err != nil {
		return nil, err
	}
	bndRep, err := bendersdecomp.PlanBendersFailover(bndSpec)
	if err != nil {
		return nil, err
	}
	davRep, err := dualaveraging.OptimizeDualAveraging(davSpec)
	if err != nil {
		return nil, err
	}
	return &Wave38AssuranceBundle{
		ADMMConvex:    admRep,
		EdmondsKarp:   ekfRep,
		BendersDecomp: bndRep,
		DualAveraging: davRep,
		AllPassed:     admRep.GateSafe && ekfRep.GatePassable && bndRep.GateResilient && davRep.GateSolvent,
	}, nil
}
