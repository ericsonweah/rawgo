package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/gabowmincut"
	"github.com/ericsonweah/rawgo/primitives/jeuring"
	"github.com/ericsonweah/rawgo/primitives/tunedbm"
	"github.com/ericsonweah/rawgo/primitives/wynnepsilon"
)

// Wave75AssuranceBundle composes all four Wave 75 standalone RawGo primitives (521..524)
// through their public APIs.
type Wave75AssuranceBundle struct {
	HighestOrdinal int                             `json:"highest_ordinal"`
	TunedBM        *tunedbm.TunedBMReport          `json:"tuned_bm"`
	GabowMinCut    *gabowmincut.GabowMinCutReport  `json:"gabow_min_cut"`
	Jeuring        *jeuring.JeuringReport          `json:"jeuring"`
	WynnEpsilon    *wynnepsilon.WynnEpsilonReport  `json:"wynn_epsilon"`
	AllPassed      bool                            `json:"all_passed"`
}

// VerifyWave75Assurance executes all four Wave 75 mathematical certifiers in-process.
func VerifyWave75Assurance(
	tbmSpec tunedbm.TunedBMSpec,
	gbwSpec gabowmincut.GabowMinCutSpec,
	jrgSpec jeuring.JeuringSpec,
	wynSpec wynnepsilon.WynnEpsilonSpec,
) (*Wave75AssuranceBundle, error) {
	tbmRep, err := tunedbm.CertifyTunedBM(tbmSpec)
	if err != nil {
		return nil, err
	}
	gbwRep, err := gabowmincut.CertifyGabowMinCut(gbwSpec)
	if err != nil {
		return nil, err
	}
	jrgRep, err := jeuring.ScanJeuring(jrgSpec)
	if err != nil {
		return nil, err
	}
	wynRep, err := wynnepsilon.SolveWynnEpsilon(wynSpec)
	if err != nil {
		return nil, err
	}
	return &Wave75AssuranceBundle{
		HighestOrdinal: wynnepsilon.PrimitiveOrdinal,
		TunedBM:        tbmRep,
		GabowMinCut:    gbwRep,
		Jeuring:        jrgRep,
		WynnEpsilon:    wynRep,
		AllPassed:      tbmRep.GateTunedBMSafe && gbwRep.GateGabowMinCutSafe && jrgRep.GateJeuringSafe && wynRep.GateWynnEpsilonSafe,
	}, nil
}
