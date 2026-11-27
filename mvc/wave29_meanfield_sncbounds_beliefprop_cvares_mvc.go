package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/beliefprop"
	"github.com/ericsonweah/rawgo/primitives/cvares"
	"github.com/ericsonweah/rawgo/primitives/meanfield"
	"github.com/ericsonweah/rawgo/primitives/sncbounds"
)

// Wave29AssuranceBundle composes Mean-Field Game Fokker-Planck-HJB Autoscaling Equilibria,
// Stochastic Network Calculus MGF Tail Bounds, Factor-Graph Loopy Belief Propagation & Bethe
// Free-Energy Fault Localization, and Rockafellar-Uryasev Coherent CVaR Capacity Planning.
type Wave29AssuranceBundle struct {
	MeanField  *meanfield.MeanFieldReport
	SNCBounds  *sncbounds.SNCReport
	BeliefProp *beliefprop.BeliefPropReport
	CVaRES     *cvares.CVaRPlanningReport
	AllPassed  bool
}

// VerifyWave29Assurance executes all four Wave 29 verifiers via their standalone public APIs.
func VerifyWave29Assurance(
	mfgSpec meanfield.MeanFieldSpec,
	sncSpec sncbounds.SNCSpec,
	bpSpec beliefprop.FactorGraphSpec,
	cvSpec cvares.CVaRPlanningSpec,
) (*Wave29AssuranceBundle, error) {
	mfgRep, err := meanfield.SolveMeanFieldEquilibrium(mfgSpec)
	if err != nil {
		return nil, err
	}
	sncRep, err := sncbounds.CertifySNCMGFBounds(sncSpec)
	if err != nil {
		return nil, err
	}
	bpRep, err := beliefprop.RunLoopyBeliefPropagation(bpSpec)
	if err != nil {
		return nil, err
	}
	cvRep, err := cvares.OptimizeCoherentCVaRCapacity(cvSpec)
	if err != nil {
		return nil, err
	}
	return &Wave29AssuranceBundle{
		MeanField:  mfgRep,
		SNCBounds:  sncRep,
		BeliefProp: bpRep,
		CVaRES:     cvRep,
		AllPassed:  mfgRep.GateAllowed && sncRep.GateHealthy && bpRep.GateHealthy && cvRep.GateStable,
	}, nil
}
