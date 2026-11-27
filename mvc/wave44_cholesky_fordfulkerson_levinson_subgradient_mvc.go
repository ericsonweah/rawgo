package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/cholesky"
	"github.com/ericsonweah/rawgo/primitives/fordfulkerson"
	"github.com/ericsonweah/rawgo/primitives/levinson"
	"github.com/ericsonweah/rawgo/primitives/subgradient"
)

// Wave44AssuranceBundle composes Banachiewicz-Cholesky L*L^T & Sylvester Inertia Certification,
// Gabow Delta-Capacity-Scaling Ford-Fulkerson Max-Flow & Min-Cut Certification,
// Levinson-Durbin Toeplitz Yule-Walker AR(p) & Schur Stability Scanning, and
// Polyak Step-Size Subgradient Nonsmooth Piecewise Spend Optimization via standalone APIs.
type Wave44AssuranceBundle struct {
	Cholesky      *cholesky.CholeskyReport
	FordFulkerson *fordfulkerson.FordFulkersonReport
	Levinson      *levinson.LevinsonReport
	Subgradient   *subgradient.SubgradientReport
	AllPassed     bool
}

// VerifyWave44Assurance executes all four Wave 44 verifiers across MVC.
func VerifyWave44Assurance(
	chlSpec cholesky.CholeskySpec,
	ffsSpec fordfulkerson.FordFulkersonSpec,
	levSpec levinson.LevinsonSpec,
	sbgSpec subgradient.SubgradientSpec,
) (*Wave44AssuranceBundle, error) {
	chlRep, err := cholesky.CertifyCholeskyInertia(chlSpec)
	if err != nil {
		return nil, err
	}
	ffsRep, err := fordfulkerson.CertifyFordFulkersonScaling(ffsSpec)
	if err != nil {
		return nil, err
	}
	levRep, err := levinson.ScanLevinsonToeplitz(levSpec)
	if err != nil {
		return nil, err
	}
	sbgRep, err := subgradient.OptimizeSubgradientPolyak(sbgSpec)
	if err != nil {
		return nil, err
	}
	return &Wave44AssuranceBundle{
		Cholesky:      chlRep,
		FordFulkerson: ffsRep,
		Levinson:      levRep,
		Subgradient:   sbgRep,
		AllPassed:     chlRep.GateSPDInertiaSafe && ffsRep.GateMaxFlowSafe && levRep.GateSchurStable && sbgRep.GateSubgradSafe,
	}, nil
}
