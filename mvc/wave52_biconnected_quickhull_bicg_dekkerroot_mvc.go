package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/bicg"
	"github.com/ericsonweah/rawgo/primitives/biconnected"
	"github.com/ericsonweah/rawgo/primitives/dekkerroot"
	"github.com/ericsonweah/rawgo/primitives/quickhull"
)

// Wave52AssuranceBundle composes Hopcroft-Tarjan O(V + E) Edge-Stack Biconnected Components
// & Articulation Cut-Vertex Certification, Barber-Dobkin-Huhdanpaa Quickhull Farthest-Apex
// Peering Envelope Certification, Fletcher's Dual-Tridiagonal Biconjugate Gradient (BiCG)
// Solving, and Dekker's Contrapoint Secant-Bisection Tariff Optimization.
type Wave52AssuranceBundle struct {
	Biconnected *biconnected.BiconnectedReport
	Quickhull   *quickhull.QuickhullReport
	BiCG        *bicg.BiCGReport
	DekkerRoot  *dekkerroot.DekkerRootReport
	AllPassed   bool
}

// VerifyWave52Assurance executes all four Wave 52 verifiers across MVC.
func VerifyWave52Assurance(
	bccSpec biconnected.BiconnectedSpec,
	qhSpec quickhull.QuickhullSpec,
	bicgSpec bicg.BiCGSpec,
	dkrSpec dekkerroot.DekkerRootSpec,
) (*Wave52AssuranceBundle, error) {
	bccRep, err := biconnected.CertifyBiconnected(bccSpec)
	if err != nil {
		return nil, err
	}
	qhRep, err := quickhull.CertifyQuickhull(qhSpec)
	if err != nil {
		return nil, err
	}
	bicgRep, err := bicg.ScanBiCG(bicgSpec)
	if err != nil {
		return nil, err
	}
	dkrRep, err := dekkerroot.SolveDekkerRootTariff(dkrSpec)
	if err != nil {
		return nil, err
	}
	return &Wave52AssuranceBundle{
		Biconnected: bccRep,
		Quickhull:   qhRep,
		BiCG:        bicgRep,
		DekkerRoot:  dkrRep,
		AllPassed:   bccRep.GateBiconnectedSafe && qhRep.GateQuickhullSafe && bicgRep.GateBiCGSafe && dkrRep.GateDekkerSafe,
	}, nil
}
