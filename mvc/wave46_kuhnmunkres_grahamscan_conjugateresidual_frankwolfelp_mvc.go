package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/conjugateresidual"
	"github.com/ericsonweah/rawgo/primitives/frankwolfelp"
	"github.com/ericsonweah/rawgo/primitives/grahamscan"
	"github.com/ericsonweah/rawgo/primitives/kuhnmunkres"
)

// Wave46AssuranceBundle composes Kuhn-Munkres O(n^3) Primal-Dual Assignment Certification,
// Graham Scan Polar-Angle Monotone-Stack Convex Hull & Pareto Frontier Certification,
// Stiefel-Hestenes Conjugate Residual (CR) Hermitian Indefinite Minimization, and
// Away-Step Frank-Wolfe Conditional Gradient Projection-Free Polytope Optimization.
type Wave46AssuranceBundle struct {
	KuhnMunkres       *kuhnmunkres.KuhnMunkresReport
	GrahamScan        *grahamscan.GrahamScanReport
	ConjugateResidual *conjugateresidual.ConjugateResidualReport
	FrankWolfeLP      *frankwolfelp.FrankWolfeLPReport
	AllPassed         bool
}

// VerifyWave46Assurance executes all four Wave 46 verifiers across MVC.
func VerifyWave46Assurance(
	kmkSpec kuhnmunkres.KuhnMunkresSpec,
	grsSpec grahamscan.GrahamScanSpec,
	cjrSpec conjugateresidual.ConjugateResidualSpec,
	fwlSpec frankwolfelp.FrankWolfeLPSpec,
) (*Wave46AssuranceBundle, error) {
	kmkRep, err := kuhnmunkres.CertifyKuhnMunkresAssignment(kmkSpec)
	if err != nil {
		return nil, err
	}
	grsRep, err := grahamscan.CertifyGrahamScanHull(grsSpec)
	if err != nil {
		return nil, err
	}
	cjrRep, err := conjugateresidual.ScanConjugateResidual(cjrSpec)
	if err != nil {
		return nil, err
	}
	fwlRep, err := frankwolfelp.SolveFrankWolfePortfolio(fwlSpec)
	if err != nil {
		return nil, err
	}
	return &Wave46AssuranceBundle{
		KuhnMunkres:       kmkRep,
		GrahamScan:        grsRep,
		ConjugateResidual: cjrRep,
		FrankWolfeLP:      fwlRep,
		AllPassed:         kmkRep.GateKuhnMunkresSafe && grsRep.GateGrahamHullSafe && cjrRep.GateCRSafe && fwlRep.GateFrankWolfeSafe,
	}, nil
}
