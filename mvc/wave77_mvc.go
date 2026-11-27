package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/breslauercolussimignosi"
	"github.com/ericsonweah/rawgo/primitives/goldbergrao"
	"github.com/ericsonweah/rawgo/primitives/gusfieldtandem"
	"github.com/ericsonweah/rawgo/primitives/weniger"
)

// Wave77AssuranceBundle composes all four Wave 77 standalone RawGo primitives (529..532,
// crossing the 530-Primitive Milestone!) through their public APIs.
type Wave77AssuranceBundle struct {
	HighestOrdinal          int                                                      `json:"highest_ordinal"`
	BreslauerColussiMignosi *breslauercolussimignosi.BreslauerColussiMignosiReport   `json:"breslauer_colussi_mignosi"`
	GoldbergRao             *goldbergrao.GoldbergRaoReport                           `json:"goldberg_rao"`
	GusfieldTandem          *gusfieldtandem.GusfieldTandemReport                     `json:"gusfield_tandem"`
	Weniger                 *weniger.WenigerReport                                   `json:"weniger"`
	AllPassed               bool                                                     `json:"all_passed"`
}

// VerifyWave77Assurance executes all four Wave 77 mathematical certifiers in-process.
func VerifyWave77Assurance(
	bcmSpec breslauercolussimignosi.BreslauerColussiMignosiSpec,
	gbrSpec goldbergrao.GoldbergRaoSpec,
	gtdSpec gusfieldtandem.GusfieldTandemSpec,
	wenSpec weniger.WenigerSpec,
) (*Wave77AssuranceBundle, error) {
	bcmRep, err := breslauercolussimignosi.CertifyBreslauerColussiMignosi(bcmSpec)
	if err != nil {
		return nil, err
	}
	gbrRep, err := goldbergrao.CertifyGoldbergRao(gbrSpec)
	if err != nil {
		return nil, err
	}
	gtdRep, err := gusfieldtandem.ScanGusfieldTandem(gtdSpec)
	if err != nil {
		return nil, err
	}
	wenRep, err := weniger.SolveWeniger(wenSpec)
	if err != nil {
		return nil, err
	}
	return &Wave77AssuranceBundle{
		HighestOrdinal:          weniger.PrimitiveOrdinal,
		BreslauerColussiMignosi: bcmRep,
		GoldbergRao:             gbrRep,
		GusfieldTandem:          gtdRep,
		Weniger:                 wenRep,
		AllPassed:               bcmRep.GateBreslauerColussiMignosiSafe && gbrRep.GateGoldbergRaoSafe && gtdRep.GateGusfieldTandemSafe && wenRep.GateWenigerSafe,
	}, nil
}
