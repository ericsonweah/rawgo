package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/bulirschstoer"
	"github.com/ericsonweah/rawgo/primitives/matula"
	"github.com/ericsonweah/rawgo/primitives/reversecolussi"
	"github.com/ericsonweah/rawgo/primitives/shiloachvishkin"
)

// Wave74AssuranceBundle composes all four Wave 74 standalone RawGo primitives (517..520)
// through their public APIs.
type Wave74AssuranceBundle struct {
	HighestOrdinal  int                                      `json:"highest_ordinal"`
	ReverseColussi  *reversecolussi.ReverseColussiReport     `json:"reverse_colussi"`
	Matula          *matula.MatulaReport                     `json:"matula"`
	ShiloachVishkin *shiloachvishkin.ShiloachVishkinReport   `json:"shiloach_vishkin"`
	BulirschStoer   *bulirschstoer.BulirschStoerReport       `json:"bulirsch_stoer"`
	AllPassed       bool                                     `json:"all_passed"`
}

// VerifyWave74Assurance executes all four Wave 74 mathematical certifiers in-process.
func VerifyWave74Assurance(
	rcSpec reversecolussi.ReverseColussiSpec,
	matSpec matula.MatulaSpec,
	svSpec shiloachvishkin.ShiloachVishkinSpec,
	bsSpec bulirschstoer.BulirschStoerSpec,
) (*Wave74AssuranceBundle, error) {
	rcRep, err := reversecolussi.CertifyReverseColussi(rcSpec)
	if err != nil {
		return nil, err
	}
	matRep, err := matula.CertifyMatula(matSpec)
	if err != nil {
		return nil, err
	}
	svRep, err := shiloachvishkin.ScanShiloachVishkin(svSpec)
	if err != nil {
		return nil, err
	}
	bsRep, err := bulirschstoer.SolveBulirschStoer(bsSpec)
	if err != nil {
		return nil, err
	}
	return &Wave74AssuranceBundle{
		HighestOrdinal:  bulirschstoer.PrimitiveOrdinal,
		ReverseColussi:  rcRep,
		Matula:          matRep,
		ShiloachVishkin: svRep,
		BulirschStoer:   bsRep,
		AllPassed:       rcRep.GateReverseColussiSafe && matRep.GateMatulaSafe && svRep.GateShiloachVishkinSafe && bsRep.GateBulirschStoerSafe,
	}, nil
}
