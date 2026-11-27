package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/duval"
	"github.com/ericsonweah/rawgo/primitives/fejer"
	"github.com/ericsonweah/rawgo/primitives/nagamochi"
	"github.com/ericsonweah/rawgo/primitives/turbobm"
)

// Wave68AssuranceBundle composes all four Wave 68 standalone RawGo primitives (492..495) through public APIs.
type Wave68AssuranceBundle struct {
	TurboBM   *turbobm.TurboBMReport     `json:"turbobm"`
	Nagamochi *nagamochi.NagamochiReport `json:"nagamochi"`
	Duval     *duval.DuvalReport         `json:"duval"`
	Fejer     *fejer.FejerReport         `json:"fejer"`
	AllPassed bool                       `json:"all_passed"`
}

// VerifyWave68Assurance executes all four Wave 68 mathematical certifiers in-process.
func VerifyWave68Assurance(
	tbmSpec turbobm.TurboBMSpec,
	nagSpec nagamochi.NagamochiSpec,
	duvSpec duval.DuvalSpec,
	fejSpec fejer.FejerSpec,
) (*Wave68AssuranceBundle, error) {
	tbmRep, err := turbobm.CertifyTurboBM(tbmSpec)
	if err != nil {
		return nil, err
	}
	nagRep, err := nagamochi.CertifyNagamochi(nagSpec)
	if err != nil {
		return nil, err
	}
	duvRep, err := duval.ScanDuval(duvSpec)
	if err != nil {
		return nil, err
	}
	fejRep, err := fejer.SolveFejer(fejSpec)
	if err != nil {
		return nil, err
	}
	return &Wave68AssuranceBundle{
		TurboBM:   tbmRep,
		Nagamochi: nagRep,
		Duval:     duvRep,
		Fejer:     fejRep,
		AllPassed: tbmRep.GateTurboBMSafe && nagRep.GateNagamochiSafe && duvRep.GateDuvalSafe && fejRep.GateFejerSafe,
	}, nil
}
