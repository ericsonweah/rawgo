package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/bellmanford"
	"github.com/ericsonweah/rawgo/primitives/ellipsoid"
	"github.com/ericsonweah/rawgo/primitives/kaczmarz"
	"github.com/ericsonweah/rawgo/primitives/tarjanscc"
)

// Wave39AssuranceBundle composes Bellman-Ford-Tarjan Negative-Cycle Detection,
// Tarjan O(V+E) Strongly Connected Components & 2-SAT Condensation,
// Khachiyan-Shor Deep-Cut Ellipsoid Feasibility, and
// Extended Motzkin-Kaczmarz Telemetry Tomography via standalone public APIs.
type Wave39AssuranceBundle struct {
	BellmanFord *bellmanford.BellmanFordReport
	TarjanSCC   *tarjanscc.TarjanSCCReport
	Ellipsoid   *ellipsoid.EllipsoidReport
	Kaczmarz    *kaczmarz.KaczmarzReport
	AllPassed   bool
}

// VerifyWave39Assurance executes all four Wave 39 verifiers across MVC.
func VerifyWave39Assurance(
	bmfSpec bellmanford.BellmanFordSpec,
	tscSpec tarjanscc.TarjanSCCSpec,
	elpSpec ellipsoid.EllipsoidSpec,
	kczSpec kaczmarz.KaczmarzSpec,
) (*Wave39AssuranceBundle, error) {
	bmfRep, err := bellmanford.DetectBellmanFordNegativeCycle(bmfSpec)
	if err != nil {
		return nil, err
	}
	tscRep, err := tarjanscc.CondenseTarjanSCC(tscSpec)
	if err != nil {
		return nil, err
	}
	elpRep, err := ellipsoid.CertifyEllipsoidFeasibility(elpSpec)
	if err != nil {
		return nil, err
	}
	kczRep, err := kaczmarz.ReconstructKaczmarzTomography(kczSpec)
	if err != nil {
		return nil, err
	}
	return &Wave39AssuranceBundle{
		BellmanFord: bmfRep,
		TarjanSCC:   tscRep,
		Ellipsoid:   elpRep,
		Kaczmarz:    kczRep,
		AllPassed:   bmfRep.GateConsistent && tscRep.GateRealizable && elpRep.GateSafe && kczRep.GateHealthy,
	}, nil
}
