package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/badkobehruns"
	"github.com/ericsonweah/rawgo/primitives/gabowscaling"
	"github.com/ericsonweah/rawgo/primitives/galilpark"
	"github.com/ericsonweah/rawgo/primitives/sididtrans"
)

// Wave86AssuranceConfig configures in-process MVC verification across Wave 86 (565..568).
type Wave86AssuranceConfig struct {
	GalilPark    galilpark.GalilParkSpec
	GabowScaling gabowscaling.GabowScalingSpec
	BadkobehRuns badkobehruns.BadkobehRunsSpec
	SidiDTrans   sididtrans.SidiDTransSpec
}

// DefaultWave86AssuranceConfig returns canonical equilibrium presets for Wave 86 (565..568).
func DefaultWave86AssuranceConfig() Wave86AssuranceConfig {
	return Wave86AssuranceConfig{
		GalilPark:    galilpark.PresetGalilParkSpec("clean_galilpark_witnessfree_bpf", "mvc-galilpark-565"),
		GabowScaling: gabowscaling.PresetGabowScalingSpec("gabow_bit_scaling_optimal", "mvc-gabowscaling-566"),
		BadkobehRuns: badkobehruns.PresetBadkobehRunsSpec("clean_badkobeh_minsquare_traces", "mvc-badkobehruns-567"),
		SidiDTrans:   sididtrans.PresetSidiDTransSpec("sidi_dm_oscillatory_equilibrium", "mvc-sididtrans-568"),
	}
}

// Wave86AssuranceBundle composes all four Wave 86 standalone RawGo primitives (565..568)
// through their supported public APIs.
type Wave86AssuranceBundle struct {
	HighestOrdinal int                              `json:"highest_ordinal"`
	GalilPark      *galilpark.GalilParkReport       `json:"galil_park"`
	GabowScaling   *gabowscaling.GabowScalingReport `json:"gabow_scaling"`
	BadkobehRuns   *badkobehruns.BadkobehRunsReport `json:"badkobeh_runs"`
	SidiDTrans     *sididtrans.SidiDTransReport     `json:"sidi_dtrans"`
	AllPassed      bool                             `json:"all_passed"`
}

// VerifyWave86Assurance executes all four Wave 86 mathematical certifiers in-process.
func VerifyWave86Assurance(cfg Wave86AssuranceConfig) (*Wave86AssuranceBundle, error) {
	glpRep, err := galilpark.CertifyGalilPark(cfg.GalilPark)
	if err != nil {
		return nil, err
	}
	gbwRep, err := gabowscaling.CertifyGabowScaling(cfg.GabowScaling)
	if err != nil {
		return nil, err
	}
	bdkRep, err := badkobehruns.ScanBadkobehRuns(cfg.BadkobehRuns)
	if err != nil {
		return nil, err
	}
	sddRep, err := sididtrans.SolveSidiDTrans(cfg.SidiDTrans)
	if err != nil {
		return nil, err
	}
	return &Wave86AssuranceBundle{
		HighestOrdinal: sididtrans.PrimitiveOrdinal,
		GalilPark:      glpRep,
		GabowScaling:   gbwRep,
		BadkobehRuns:   bdkRep,
		SidiDTrans:     sddRep,
		AllPassed:      glpRep.GateGalilParkSafe && gbwRep.GateGabowScalingSafe && bdkRep.GateBadkobehRunsSafe && sddRep.GateSidiDTransSafe,
	}, nil
}
