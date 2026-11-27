package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/brezinshanks"
	"github.com/ericsonweah/rawgo/primitives/galilamir"
	"github.com/ericsonweah/rawgo/primitives/kolpakovruns"
	"github.com/ericsonweah/rawgo/primitives/mkmflow"
)

// Wave82AssuranceBundle composes all four Wave 82 standalone RawGo primitives (549..552,
// crossing the 550-Primitive Milestone with mkmflow!) through their supported public APIs.
type Wave82AssuranceBundle struct {
	HighestOrdinal        int                               `json:"highest_ordinal"`
	Includes550Milestone  bool                              `json:"includes_550_milestone"`
	GalilAmir             *galilamir.GalilAmirReport        `json:"galil_amir"`
	MKMFlow               *mkmflow.MKMFlowReport            `json:"mkm_flow"`
	KolpakovRuns          *kolpakovruns.KolpakovRunsReport  `json:"kolpakov_runs"`
	BrezinShanks          *brezinshanks.BrezinShanksReport  `json:"brezin_shanks"`
	AllPassed             bool                              `json:"all_passed"`
}

// VerifyWave82Assurance executes all four Wave 82 mathematical certifiers in-process.
func VerifyWave82Assurance(
	gamSpec galilamir.GalilAmirSpec,
	mkmSpec mkmflow.MKMFlowSpec,
	klrSpec kolpakovruns.KolpakovRunsSpec,
	bzsSpec brezinshanks.BrezinShanksSpec,
) (*Wave82AssuranceBundle, error) {
	gamRep, err := galilamir.CertifyGalilAmir(gamSpec)
	if err != nil {
		return nil, err
	}
	mkmRep, err := mkmflow.CertifyMKMFlow(mkmSpec)
	if err != nil {
		return nil, err
	}
	klrRep, err := kolpakovruns.ScanKolpakovRuns(klrSpec)
	if err != nil {
		return nil, err
	}
	bzsRep, err := brezinshanks.SolveBrezinShanks(bzsSpec)
	if err != nil {
		return nil, err
	}
	return &Wave82AssuranceBundle{
		HighestOrdinal:       brezinshanks.PrimitiveOrdinal,
		Includes550Milestone: mkmRep.IsMilestone550 && mkmRep.PrimitiveOrdinal == 550,
		GalilAmir:            gamRep,
		MKMFlow:              mkmRep,
		KolpakovRuns:         klrRep,
		BrezinShanks:         bzsRep,
		AllPassed:            gamRep.GateGalilAmirSafe && mkmRep.GateMKMFlowSafe && klrRep.GateKolpakovRunsSafe && bzsRep.GateBrezinShanksSafe,
	}, nil
}
