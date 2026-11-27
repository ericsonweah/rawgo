package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/byzquorum"
	"github.com/ericsonweah/rawgo/primitives/conformal"
	"github.com/ericsonweah/rawgo/primitives/dpor"
	"github.com/ericsonweah/rawgo/primitives/farkasdual"
)

// Wave26AssuranceBundle composes Asymmetric Byzantine Quorums, DPOR Mazurkiewicz
// Concurrency, Adaptive Conformal Prediction, and Farkas LP-Duality via public APIs.
type Wave26AssuranceBundle struct {
	ByzQuorum  *byzquorum.AsymmetricQuorumReport
	DPOR       *dpor.ConcurrencyReport
	Conformal  *conformal.ConformalReport
	FarkasDual *farkasdual.QuotaLPReport
	AllPassed  bool
}

// VerifyWave26Assurance runs all four Wave 26 verifiers across MVC.
func VerifyWave26Assurance(
	bqSpec byzquorum.AsymmetricQuorumSpec,
	dpSpec dpor.ConcurrencySpec,
	cfSpec conformal.ConformalSpec,
	fkSpec farkasdual.QuotaLPSpec,
) (*Wave26AssuranceBundle, error) {
	bqRep, err := byzquorum.VerifyAsymmetricByzantineQuorum(bqSpec)
	if err != nil {
		return nil, err
	}
	dpRep, err := dpor.VerifyDPORConcurrency(dpSpec)
	if err != nil {
		return nil, err
	}
	cfRep, err := conformal.VerifyConformalSLAEnvelope(cfSpec)
	if err != nil {
		return nil, err
	}
	fkRep, err := farkasdual.CertifyQuotaFeasibility(fkSpec)
	if err != nil {
		return nil, err
	}
	return &Wave26AssuranceBundle{
		ByzQuorum:  bqRep,
		DPOR:       dpRep,
		Conformal:  cfRep,
		FarkasDual: fkRep,
		AllPassed:  bqRep.GateAllowed && dpRep.GatePassed && cfRep.GateHealthy && fkRep.GatePassed,
	}, nil
}
