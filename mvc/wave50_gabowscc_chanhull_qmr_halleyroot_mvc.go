package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/chanhull"
	"github.com/ericsonweah/rawgo/primitives/gabowscc"
	"github.com/ericsonweah/rawgo/primitives/halleyroot"
	"github.com/ericsonweah/rawgo/primitives/qmr"
)

// Wave50AssuranceBundle composes Gabow Path-Based Two-Stack O(V + E) Strongly Connected
// Components Certification, Timothy Chan's Optimal O(n log h) Shattered-Subhull Peering
// Envelope Certification, Freund-Nachtigal Two-Sided Bi-Lanczos QMR Solving, and Halley's
// Cubic-Order (p = 3) Rational Hyperbolic-Tangent Tariff Optimization.
type Wave50AssuranceBundle struct {
	GabowSCC   *gabowscc.GabowSCCReport
	ChanHull   *chanhull.ChanHullReport
	QMR        *qmr.QMRReport
	HalleyRoot *halleyroot.HalleyRootReport
	AllPassed  bool
}

// VerifyWave50Assurance executes all four Wave 50 verifiers across MVC.
func VerifyWave50Assurance(
	gbwSpec gabowscc.GabowSCCSpec,
	chnSpec chanhull.ChanHullSpec,
	qmrSpec qmr.QMRSpec,
	hlySpec halleyroot.HalleyRootSpec,
) (*Wave50AssuranceBundle, error) {
	gbwRep, err := gabowscc.CertifyGabowSCC(gbwSpec)
	if err != nil {
		return nil, err
	}
	chnRep, err := chanhull.CertifyChanHull(chnSpec)
	if err != nil {
		return nil, err
	}
	qmrRep, err := qmr.ScanQMR(qmrSpec)
	if err != nil {
		return nil, err
	}
	hlyRep, err := halleyroot.SolveHalleyRootTariff(hlySpec)
	if err != nil {
		return nil, err
	}
	return &Wave50AssuranceBundle{
		GabowSCC:   gbwRep,
		ChanHull:   chnRep,
		QMR:        qmrRep,
		HalleyRoot: hlyRep,
		AllPassed:  gbwRep.GateGabowSCCSafe && chnRep.GateChanHullSafe && qmrRep.GateQMRSafe && hlyRep.GateHalleySafe,
	}, nil
}
