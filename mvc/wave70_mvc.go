package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/crochemore"
	"github.com/ericsonweah/rawgo/primitives/kargerstein"
	"github.com/ericsonweah/rawgo/primitives/remez"
	"github.com/ericsonweah/rawgo/primitives/smithsearch"
)

// Wave70AssuranceBundle composes all four Wave 70 standalone RawGo primitives (501..504)
// through their public APIs, opening the 500+ Era.
type Wave70AssuranceBundle struct {
	HighestOrdinal int                             `json:"highest_ordinal"`
	SmithSearch    *smithsearch.SmithSearchReport  `json:"smithsearch"`
	KargerStein    *kargerstein.KargerSteinReport  `json:"kargerstein"`
	Crochemore     *crochemore.CrochemoreReport    `json:"crochemore"`
	Remez          *remez.RemezReport              `json:"remez"`
	AllPassed      bool                            `json:"all_passed"`
}

// VerifyWave70Assurance executes all four Wave 70 mathematical certifiers in-process.
func VerifyWave70Assurance(
	smSpec smithsearch.SmithSearchSpec,
	ksSpec kargerstein.KargerSteinSpec,
	crSpec crochemore.CrochemoreSpec,
	rmSpec remez.RemezSpec,
) (*Wave70AssuranceBundle, error) {
	smRep, err := smithsearch.CertifySmithSearch(smSpec)
	if err != nil {
		return nil, err
	}
	ksRep, err := kargerstein.CertifyKargerStein(ksSpec)
	if err != nil {
		return nil, err
	}
	crRep, err := crochemore.ScanCrochemore(crSpec)
	if err != nil {
		return nil, err
	}
	rmRep, err := remez.SolveRemez(rmSpec)
	if err != nil {
		return nil, err
	}
	return &Wave70AssuranceBundle{
		HighestOrdinal: remez.PrimitiveOrdinal,
		SmithSearch:    smRep,
		KargerStein:    ksRep,
		Crochemore:     crRep,
		Remez:          rmRep,
		AllPassed:      smRep.GateSmithSafe && ksRep.GateKargerSteinSafe && crRep.GateCrochemoreSafe && rmRep.GateRemezSafe,
	}, nil
}
