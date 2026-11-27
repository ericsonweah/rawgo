package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/ahujaorlinradix"
	"github.com/ericsonweah/rawgo/primitives/bannaitandem"
	"github.com/ericsonweah/rawgo/primitives/crochemorelecroq"
	"github.com/ericsonweah/rawgo/primitives/levinweniger"
)

// Wave91AssuranceConfig configures in-process MVC verification across Wave 91 (585..588).
type Wave91AssuranceConfig struct {
	CrochemoreLecroq crochemorelecroq.CrochemoreLecroqSpec
	AhujaOrlinRadix  ahujaorlinradix.AhujaOrlinRadixSpec
	BannaiTandem     bannaitandem.BannaiTandemSpec
	LevinWeniger     levinweniger.LevinWenigerSpec
}

// DefaultWave91AssuranceConfig returns canonical equilibrium presets for Wave 91 (585..588).
func DefaultWave91AssuranceConfig() Wave91AssuranceConfig {
	return Wave91AssuranceConfig{
		CrochemoreLecroq: crochemorelecroq.PresetCrochemoreLecroqSpec("clean_crochemore_lecroq_critical_lsm", "mvc-crochemorelecroq-585"),
		AhujaOrlinRadix:  ahujaorlinradix.PresetAhujaOrlinRadixSpec("ahuja_orlin_radix_excess_optimal", "mvc-ahujaorlinradix-586"),
		BannaiTandem:     bannaitandem.PresetBannaiTandemSpec("clean_bannai_tandem_mus_traces", "mvc-bannaitandem-587"),
		LevinWeniger:     levinweniger.PresetLevinWenigerSpec("levin_weniger_delta_equilibrium", "mvc-levinweniger-588"),
	}
}

// Wave91AssuranceBundle composes all four Wave 91 standalone RawGo primitives (585..588)
// through their supported public APIs.
type Wave91AssuranceBundle struct {
	HighestOrdinal   int                                        `json:"highest_ordinal"`
	CrochemoreLecroq *crochemorelecroq.CrochemoreLecroqReport   `json:"crochemore_lecroq"`
	AhujaOrlinRadix  *ahujaorlinradix.AhujaOrlinRadixReport     `json:"ahuja_orlin_radix"`
	BannaiTandem     *bannaitandem.BannaiTandemReport           `json:"bannai_tandem"`
	LevinWeniger     *levinweniger.LevinWenigerReport           `json:"levin_weniger"`
	AllPassed        bool                                       `json:"all_passed"`
}

// VerifyWave91Assurance executes all four Wave 91 mathematical certifiers in-process.
func VerifyWave91Assurance(cfg Wave91AssuranceConfig) (*Wave91AssuranceBundle, error) {
	clRep, err := crochemorelecroq.CertifyCrochemoreLecroq(cfg.CrochemoreLecroq)
	if err != nil {
		return nil, err
	}
	aoRep, err := ahujaorlinradix.CertifyAhujaOrlinRadix(cfg.AhujaOrlinRadix)
	if err != nil {
		return nil, err
	}
	btRep, err := bannaitandem.ScanBannaiTandem(cfg.BannaiTandem)
	if err != nil {
		return nil, err
	}
	lwRep, err := levinweniger.SolveLevinWeniger(cfg.LevinWeniger)
	if err != nil {
		return nil, err
	}
	return &Wave91AssuranceBundle{
		HighestOrdinal:   levinweniger.PrimitiveOrdinal,
		CrochemoreLecroq: clRep,
		AhujaOrlinRadix:  aoRep,
		BannaiTandem:     btRep,
		LevinWeniger:     lwRep,
		AllPassed:        clRep.GateCrochemoreLecroqSafe && aoRep.GateAhujaOrlinRadixSafe && btRep.GateBannaiTandemSafe && lwRep.GateLevinWenigerSafe,
	}, nil
}
