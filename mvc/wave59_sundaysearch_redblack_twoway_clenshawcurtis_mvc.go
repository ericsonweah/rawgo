package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/clenshawcurtis"
	"github.com/ericsonweah/rawgo/primitives/redblack"
	"github.com/ericsonweah/rawgo/primitives/sundaysearch"
	"github.com/ericsonweah/rawgo/primitives/twoway"
)

// Wave59AssuranceBundle composes Sunday Quick-Search m+1 Next-Byte Stream Certification,
// Guibas-Sedgewick / CLRS Red-Black Strict Black-Height Routing, Crochemore-Perrin Critical
// Factorization Two-Way O(1)-Space Scanning, and Clenshaw-Curtis Spectral Quadrature.
type Wave59AssuranceBundle struct {
	SundaySearch   *sundaysearch.SundayReport
	RedBlack       *redblack.RedBlackReport
	TwoWay         *twoway.TwoWayReport
	ClenshawCurtis *clenshawcurtis.ClenshawCurtisReport
	AllPassed      bool
}

// VerifyWave59Assurance executes all four Wave 59 verifiers across MVC.
func VerifyWave59Assurance(
	sunSpec sundaysearch.SundaySpec,
	rbSpec redblack.RedBlackSpec,
	twSpec twoway.TwoWaySpec,
	ccSpec clenshawcurtis.ClenshawCurtisSpec,
) (*Wave59AssuranceBundle, error) {
	sunRep, err := sundaysearch.CertifySundaySearch(sunSpec)
	if err != nil {
		return nil, err
	}
	rbRep, err := redblack.CertifyRedBlack(rbSpec)
	if err != nil {
		return nil, err
	}
	twRep, err := twoway.ScanTwoWay(twSpec)
	if err != nil {
		return nil, err
	}
	ccRep, err := clenshawcurtis.SolveClenshawCurtis(ccSpec)
	if err != nil {
		return nil, err
	}
	return &Wave59AssuranceBundle{
		SundaySearch:   sunRep,
		RedBlack:       rbRep,
		TwoWay:         twRep,
		ClenshawCurtis: ccRep,
		AllPassed:      sunRep.GateSundaySafe && rbRep.GateRedBlackSafe && twRep.GateTwoWaySafe && ccRep.GateClenshawCurtisSafe,
	}, nil
}
