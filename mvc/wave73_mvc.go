package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/booth"
	"github.com/ericsonweah/rawgo/primitives/fjs"
	"github.com/ericsonweah/rawgo/primitives/nagamochiibaraki"
	"github.com/ericsonweah/rawgo/primitives/thiele"
)

// Wave73AssuranceBundle composes all four Wave 73 standalone RawGo primitives (513..516)
// through their public APIs.
type Wave73AssuranceBundle struct {
	HighestOrdinal   int                                      `json:"highest_ordinal"`
	FJS              *fjs.FJSReport                           `json:"fjs"`
	NagamochiIbaraki *nagamochiibaraki.NagamochiIbarakiReport `json:"nagamochi_ibaraki"`
	Booth            *booth.BoothReport                       `json:"booth"`
	Thiele           *thiele.ThieleReport                     `json:"thiele"`
	AllPassed        bool                                     `json:"all_passed"`
}

// VerifyWave73Assurance executes all four Wave 73 mathematical certifiers in-process.
func VerifyWave73Assurance(
	fjsSpec fjs.FJSSpec,
	niSpec nagamochiibaraki.NagamochiIbarakiSpec,
	bthSpec booth.BoothSpec,
	thlSpec thiele.ThieleSpec,
) (*Wave73AssuranceBundle, error) {
	fjsRep, err := fjs.CertifyFJS(fjsSpec)
	if err != nil {
		return nil, err
	}
	niRep, err := nagamochiibaraki.CertifyNagamochiIbaraki(niSpec)
	if err != nil {
		return nil, err
	}
	bthRep, err := booth.ScanBooth(bthSpec)
	if err != nil {
		return nil, err
	}
	thlRep, err := thiele.SolveThiele(thlSpec)
	if err != nil {
		return nil, err
	}
	return &Wave73AssuranceBundle{
		HighestOrdinal:   thiele.PrimitiveOrdinal,
		FJS:              fjsRep,
		NagamochiIbaraki: niRep,
		Booth:            bthRep,
		Thiele:           thlRep,
		AllPassed:        fjsRep.GateFJSSafe && niRep.GateNagamochiIbarakiSafe && bthRep.GateBoothSafe && thlRep.GateThieleSafe,
	}, nil
}
