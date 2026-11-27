package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/apostolicobreslauer"
	"github.com/ericsonweah/rawgo/primitives/outofkilter"
	"github.com/ericsonweah/rawgo/primitives/overholtprocess"
	"github.com/ericsonweah/rawgo/primitives/wumanber"
)

// Wave95AssuranceConfig configures in-process MVC verification across Wave 95
// (601..604 — Starting the Seventh Hundred Standalone Primitives!).
type Wave95AssuranceConfig struct {
	WuManber            wumanber.WuManberSpec
	OutOfKilter         outofkilter.OutOfKilterSpec
	ApostolicoBreslauer apostolicobreslauer.ApostolicoBreslauerSpec
	OverholtProcess     overholtprocess.OverholtProcessSpec
}

// DefaultWave95AssuranceConfig returns canonical equilibrium presets for Wave 95 (601..604).
func DefaultWave95AssuranceConfig() Wave95AssuranceConfig {
	return Wave95AssuranceConfig{
		WuManber:            wumanber.PresetWuManberSpec("clean_wumanber_block_hash", "mvc-wumanber-601"),
		OutOfKilter:         outofkilter.PresetOutOfKilterSpec("out_of_kilter_primal_dual_optimal", "mvc-outofkilter-602"),
		ApostolicoBreslauer: apostolicobreslauer.PresetApostolicoBreslauerSpec("clean_apostolico_breslauer_square_free", "mvc-apostolicobreslauer-603"),
		OverholtProcess:     overholtprocess.PresetOverholtProcessSpec("overholt_v_equilibrium", "mvc-overholtprocess-604"),
	}
}

// Wave95AssuranceBundle composes all four Wave 95 standalone RawGo primitives (601..604)
// through their supported public APIs.
type Wave95AssuranceBundle struct {
	HighestOrdinal      int                                              `json:"highest_ordinal"`
	WuManber            *wumanber.WuManberReport                         `json:"wu_manber"`
	OutOfKilter         *outofkilter.OutOfKilterReport                   `json:"out_of_kilter"`
	ApostolicoBreslauer *apostolicobreslauer.ApostolicoBreslauerReport   `json:"apostolico_breslauer"`
	OverholtProcess     *overholtprocess.OverholtProcessReport           `json:"overholt_process"`
	AllPassed           bool                                             `json:"all_passed"`
}

// VerifyWave95Assurance executes all four Wave 95 mathematical certifiers in-process.
func VerifyWave95Assurance(cfg Wave95AssuranceConfig) (*Wave95AssuranceBundle, error) {
	wmRep, err := wumanber.CertifyWuManber(cfg.WuManber)
	if err != nil {
		return nil, err
	}
	ookRep, err := outofkilter.CertifyOutOfKilter(cfg.OutOfKilter)
	if err != nil {
		return nil, err
	}
	abRep, err := apostolicobreslauer.ScanApostolicoBreslauer(cfg.ApostolicoBreslauer)
	if err != nil {
		return nil, err
	}
	ovRep, err := overholtprocess.SolveOverholtProcess(cfg.OverholtProcess)
	if err != nil {
		return nil, err
	}
	return &Wave95AssuranceBundle{
		HighestOrdinal:      overholtprocess.PrimitiveOrdinal,
		WuManber:            wmRep,
		OutOfKilter:         ookRep,
		ApostolicoBreslauer: abRep,
		OverholtProcess:     ovRep,
		AllPassed:           wmRep.GateWuManberSafe && ookRep.GateOutOfKilterSafe && abRep.GateApostolicoBreslauerSafe && ovRep.GateOverholtProcessSafe,
	}, nil
}
