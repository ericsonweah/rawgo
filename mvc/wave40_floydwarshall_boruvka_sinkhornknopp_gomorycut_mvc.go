package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/boruvka"
	"github.com/ericsonweah/rawgo/primitives/floydwarshall"
	"github.com/ericsonweah/rawgo/primitives/gomorycut"
	"github.com/ericsonweah/rawgo/primitives/sinkhornknopp"
)

// Wave40AssuranceBundle composes Floyd-Warshall-Kleene All-Pairs Tropical Closure,
// Boruvka-Sollin Parallel Minimum-Spanning Broadcast Forests,
// Sinkhorn-Knopp Entropic Optimal Transport, and
// Gomory-Chvatal Fractional Cutting-Plane Integer Quota Solving via standalone public APIs.
type Wave40AssuranceBundle struct {
	FloydWarshall *floydwarshall.FloydWarshallReport
	Boruvka       *boruvka.BoruvkaReport
	SinkhornKnopp *sinkhornknopp.SinkhornKnoppReport
	GomoryCut     *gomorycut.GomoryCutReport
	AllPassed     bool
}

// VerifyWave40Assurance executes all four Wave 40 verifiers across MVC.
func VerifyWave40Assurance(
	fwSpec floydwarshall.FloydWarshallSpec,
	brvSpec boruvka.BoruvkaSpec,
	sknSpec sinkhornknopp.SinkhornKnoppSpec,
	gmcSpec gomorycut.GomoryCutSpec,
) (*Wave40AssuranceBundle, error) {
	fwRep, err := floydwarshall.ComputeFloydWarshallClosure(fwSpec)
	if err != nil {
		return nil, err
	}
	brvRep, err := boruvka.SynthesizeBoruvkaForest(brvSpec)
	if err != nil {
		return nil, err
	}
	sknRep, err := sinkhornknopp.BalanceSinkhornTransport(sknSpec)
	if err != nil {
		return nil, err
	}
	gmcRep, err := gomorycut.SolveGomoryCuttingPlane(gmcSpec)
	if err != nil {
		return nil, err
	}
	return &Wave40AssuranceBundle{
		FloydWarshall: fwRep,
		Boruvka:       brvRep,
		SinkhornKnopp: sknRep,
		GomoryCut:     gmcRep,
		AllPassed:     fwRep.GateMetric && brvRep.GateBroadcastSafe && sknRep.GateBalanced && gmcRep.GateIntegralSolvent,
	}, nil
}
