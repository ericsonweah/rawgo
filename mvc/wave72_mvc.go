package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/aaa"
	"github.com/ericsonweah/rawgo/primitives/bannai"
	"github.com/ericsonweah/rawgo/primitives/goldbergtarjan"
	"github.com/ericsonweah/rawgo/primitives/zhutakaoka"
)

// Wave72AssuranceBundle composes all four Wave 72 standalone RawGo primitives (509..512)
// through their public APIs.
type Wave72AssuranceBundle struct {
	HighestOrdinal int                                  `json:"highest_ordinal"`
	ZhuTakaoka     *zhutakaoka.ZhuTakaokaReport         `json:"zhutakaoka"`
	GoldbergTarjan *goldbergtarjan.GoldbergTarjanReport `json:"goldbergtarjan"`
	Bannai         *bannai.BannaiReport                 `json:"bannai"`
	AAA            *aaa.AAAReport                       `json:"aaa"`
	AllPassed      bool                                 `json:"all_passed"`
}

// VerifyWave72Assurance executes all four Wave 72 mathematical certifiers in-process.
func VerifyWave72Assurance(
	ztSpec zhutakaoka.ZhuTakaokaSpec,
	gtSpec goldbergtarjan.GoldbergTarjanSpec,
	bnSpec bannai.BannaiSpec,
	aaaSpec aaa.AAASpec,
) (*Wave72AssuranceBundle, error) {
	ztRep, err := zhutakaoka.CertifyZhuTakaoka(ztSpec)
	if err != nil {
		return nil, err
	}
	gtRep, err := goldbergtarjan.CertifyGoldbergTarjan(gtSpec)
	if err != nil {
		return nil, err
	}
	bnRep, err := bannai.ScanBannai(bnSpec)
	if err != nil {
		return nil, err
	}
	aaaRep, err := aaa.SolveAAA(aaaSpec)
	if err != nil {
		return nil, err
	}
	return &Wave72AssuranceBundle{
		HighestOrdinal: aaa.PrimitiveOrdinal,
		ZhuTakaoka:     ztRep,
		GoldbergTarjan: gtRep,
		Bannai:         bnRep,
		AAA:            aaaRep,
		AllPassed:      ztRep.GateZhuTakaokaSafe && gtRep.GateGoldbergTarjanSafe && bnRep.GateBannaiSafe && aaaRep.GateAAASafe,
	}, nil
}
