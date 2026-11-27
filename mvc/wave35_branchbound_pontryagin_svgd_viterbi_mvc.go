package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/branchbound"
	"github.com/ericsonweah/rawgo/primitives/pontryagin"
	"github.com/ericsonweah/rawgo/primitives/steinvariational"
	"github.com/ericsonweah/rawgo/primitives/viterbihmm"
)

// Wave35AssuranceBundle composes Land-Doig Branch-and-Bound 0-1 MILP Placement,
// Pontryagin Maximum Principle TPBVP Burst Autoscaling,
// Stein Variational Gradient Descent (SVGD) RKHS Fleet Risk Posteriors, and
// Viterbi Max-Sum & Forward-Backward Latent Regime Decoding via standalone public APIs.
type Wave35AssuranceBundle struct {
	BranchBound      *branchbound.BranchBoundReport
	Pontryagin       *pontryagin.PontryaginReport
	SteinVariational *steinvariational.SteinVariationalReport
	ViterbiHMM       *viterbihmm.ViterbiHMMReport
	AllPassed        bool
}

// VerifyWave35Assurance executes all four Wave 35 verifiers across MVC.
func VerifyWave35Assurance(
	bnbSpec branchbound.BranchBoundSpec,
	pmpSpec pontryagin.PontryaginSpec,
	svgSpec steinvariational.SteinVariationalSpec,
	vhmSpec viterbihmm.ViterbiHMMSpec,
) (*Wave35AssuranceBundle, error) {
	bnbRep, err := branchbound.SolveBranchBoundMILP(bnbSpec)
	if err != nil {
		return nil, err
	}
	pmpRep, err := pontryagin.SynthesizePontryaginAutoscaler(pmpSpec)
	if err != nil {
		return nil, err
	}
	svgRep, err := steinvariational.RunSteinVariationalPosterior(svgSpec)
	if err != nil {
		return nil, err
	}
	vhmRep, err := viterbihmm.DecodeViterbiHMM(vhmSpec)
	if err != nil {
		return nil, err
	}
	return &Wave35AssuranceBundle{
		BranchBound:      bnbRep,
		Pontryagin:       pmpRep,
		SteinVariational: svgRep,
		ViterbiHMM:       vhmRep,
		AllPassed:        bnbRep.GateSafe && pmpRep.GateSafe && svgRep.GateStable && vhmRep.GateHealthy,
	}, nil
}
