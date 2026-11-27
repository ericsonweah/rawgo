package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/deolindalyndon"
	"github.com/ericsonweah/rawgo/primitives/kingrao"
	"github.com/ericsonweah/rawgo/primitives/sidiw"
	"github.com/ericsonweah/rawgo/primitives/twoalphabet"
)

// Wave80AssuranceBundle composes all four Wave 80 standalone RawGo primitives (541..544)
// through their supported public APIs.
type Wave80AssuranceBundle struct {
	HighestOrdinal int                                    `json:"highest_ordinal"`
	TwoAlphabet    *twoalphabet.TwoAlphabetReport         `json:"two_alphabet"`
	KingRao        *kingrao.KingRaoReport                 `json:"king_rao"`
	DeolindaLyndon *deolindalyndon.DeolindaLyndonReport   `json:"deolinda_lyndon"`
	SidiW          *sidiw.SidiWReport                     `json:"sidi_w"`
	AllPassed      bool                                   `json:"all_passed"`
}

// VerifyWave80Assurance executes all four Wave 80 mathematical certifiers in-process.
func VerifyWave80Assurance(
	twaSpec twoalphabet.TwoAlphabetSpec,
	krgSpec kingrao.KingRaoSpec,
	dlnSpec deolindalyndon.DeolindaLyndonSpec,
	sdwSpec sidiw.SidiWSpec,
) (*Wave80AssuranceBundle, error) {
	twaRep, err := twoalphabet.CertifyTwoAlphabet(twaSpec)
	if err != nil {
		return nil, err
	}
	krgRep, err := kingrao.CertifyKingRao(krgSpec)
	if err != nil {
		return nil, err
	}
	dlnRep, err := deolindalyndon.ScanDeolindaLyndon(dlnSpec)
	if err != nil {
		return nil, err
	}
	sdwRep, err := sidiw.SolveSidiW(sdwSpec)
	if err != nil {
		return nil, err
	}
	return &Wave80AssuranceBundle{
		HighestOrdinal: sidiw.PrimitiveOrdinal,
		TwoAlphabet:    twaRep,
		KingRao:        krgRep,
		DeolindaLyndon: dlnRep,
		SidiW:          sdwRep,
		AllPassed:      twaRep.GateTwoAlphabetSafe && krgRep.GateKingRaoSafe && dlnRep.GateDeolindaLyndonSafe && sdwRep.GateSidiWSafe,
	}, nil
}
