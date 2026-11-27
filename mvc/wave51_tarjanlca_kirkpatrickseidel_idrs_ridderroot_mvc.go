package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/idrs"
	"github.com/ericsonweah/rawgo/primitives/kirkpatrickseidel"
	"github.com/ericsonweah/rawgo/primitives/ridderroot"
	"github.com/ericsonweah/rawgo/primitives/tarjanlca"
)

// Wave51AssuranceBundle composes Tarjan's Offline Disjoint-Set Union-Find O((V + Q) alpha(V))
// LCA & Blast-Radius Certification, Kirkpatrick-Seidel "Marriage-Before-Conquest" O(n log h)
// Bridge Hull Certification, Sonneveld-van Gijzen Induced Dimension Reduction IDR(s) Solving,
// and Ridders' Exponential-Factor False-Position (p = sqrt(2)) Tariff Optimization.
type Wave51AssuranceBundle struct {
	TarjanLCA         *tarjanlca.TarjanLCAReport
	KirkpatrickSeidel *kirkpatrickseidel.KirkpatrickSeidelReport
	IDRS              *idrs.IDRSReport
	RidderRoot        *ridderroot.RidderRootReport
	AllPassed         bool
}

// VerifyWave51Assurance executes all four Wave 51 verifiers across MVC.
func VerifyWave51Assurance(
	tlcaSpec tarjanlca.TarjanLCASpec,
	ksSpec kirkpatrickseidel.KirkpatrickSeidelSpec,
	idrsSpec idrs.IDRSSpec,
	rdrSpec ridderroot.RidderRootSpec,
) (*Wave51AssuranceBundle, error) {
	tlcaRep, err := tarjanlca.CertifyTarjanLCA(tlcaSpec)
	if err != nil {
		return nil, err
	}
	ksRep, err := kirkpatrickseidel.CertifyKirkpatrickSeidel(ksSpec)
	if err != nil {
		return nil, err
	}
	idrsRep, err := idrs.ScanIDRS(idrsSpec)
	if err != nil {
		return nil, err
	}
	rdrRep, err := ridderroot.SolveRidderRootTariff(rdrSpec)
	if err != nil {
		return nil, err
	}
	return &Wave51AssuranceBundle{
		TarjanLCA:         tlcaRep,
		KirkpatrickSeidel: ksRep,
		IDRS:              idrsRep,
		RidderRoot:        rdrRep,
		AllPassed:         tlcaRep.GateTarjanLCASafe && ksRep.GateKSBridgeSafe && idrsRep.GateIDRSSafe && rdrRep.GateRiddersSafe,
	}, nil
}
