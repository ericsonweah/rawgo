package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/dijkstra"
	"github.com/ericsonweah/rawgo/primitives/gmres"
	"github.com/ericsonweah/rawgo/primitives/prim"
	"github.com/ericsonweah/rawgo/primitives/proximalgrad"
)

// Wave42AssuranceBundle composes Pairing-Heap Dijkstra Arborescence & LP Dual Certification,
// Prim-Jarnik Priority-Cut Broadcast MST & Minimax Bottleneck Certification,
// Saad-Schultz Restarted GMRES(m) Arnoldi-Givens Non-Symmetric Solving, and
// Beck-Teboulle MFISTA l1-Sparse SKU Pruning via standalone public APIs.
type Wave42AssuranceBundle struct {
	Dijkstra     *dijkstra.DijkstraReport
	Prim         *prim.PrimReport
	GMRES        *gmres.GMRESReport
	ProximalGrad *proximalgrad.ProximalGradReport
	AllPassed    bool
}

// VerifyWave42Assurance executes all four Wave 42 verifiers across MVC.
func VerifyWave42Assurance(
	djkSpec dijkstra.DijkstraSpec,
	prmSpec prim.PrimSpec,
	gmrSpec gmres.GMRESSpec,
	pxgSpec proximalgrad.ProximalGradSpec,
) (*Wave42AssuranceBundle, error) {
	djkRep, err := dijkstra.CertifyDijkstraArborescence(djkSpec)
	if err != nil {
		return nil, err
	}
	prmRep, err := prim.SynthesizePrimBroadcastTree(prmSpec)
	if err != nil {
		return nil, err
	}
	gmrRep, err := gmres.SolveGMRESArnoldi(gmrSpec)
	if err != nil {
		return nil, err
	}
	pxgRep, err := proximalgrad.OptimizeProximalGradSparse(pxgSpec)
	if err != nil {
		return nil, err
	}
	return &Wave42AssuranceBundle{
		Dijkstra:     djkRep,
		Prim:         prmRep,
		GMRES:        gmrRep,
		ProximalGrad: pxgRep,
		AllPassed:    djkRep.GateArborescenceSafe && prmRep.GateBroadcastSafe && gmrRep.GateConverged && pxgRep.GateSparseSafe,
	}, nil
}
