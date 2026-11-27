package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/corecoalition"
	"github.com/ericsonweah/rawgo/primitives/eprocess"
	"github.com/ericsonweah/rawgo/primitives/ramadge"
	"github.com/ericsonweah/rawgo/primitives/sosprog"
)

// Wave27AssuranceBundle composes Ramadge-Wonham Supervisory Control, SOS Positivstellensatz
// Polynomial Barriers, Ville Martingale e-Processes, and Bondareva-Shapley Core/Nucleolus via public APIs.
type Wave27AssuranceBundle struct {
	Ramadge       *ramadge.SupervisorReport
	SOSProg       *sosprog.SOSBarrierReport
	EProcess      *eprocess.EProcessReport
	CoreCoalition *corecoalition.CoreCoalitionReport
	AllPassed     bool
}

// VerifyWave27Assurance runs all four Wave 27 verifiers across MVC.
func VerifyWave27Assurance(
	rwSpec ramadge.PlantSpec,
	sosSpec sosprog.BarrierPolynomialSpec,
	epSpec eprocess.EProcessSpec,
	ccSpec corecoalition.CooperativeCostSpec,
) (*Wave27AssuranceBundle, error) {
	rwRep, err := ramadge.SynthesizeSupremalSupervisor(rwSpec)
	if err != nil {
		return nil, err
	}
	sosRep, err := sosprog.CertifySOSPolynomialBarrier(sosSpec)
	if err != nil {
		return nil, err
	}
	epRep, err := eprocess.EvaluateMartingaleCanaryGate(epSpec)
	if err != nil {
		return nil, err
	}
	ccRep, err := corecoalition.SolveCoreAndNucleolus(ccSpec)
	if err != nil {
		return nil, err
	}
	return &Wave27AssuranceBundle{
		Ramadge:       rwRep,
		SOSProg:       sosRep,
		EProcess:      epRep,
		CoreCoalition: ccRep,
		AllPassed:     rwRep.GateAllowed && sosRep.GateCertified && epRep.GateHealthy && ccRep.GateStable,
	}, nil
}
