package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/berryravindran"
	"github.com/ericsonweah/rawgo/primitives/floaterhormann"
	"github.com/ericsonweah/rawgo/primitives/gusfield"
	"github.com/ericsonweah/rawgo/primitives/kolpakovkucherov"
)

// Wave71AssuranceBundle composes all four Wave 71 standalone RawGo primitives (505..508)
// through their public APIs.
type Wave71AssuranceBundle struct {
	HighestOrdinal   int                                      `json:"highest_ordinal"`
	BerryRavindran   *berryravindran.BerryRavindranReport     `json:"berryravindran"`
	Gusfield         *gusfield.GusfieldReport                 `json:"gusfield"`
	KolpakovKucherov *kolpakovkucherov.KolpakovReport         `json:"kolpakovkucherov"`
	FloaterHormann   *floaterhormann.FloaterHormannReport     `json:"floaterhormann"`
	AllPassed        bool                                     `json:"all_passed"`
}

// VerifyWave71Assurance executes all four Wave 71 mathematical certifiers in-process.
func VerifyWave71Assurance(
	brSpec berryravindran.BerryRavindranSpec,
	gfSpec gusfield.GusfieldSpec,
	kkSpec kolpakovkucherov.KolpakovSpec,
	fhSpec floaterhormann.FloaterHormannSpec,
) (*Wave71AssuranceBundle, error) {
	brRep, err := berryravindran.CertifyBerryRavindran(brSpec)
	if err != nil {
		return nil, err
	}
	gfRep, err := gusfield.CertifyGusfield(gfSpec)
	if err != nil {
		return nil, err
	}
	kkRep, err := kolpakovkucherov.ScanKolpakovKucherov(kkSpec)
	if err != nil {
		return nil, err
	}
	fhRep, err := floaterhormann.SolveFloaterHormann(fhSpec)
	if err != nil {
		return nil, err
	}
	return &Wave71AssuranceBundle{
		HighestOrdinal:   floaterhormann.PrimitiveOrdinal,
		BerryRavindran:   brRep,
		Gusfield:         gfRep,
		KolpakovKucherov: kkRep,
		FloaterHormann:   fhRep,
		AllPassed:        brRep.GateBerryRavindranSafe && gfRep.GateGusfieldSafe && kkRep.GateKolpakovSafe && fhRep.GateFloaterHormannSafe,
	}, nil
}
