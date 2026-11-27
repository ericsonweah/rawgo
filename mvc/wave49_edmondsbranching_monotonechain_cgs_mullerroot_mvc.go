package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/cgs"
	"github.com/ericsonweah/rawgo/primitives/edmondsbranching"
	"github.com/ericsonweah/rawgo/primitives/monotonechain"
	"github.com/ericsonweah/rawgo/primitives/mullerroot"
)

// Wave49AssuranceBundle composes Chu-Liu / Edmonds Directed Minimum Spanning Arborescence
// Certification, Andrew's O(n log n) Lower/Upper Monotone Chain & Minkowski Support Certification,
// Sonneveld Conjugate Gradient Squared (CGS) Polynomial-Squaring Non-Symmetric Solving, and
// Muller's Three-Point Quadratic Parabolic Interpolation Equilibrium Tariff Solving.
type Wave49AssuranceBundle struct {
	EdmondsBranching *edmondsbranching.EdmondsBranchingReport
	MonotoneChain    *monotonechain.MonotoneChainReport
	CGS              *cgs.CGSReport
	MullerRoot       *mullerroot.MullerRootReport
	AllPassed        bool
}

// VerifyWave49Assurance executes all four Wave 49 verifiers across MVC.
func VerifyWave49Assurance(
	edbSpec edmondsbranching.EdmondsBranchingSpec,
	mchSpec monotonechain.MonotoneChainSpec,
	cgsSpec cgs.CGSSpec,
	mlrSpec mullerroot.MullerRootSpec,
) (*Wave49AssuranceBundle, error) {
	edbRep, err := edmondsbranching.CertifyEdmondsBranching(edbSpec)
	if err != nil {
		return nil, err
	}
	mchRep, err := monotonechain.CertifyMonotoneChainEnvelope(mchSpec)
	if err != nil {
		return nil, err
	}
	cgsRep, err := cgs.ScanCGS(cgsSpec)
	if err != nil {
		return nil, err
	}
	mlrRep, err := mullerroot.SolveMullerRootTariff(mlrSpec)
	if err != nil {
		return nil, err
	}
	return &Wave49AssuranceBundle{
		EdmondsBranching: edbRep,
		MonotoneChain:    mchRep,
		CGS:              cgsRep,
		MullerRoot:       mlrRep,
		AllPassed:        edbRep.GateEdmondsBranchingSafe && mchRep.GateMonotoneChainSafe && cgsRep.GateCGSSafe && mlrRep.GateMullerSafe,
	}, nil
}
