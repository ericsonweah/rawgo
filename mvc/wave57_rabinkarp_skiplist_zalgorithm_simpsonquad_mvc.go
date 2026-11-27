package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/rabinkarp"
	"github.com/ericsonweah/rawgo/primitives/simpsonquad"
	"github.com/ericsonweah/rawgo/primitives/skiplist"
	"github.com/ericsonweah/rawgo/primitives/zalgorithm"
)

// Wave57AssuranceBundle composes Karp-Rabin Modular Rolling-Hash & Las Vegas Stream Certification,
// Pugh Multi-Level SkipList Express-Lane Routing, Gusfield Linear-Time Z-Box [L,R] Telemetry
// Motif Scanning (450th RawGo Primitive), and Lyness Adaptive Simpson Burst-Tariff Quadrature.
type Wave57AssuranceBundle struct {
	RabinKarp   *rabinkarp.RabinKarpReport
	SkipList    *skiplist.SkipListReport
	ZAlgorithm  *zalgorithm.ZAlgorithmReport
	SimpsonQuad *simpsonquad.SimpsonQuadReport
	AllPassed   bool
}

// VerifyWave57Assurance executes all four Wave 57 verifiers across MVC.
func VerifyWave57Assurance(
	rkSpec rabinkarp.RabinKarpSpec,
	skSpec skiplist.SkipListSpec,
	zaSpec zalgorithm.ZAlgorithmSpec,
	sqSpec simpsonquad.SimpsonQuadSpec,
) (*Wave57AssuranceBundle, error) {
	rkRep, err := rabinkarp.CertifyRabinKarp(rkSpec)
	if err != nil {
		return nil, err
	}
	skRep, err := skiplist.CertifySkipList(skSpec)
	if err != nil {
		return nil, err
	}
	zaRep, err := zalgorithm.ScanZAlgorithm(zaSpec)
	if err != nil {
		return nil, err
	}
	sqRep, err := simpsonquad.SolveSimpsonQuad(sqSpec)
	if err != nil {
		return nil, err
	}
	return &Wave57AssuranceBundle{
		RabinKarp:   rkRep,
		SkipList:    skRep,
		ZAlgorithm:  zaRep,
		SimpsonQuad: sqRep,
		AllPassed:   rkRep.GateRabinKarpSafe && skRep.GateSkipListSafe && zaRep.GateZAlgorithmSafe && sqRep.GateSimpsonSafe,
	}, nil
}
