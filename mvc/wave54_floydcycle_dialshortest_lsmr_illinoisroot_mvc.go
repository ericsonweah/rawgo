package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/dialshortest"
	"github.com/ericsonweah/rawgo/primitives/floydcycle"
	"github.com/ericsonweah/rawgo/primitives/illinoisroot"
	"github.com/ericsonweah/rawgo/primitives/lsmr"
)

// Wave54AssuranceBundle composes Brent-Floyd O(1)-Space State-Machine Cycle Certification,
// Dial's O(V + E + C) Modulo-Bucket Shortest-Path Routing, Fong-Saunders Golub-Kahan LSMR
// Monotone Normal-Equation Solving, and Dowell-Jarratt Illinois 1/2-Retention Tariff Clearing.
type Wave54AssuranceBundle struct {
	FloydCycle   *floydcycle.FloydCycleReport
	DialShortest *dialshortest.DialShortestReport
	LSMR         *lsmr.LSMRReport
	IllinoisRoot *illinoisroot.IllinoisRootReport
	AllPassed    bool
}

// VerifyWave54Assurance executes all four Wave 54 verifiers across MVC.
func VerifyWave54Assurance(
	flcSpec floydcycle.FloydCycleSpec,
	dlbSpec dialshortest.DialShortestSpec,
	lsmrSpec lsmr.LSMRSpec,
	ilrSpec illinoisroot.IllinoisRootSpec,
) (*Wave54AssuranceBundle, error) {
	flcRep, err := floydcycle.CertifyFloydCycle(flcSpec)
	if err != nil {
		return nil, err
	}
	dlbRep, err := dialshortest.CertifyDialShortest(dlbSpec)
	if err != nil {
		return nil, err
	}
	lsmrRep, err := lsmr.ScanLSMR(lsmrSpec)
	if err != nil {
		return nil, err
	}
	ilrRep, err := illinoisroot.SolveIllinoisRootTariff(ilrSpec)
	if err != nil {
		return nil, err
	}
	return &Wave54AssuranceBundle{
		FloydCycle:   flcRep,
		DialShortest: dlbRep,
		LSMR:         lsmrRep,
		IllinoisRoot: ilrRep,
		AllPassed:    flcRep.GateFloydCycleSafe && dlbRep.GateDialSafe && lsmrRep.GateLSMRSafe && ilrRep.GateIllinoisSafe,
	}, nil
}
