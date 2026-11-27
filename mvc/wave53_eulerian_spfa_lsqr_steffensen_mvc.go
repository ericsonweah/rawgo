package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/eulerian"
	"github.com/ericsonweah/rawgo/primitives/lsqr"
	"github.com/ericsonweah/rawgo/primitives/spfa"
	"github.com/ericsonweah/rawgo/primitives/steffensen"
)

// Wave53AssuranceBundle composes Hierholzer O(E) Directed/Undirected Eulerian Circuit
// & Trail Ring-Sweep Certification, Duan's SPFA SLF/LLL Queue & Negative-Cycle Peering
// Certification, Paige-Saunders Golub-Kahan Bidiagonalization LSQR Damped Least-Squares
// Solving, and Steffensen Derivative-Free Aitken-Delta^2 Quadratic Tariff Optimization.
type Wave53AssuranceBundle struct {
	Eulerian   *eulerian.EulerianReport
	SPFA       *spfa.SPFAReport
	LSQR       *lsqr.LSQRReport
	Steffensen *steffensen.SteffensenReport
	AllPassed  bool
}

// VerifyWave53Assurance executes all four Wave 53 verifiers across MVC.
func VerifyWave53Assurance(
	eulSpec eulerian.EulerianSpec,
	spfaSpec spfa.SPFASpec,
	lsqrSpec lsqr.LSQRSpec,
	stfSpec steffensen.SteffensenSpec,
) (*Wave53AssuranceBundle, error) {
	eulRep, err := eulerian.CertifyEulerian(eulSpec)
	if err != nil {
		return nil, err
	}
	spfaRep, err := spfa.CertifySPFA(spfaSpec)
	if err != nil {
		return nil, err
	}
	lsqrRep, err := lsqr.ScanLSQR(lsqrSpec)
	if err != nil {
		return nil, err
	}
	stfRep, err := steffensen.SolveSteffensenTariff(stfSpec)
	if err != nil {
		return nil, err
	}
	return &Wave53AssuranceBundle{
		Eulerian:   eulRep,
		SPFA:       spfaRep,
		LSQR:       lsqrRep,
		Steffensen: stfRep,
		AllPassed:  eulRep.GateEulerianSafe && spfaRep.GateSPFASafe && lsqrRep.GateLSQRSafe && stfRep.GateSteffensenSafe,
	}, nil
}
