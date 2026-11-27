package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/hungarian"
	"github.com/ericsonweah/rawgo/primitives/isotonicreg"
	"github.com/ericsonweah/rawgo/primitives/lagrangiandual"
	"github.com/ericsonweah/rawgo/primitives/thompsonsamp"
)

// Wave37AssuranceBundle composes Kuhn-Munkres Hungarian Primal-Dual Assignment,
// Lagrangian Dual Multi-Region Capacity Decomposition,
// Pool-Adjacent-Violators (PAVA) Isotonic Calibration, and
// Thompson Sampling Conjugate-Posterior Spot Allocation via standalone public APIs.
type Wave37AssuranceBundle struct {
	Hungarian      *hungarian.HungarianReport
	LagrangianDual *lagrangiandual.LagrangianDualReport
	IsotonicReg    *isotonicreg.IsotonicRegReport
	ThompsonSamp   *thompsonsamp.ThompsonSampReport
	AllPassed      bool
}

// VerifyWave37Assurance executes all four Wave 37 verifiers across MVC.
func VerifyWave37Assurance(
	hngSpec hungarian.HungarianSpec,
	lgdSpec lagrangiandual.LagrangianDualSpec,
	isoSpec isotonicreg.IsotonicRegSpec,
	thsSpec thompsonsamp.ThompsonSampSpec,
) (*Wave37AssuranceBundle, error) {
	hngRep, err := hungarian.SolveHungarianAssignment(hngSpec)
	if err != nil {
		return nil, err
	}
	lgdRep, err := lagrangiandual.SolveLagrangianDual(lgdSpec)
	if err != nil {
		return nil, err
	}
	isoRep, err := isotonicreg.CalibrateIsotonicPAVA(isoSpec)
	if err != nil {
		return nil, err
	}
	thsRep, err := thompsonsamp.AllocateThompsonSpotBandit(thsSpec)
	if err != nil {
		return nil, err
	}
	return &Wave37AssuranceBundle{
		Hungarian:      hngRep,
		LagrangianDual: lgdRep,
		IsotonicReg:    isoRep,
		ThompsonSamp:   thsRep,
		AllPassed:      hngRep.GateSafe && lgdRep.GateFeasible && isoRep.GateHealthy && thsRep.GateSolvent,
	}, nil
}
