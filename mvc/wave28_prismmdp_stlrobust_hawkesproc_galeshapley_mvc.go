package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/galeshapley"
	"github.com/ericsonweah/rawgo/primitives/hawkesproc"
	"github.com/ericsonweah/rawgo/primitives/prismmdp"
	"github.com/ericsonweah/rawgo/primitives/stlrobust"
)

// Wave28AssuranceBundle composes PRISM-Style PCTL Markov Decision Processes, Quantitative
// Signal Temporal Logic (STL) Robustness, Multivariate Hawkes Point Processes, and
// Gale-Shapley Capacitated Stable Matching via public APIs.
type Wave28AssuranceBundle struct {
	PRISMMDP    *prismmdp.MDPReport
	STLRobust   *stlrobust.STLRobustnessReport
	HawkesProc  *hawkesproc.HawkesCascadeReport
	GaleShapley *galeshapley.StableMatchingReport
	AllPassed   bool
}

// VerifyWave28Assurance runs all four Wave 28 verifiers across MVC.
func VerifyWave28Assurance(
	mdpSpec prismmdp.MDPSpec,
	stlSpec stlrobust.STLSpec,
	hkSpec hawkesproc.HawkesSpec,
	gsSpec galeshapley.StableMatchingSpec,
) (*Wave28AssuranceBundle, error) {
	mdpRep, err := prismmdp.VerifyPCTLMarkovDecisionProcess(mdpSpec)
	if err != nil {
		return nil, err
	}
	stlRep, err := stlrobust.EvaluateSTLRobustness(stlSpec)
	if err != nil {
		return nil, err
	}
	hkRep, err := hawkesproc.AnalyzeHawkesCascade(hkSpec)
	if err != nil {
		return nil, err
	}
	gsRep, err := galeshapley.SolveCapacitatedStableMatching(gsSpec)
	if err != nil {
		return nil, err
	}
	return &Wave28AssuranceBundle{
		PRISMMDP:    mdpRep,
		STLRobust:   stlRep,
		HawkesProc:  hkRep,
		GaleShapley: gsRep,
		AllPassed:   mdpRep.GateAllowed && stlRep.GateHealthy && hkRep.GateHealthy && gsRep.GateStable,
	}, nil
}
