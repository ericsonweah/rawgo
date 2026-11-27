package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/brent"
	"github.com/ericsonweah/rawgo/primitives/edmondsblossom"
	"github.com/ericsonweah/rawgo/primitives/johnsonsapsp"
	"github.com/ericsonweah/rawgo/primitives/minres"
)

// Wave45AssuranceBundle composes Edmonds Shrinking-Blossom General-Graph Matching & Tutte-Berge Certification,
// Johnson Potential-Reweighted All-Pairs Shortest Paths, Paige-Saunders MINRES Symmetric Indefinite Lanczos
// Saddle-Point Scanning, and Brent Safeguarded Parabolic-Golden & Dekker-Brent Equilibrium Optimization.
type Wave45AssuranceBundle struct {
	EdmondsBlossom *edmondsblossom.EdmondsBlossomReport
	JohnsonsAPSP   *johnsonsapsp.JohnsonsAPSPReport
	MINRES         *minres.MINRESReport
	Brent          *brent.BrentReport
	AllPassed      bool
}

// VerifyWave45Assurance executes all four Wave 45 verifiers across MVC.
func VerifyWave45Assurance(
	eblSpec edmondsblossom.EdmondsBlossomSpec,
	jhnSpec johnsonsapsp.JohnsonsAPSPSpec,
	mnrSpec minres.MINRESSpec,
	brtSpec brent.BrentSpec,
) (*Wave45AssuranceBundle, error) {
	eblRep, err := edmondsblossom.CertifyEdmondsBlossomMatching(eblSpec)
	if err != nil {
		return nil, err
	}
	jhnRep, err := johnsonsapsp.CertifyJohnsonsAPSP(jhnSpec)
	if err != nil {
		return nil, err
	}
	mnrRep, err := minres.ScanMINRESSaddle(mnrSpec)
	if err != nil {
		return nil, err
	}
	brtRep, err := brent.SolveBrentEquilibrium(brtSpec)
	if err != nil {
		return nil, err
	}
	return &Wave45AssuranceBundle{
		EdmondsBlossom: eblRep,
		JohnsonsAPSP:   jhnRep,
		MINRES:         mnrRep,
		Brent:          brtRep,
		AllPassed:      eblRep.GateBlossomSafe && jhnRep.GateAPSPVerified && mnrRep.GateMINRESSafe && brtRep.GateBrentSafe,
	}, nil
}
