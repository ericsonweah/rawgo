package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/pomdp"
	"github.com/ericsonweah/rawgo/primitives/submodular"
	"github.com/ericsonweah/rawgo/primitives/wassersteindro"
	"github.com/ericsonweah/rawgo/primitives/zonotope"
)

// Wave30AssuranceBundle composes Zonotope Minkowski Reachability, POMDP Point-Based Belief
// Canary Planning, Wasserstein Distributionally Robust Optimization, and Monotone Submodular
// Lazy-Greedy Sensor Placement via standalone public APIs.
type Wave30AssuranceBundle struct {
	Zonotope       *zonotope.ZonotopeReport
	POMDP          *pomdp.POMDPReport
	WassersteinDRO *wassersteindro.WassersteinDROReport
	Submodular     *submodular.SubmodularReport
	AllPassed      bool
}

// VerifyWave30Assurance executes all four Wave 30 verifiers across MVC.
func VerifyWave30Assurance(
	zonoSpec zonotope.ZonotopeSpec,
	pomdpSpec pomdp.POMDPSpec,
	droSpec wassersteindro.WassersteinDROSpec,
	subSpec submodular.SubmodularSpec,
) (*Wave30AssuranceBundle, error) {
	zRep, err := zonotope.VerifyZonotopeReachability(zonoSpec)
	if err != nil {
		return nil, err
	}
	pRep, err := pomdp.SolvePOMDPBeliefPlan(pomdpSpec)
	if err != nil {
		return nil, err
	}
	dRep, err := wassersteindro.OptimizeWassersteinDRO(droSpec)
	if err != nil {
		return nil, err
	}
	sRep, err := submodular.OptimizeSubmodularPlacement(subSpec)
	if err != nil {
		return nil, err
	}
	return &Wave30AssuranceBundle{
		Zonotope:       zRep,
		POMDP:          pRep,
		WassersteinDRO: dRep,
		Submodular:     sRep,
		AllPassed:      zRep.GateSafe && pRep.GateAllowed && dRep.GateStable && sRep.GateHealthy,
	}, nil
}
