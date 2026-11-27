package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/hjireach"
	"github.com/ericsonweah/rawgo/primitives/relalg"
	"github.com/ericsonweah/rawgo/primitives/roughpath"
	"github.com/ericsonweah/rawgo/primitives/vcgmech"
)

// Wave25AssuranceBundle aggregates the four Wave 25 formal verification &
// mechanism primitives through their public standalone APIs.
type Wave25AssuranceBundle struct {
	RelAlg    *relalg.RewriteReport
	HJIReach  *hjireach.HostHJIReport
	RoughPath *roughpath.SignatureReport
	VCGMech   *vcgmech.ClearingReport
	AllPassed bool
}

// VerifyWave25Assurance composes relalg, hjireach, roughpath, and vcgmech in MVC.
func VerifyWave25Assurance(
	relSpec relalg.RewriteSpec,
	hjiSpec hjireach.HostHJISpec,
	rpSpec roughpath.SignatureSpec,
	vcgSpec vcgmech.ClearingSpec,
) (*Wave25AssuranceBundle, error) {
	relRep, err := relalg.VerifyConjunctiveEquivalence(relSpec)
	if err != nil {
		return nil, err
	}
	hjiRep, err := hjireach.VerifyHostHJIReachability(hjiSpec)
	if err != nil {
		return nil, err
	}
	rpRep, err := roughpath.VerifyRoughPathSignature(rpSpec)
	if err != nil {
		return nil, err
	}
	vcgRep, err := vcgmech.ClearVCGMechanism(vcgSpec)
	if err != nil {
		return nil, err
	}
	return &Wave25AssuranceBundle{
		RelAlg:    relRep,
		HJIReach:  hjiRep,
		RoughPath: rpRep,
		VCGMech:   vcgRep,
		AllPassed: relRep.GatePassed && hjiRep.GateAllowed && rpRep.GateHealthy && vcgRep.GatePassed,
	}, nil
}
