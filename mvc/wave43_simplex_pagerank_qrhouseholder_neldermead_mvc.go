package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/neldermead"
	"github.com/ericsonweah/rawgo/primitives/pagerank"
	"github.com/ericsonweah/rawgo/primitives/qrhouseholder"
	"github.com/ericsonweah/rawgo/primitives/simplex"
)

// Wave43AssuranceBundle composes Dantzig Two-Phase Revised Simplex & Bland Anti-Cycling Certification,
// Brin-Page Power-Iteration & Perron-Frobenius Spectral Centrality Auditing,
// Businger-Golub Rank-Revealing Householder QR Sensor Regression, and
// Lagarias-Reeds-Wright-Wright Nelder-Mead Derivative-Free Polytope Optimization via standalone APIs.
type Wave43AssuranceBundle struct {
	Simplex       *simplex.SimplexReport
	PageRank      *pagerank.PageRankReport
	QRHouseholder *qrhouseholder.QRHouseholderReport
	NelderMead    *neldermead.NelderMeadReport
	AllPassed     bool
}

// VerifyWave43Assurance executes all four Wave 43 verifiers across MVC.
func VerifyWave43Assurance(
	spxSpec simplex.SimplexSpec,
	prkSpec pagerank.PageRankSpec,
	qrhSpec qrhouseholder.QRHouseholderSpec,
	nmdSpec neldermead.NelderMeadSpec,
) (*Wave43AssuranceBundle, error) {
	spxRep, err := simplex.CertifySimplexPlacement(spxSpec)
	if err != nil {
		return nil, err
	}
	prkRep, err := pagerank.AuditPageRankCentrality(prkSpec)
	if err != nil {
		return nil, err
	}
	qrhRep, err := qrhouseholder.FactorizeAndSolveRRQR(qrhSpec)
	if err != nil {
		return nil, err
	}
	nmdRep, err := neldermead.OptimizeNelderMeadTuner(nmdSpec)
	if err != nil {
		return nil, err
	}
	return &Wave43AssuranceBundle{
		Simplex:       spxRep,
		PageRank:      prkRep,
		QRHouseholder: qrhRep,
		NelderMead:    nmdRep,
		AllPassed:     spxRep.GateVertexSafe && prkRep.GateCentralitySafe && qrhRep.GateOrthogonalSafe && nmdRep.GateTunerSafe,
	}, nil
}
