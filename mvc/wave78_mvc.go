package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/borwein"
	"github.com/ericsonweah/rawgo/primitives/cherkasskygoldberg"
	"github.com/ericsonweah/rawgo/primitives/colussigalil"
	"github.com/ericsonweah/rawgo/primitives/smythrun"
)

// Wave78AssuranceBundle composes all four Wave 78 standalone RawGo primitives (533..536)
// through their supported public APIs.
type Wave78AssuranceBundle struct {
	HighestOrdinal     int                                            `json:"highest_ordinal"`
	ColussiGalil       *colussigalil.ColussiGalilReport               `json:"colussi_galil"`
	CherkasskyGoldberg *cherkasskygoldberg.CherkasskyGoldbergReport   `json:"cherkassky_goldberg"`
	SmythRun           *smythrun.SmythRunReport                       `json:"smyth_run"`
	Borwein            *borwein.BorweinReport                         `json:"borwein"`
	AllPassed          bool                                           `json:"all_passed"`
}

// VerifyWave78Assurance executes all four Wave 78 mathematical certifiers in-process.
func VerifyWave78Assurance(
	cglSpec colussigalil.ColussiGalilSpec,
	chgSpec cherkasskygoldberg.CherkasskyGoldbergSpec,
	smrSpec smythrun.SmythRunSpec,
	brwSpec borwein.BorweinSpec,
) (*Wave78AssuranceBundle, error) {
	cglRep, err := colussigalil.CertifyColussiGalil(cglSpec)
	if err != nil {
		return nil, err
	}
	chgRep, err := cherkasskygoldberg.CertifyCherkasskyGoldberg(chgSpec)
	if err != nil {
		return nil, err
	}
	smrRep, err := smythrun.ScanSmythRun(smrSpec)
	if err != nil {
		return nil, err
	}
	brwRep, err := borwein.SolveBorwein(brwSpec)
	if err != nil {
		return nil, err
	}
	return &Wave78AssuranceBundle{
		HighestOrdinal:     borwein.PrimitiveOrdinal,
		ColussiGalil:       cglRep,
		CherkasskyGoldberg: chgRep,
		SmythRun:           smrRep,
		Borwein:            brwRep,
		AllPassed:          cglRep.GateColussiGalilSafe && chgRep.GateCherkasskyGoldbergSafe && smrRep.GateSmythRunSafe && brwRep.GateBorweinSafe,
	}, nil
}
