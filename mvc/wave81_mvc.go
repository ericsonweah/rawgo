package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/bannaistirling"
	"github.com/ericsonweah/rawgo/primitives/crochemorerytter"
	"github.com/ericsonweah/rawgo/primitives/levinutransform"
	"github.com/ericsonweah/rawgo/primitives/preflowpush"
)

// Wave81AssuranceBundle composes all four Wave 81 standalone RawGo primitives (545..548)
// through their supported public APIs.
type Wave81AssuranceBundle struct {
	HighestOrdinal   int                                          `json:"highest_ordinal"`
	CrochemoreRytter *crochemorerytter.CrochemoreRytterReport     `json:"crochemore_rytter"`
	PreflowPush      *preflowpush.PreflowPushReport               `json:"preflow_push"`
	BannaiStirling   *bannaistirling.BannaiStirlingReport         `json:"bannai_stirling"`
	LevinUTransform  *levinutransform.LevinUTransformReport       `json:"levin_u_transform"`
	AllPassed        bool                                         `json:"all_passed"`
}

// VerifyWave81Assurance executes all four Wave 81 mathematical certifiers in-process.
func VerifyWave81Assurance(
	crySpec crochemorerytter.CrochemoreRytterSpec,
	pfpSpec preflowpush.PreflowPushSpec,
	bstSpec bannaistirling.BannaiStirlingSpec,
	lvuSpec levinutransform.LevinUTransformSpec,
) (*Wave81AssuranceBundle, error) {
	cryRep, err := crochemorerytter.CertifyCrochemoreRytter(crySpec)
	if err != nil {
		return nil, err
	}
	pfpRep, err := preflowpush.CertifyPreflowPush(pfpSpec)
	if err != nil {
		return nil, err
	}
	bstRep, err := bannaistirling.ScanBannaiStirling(bstSpec)
	if err != nil {
		return nil, err
	}
	lvuRep, err := levinutransform.SolveLevinUTransform(lvuSpec)
	if err != nil {
		return nil, err
	}
	return &Wave81AssuranceBundle{
		HighestOrdinal:   levinutransform.PrimitiveOrdinal,
		CrochemoreRytter: cryRep,
		PreflowPush:      pfpRep,
		BannaiStirling:   bstRep,
		LevinUTransform:  lvuRep,
		AllPassed:        cryRep.GateCrochemoreRytterSafe && pfpRep.GatePreflowPushSafe && bstRep.GateBannaiStirlingSafe && lvuRep.GateLevinUTransformSafe,
	}, nil
}
