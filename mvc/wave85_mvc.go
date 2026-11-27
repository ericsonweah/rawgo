package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/ahujaorlinflow"
	"github.com/ericsonweah/rawgo/primitives/bannaikubica"
	"github.com/ericsonweah/rawgo/primitives/breslauerduel"
	"github.com/ericsonweah/rawgo/primitives/levinutrans"
)

// Wave85AssuranceConfig configures in-process MVC verification across Wave 85 (561..564).
type Wave85AssuranceConfig struct {
	BreslauerDuel  breslauerduel.BreslauerDuelSpec
	AhujaOrlinFlow ahujaorlinflow.AhujaOrlinFlowSpec
	BannaiKubica   bannaikubica.BannaiKubicaSpec
	LevinUTrans    levinutrans.LevinUTransSpec
}

// DefaultWave85AssuranceConfig returns canonical equilibrium presets for Wave 85 (561..564).
func DefaultWave85AssuranceConfig() Wave85AssuranceConfig {
	return Wave85AssuranceConfig{
		BreslauerDuel:  breslauerduel.PresetBreslauerDuelSpec("clean_breslauer_colussi_lsm", "mvc-breslauerduel-561"),
		AhujaOrlinFlow: ahujaorlinflow.PresetAhujaOrlinFlowSpec("ahuja_orlin_excess_scaling_optimal", "mvc-ahujaorlinflow-562"),
		BannaiKubica:   bannaikubica.PresetBannaiKubicaSpec("clean_lyndon_tree_runs_traces", "mvc-bannaikubica-563"),
		LevinUTrans:    levinutrans.PresetLevinUTransSpec("levin_tuv_horizon_equilibrium", "mvc-levinutrans-564"),
	}
}

// Wave85AssuranceBundle composes all four Wave 85 standalone RawGo primitives (561..564)
// through their supported public APIs.
type Wave85AssuranceBundle struct {
	HighestOrdinal int                                  `json:"highest_ordinal"`
	BreslauerDuel  *breslauerduel.BreslauerDuelReport   `json:"breslauer_duel"`
	AhujaOrlinFlow *ahujaorlinflow.AhujaOrlinFlowReport `json:"ahuja_orlin_flow"`
	BannaiKubica   *bannaikubica.BannaiKubicaReport     `json:"bannaikubica"`
	LevinUTrans    *levinutrans.LevinUTransReport       `json:"levinutrans"`
	AllPassed      bool                                 `json:"all_passed"`
}

// VerifyWave85Assurance executes all four Wave 85 mathematical certifiers in-process.
func VerifyWave85Assurance(cfg Wave85AssuranceConfig) (*Wave85AssuranceBundle, error) {
	brdRep, err := breslauerduel.CertifyBreslauerDuel(cfg.BreslauerDuel)
	if err != nil {
		return nil, err
	}
	aofRep, err := ahujaorlinflow.CertifyAhujaOrlinFlow(cfg.AhujaOrlinFlow)
	if err != nil {
		return nil, err
	}
	bnkRep, err := bannaikubica.ScanBannaiKubica(cfg.BannaiKubica)
	if err != nil {
		return nil, err
	}
	lvtRep, err := levinutrans.SolveLevinUTrans(cfg.LevinUTrans)
	if err != nil {
		return nil, err
	}
	return &Wave85AssuranceBundle{
		HighestOrdinal: levinutrans.PrimitiveOrdinal,
		BreslauerDuel:  brdRep,
		AhujaOrlinFlow: aofRep,
		BannaiKubica:   bnkRep,
		LevinUTrans:    lvtRep,
		AllPassed:      brdRep.GateBreslauerDuelSafe && aofRep.GateAhujaOrlinFlowSafe && bnkRep.GateBannaiKubicaSafe && lvtRep.GateLevinUTransSafe,
	}, nil
}
