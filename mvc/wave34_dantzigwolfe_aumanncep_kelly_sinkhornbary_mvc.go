package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/aumanncep"
	"github.com/ericsonweah/rawgo/primitives/dantzigwolfe"
	"github.com/ericsonweah/rawgo/primitives/kellycriterion"
	"github.com/ericsonweah/rawgo/primitives/sinkhornbary"
)

// Wave34AssuranceBundle composes Dantzig-Wolfe Column Generation Packing,
// Aumann Correlated Equilibrium & Swap-Regret Traffic Coordination,
// Fractional Kelly Doob-Supermartingale Spot Portfolio Allocation, and
// Cuturi Entropic Sinkhorn Wasserstein Barycenter Telemetry Aggregation via standalone public APIs.
type Wave34AssuranceBundle struct {
	DantzigWolfe *dantzigwolfe.DantzigWolfeReport
	AumannCEP    *aumanncep.AumannCEPReport
	Kelly        *kellycriterion.KellyCriterionReport
	SinkhornBary *sinkhornbary.SinkhornBaryReport
	AllPassed    bool
}

// VerifyWave34Assurance executes all four Wave 34 verifiers across MVC.
func VerifyWave34Assurance(
	dwSpec dantzigwolfe.DantzigWolfeSpec,
	cepSpec aumanncep.AumannCEPSpec,
	klySpec kellycriterion.KellyCriterionSpec,
	skbSpec sinkhornbary.SinkhornBarySpec,
) (*Wave34AssuranceBundle, error) {
	dwRep, err := dantzigwolfe.OptimizeDantzigWolfePacking(dwSpec)
	if err != nil {
		return nil, err
	}
	cepRep, err := aumanncep.CoordinateAumannEquilibrium(cepSpec)
	if err != nil {
		return nil, err
	}
	klyRep, err := kellycriterion.OptimizeKellyPortfolio(klySpec)
	if err != nil {
		return nil, err
	}
	skbRep, err := sinkhornbary.ComputeWassersteinBarycenter(skbSpec)
	if err != nil {
		return nil, err
	}
	return &Wave34AssuranceBundle{
		DantzigWolfe: dwRep,
		AumannCEP:    cepRep,
		Kelly:        klyRep,
		SinkhornBary: skbRep,
		AllPassed:    dwRep.GateSafe && cepRep.GateHealthy && klyRep.GateStable && skbRep.GateHealthy,
	}, nil
}
