package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/astar"
	"github.com/ericsonweah/rawgo/primitives/conjugategrad"
	"github.com/ericsonweah/rawgo/primitives/karmarkar"
	"github.com/ericsonweah/rawgo/primitives/kruskal"
)

// Wave41AssuranceBundle composes Hart-Nilsson-Raphael A* Failover Planning,
// Kruskal Graphic-Matroid Minimum-Weight Basis Certification,
// Hestenes-Stiefel Preconditioned Conjugate Gradient Krylov Solving, and
// Karmarkar-Nesterov Central-Path Barrier Allocation via standalone public APIs.
type Wave41AssuranceBundle struct {
	AStar         *astar.AStarReport
	Kruskal       *kruskal.KruskalReport
	ConjugateGrad *conjugategrad.ConjugateGradReport
	Karmarkar     *karmarkar.KarmarkarReport
	AllPassed     bool
}

// VerifyWave41Assurance executes all four Wave 41 verifiers across MVC.
func VerifyWave41Assurance(
	astSpec astar.AStarSpec,
	krkSpec kruskal.KruskalSpec,
	pcgSpec conjugategrad.ConjugateGradSpec,
	kmkSpec karmarkar.KarmarkarSpec,
) (*Wave41AssuranceBundle, error) {
	astRep, err := astar.PlanAStarFailover(astSpec)
	if err != nil {
		return nil, err
	}
	krkRep, err := kruskal.CertifyKruskalMatroid(krkSpec)
	if err != nil {
		return nil, err
	}
	pcgRep, err := conjugategrad.SolveConjugateGradKrylov(pcgSpec)
	if err != nil {
		return nil, err
	}
	kmkRep, err := karmarkar.AllocateKarmarkarBarrier(kmkSpec)
	if err != nil {
		return nil, err
	}
	return &Wave41AssuranceBundle{
		AStar:         astRep,
		Kruskal:       krkRep,
		ConjugateGrad: pcgRep,
		Karmarkar:     kmkRep,
		AllPassed:     astRep.GateOptimal && krkRep.GateMatroidSafe && pcgRep.GateConverged && kmkRep.GateCentralSafe,
	}, nil
}
