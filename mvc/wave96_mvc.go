package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/commentzwalter"
	"github.com/ericsonweah/rawgo/primitives/crochemoreroutine"
	"github.com/ericsonweah/rawgo/primitives/kleincyclecanceling"
	"github.com/ericsonweah/rawgo/primitives/levinvtrans"
)

// Wave96AssuranceConfig configures in-process MVC verification across Wave 96
// (605..608 Standalone Primitives & SQLite Schema v100 Milestone!).
type Wave96AssuranceConfig struct {
	CommentzWalter      commentzwalter.CommentzWalterSpec
	KleinCycleCanceling kleincyclecanceling.KleinCycleCancelingSpec
	CrochemoreRoutine   crochemoreroutine.CrochemoreRoutineSpec
	LevinVTrans         levinvtrans.LevinVSpec
}

// DefaultWave96AssuranceConfig returns canonical equilibrium presets for Wave 96 (605..608).
func DefaultWave96AssuranceConfig() Wave96AssuranceConfig {
	return Wave96AssuranceConfig{
		CommentzWalter:      commentzwalter.PresetCommentzWalterSpec("clean_commentzwalter_reversed_trie", "mvc-commentzwalter-605"),
		KleinCycleCanceling: kleincyclecanceling.PresetKleinCycleCancelingSpec("clean_klein_primal_optimal", "mvc-klein-606"),
		CrochemoreRoutine:   crochemoreroutine.PresetCrochemoreRoutineSpec("clean_crochemore_square_free", "mvc-crochemore-607"),
		LevinVTrans:         levinvtrans.PresetLevinVSpec("levin_v_equilibrium", "mvc-levinv-608"),
	}
}

// Wave96AssuranceBundle composes all four Wave 96 standalone RawGo primitives (605..608)
// through their supported public APIs.
type Wave96AssuranceBundle struct {
	HighestOrdinal      int                                                `json:"highest_ordinal"`
	SchemaV100Milestone bool                                               `json:"schema_v100_milestone"`
	CommentzWalter      *commentzwalter.CommentzWalterReport               `json:"commentz_walter"`
	KleinCycleCanceling *kleincyclecanceling.KleinCycleCancelingReport     `json:"klein_cycle_canceling"`
	CrochemoreRoutine   *crochemoreroutine.CrochemoreRoutineReport         `json:"crochemore_routine"`
	LevinVTrans         *levinvtrans.LevinVReport                          `json:"levin_v_trans"`
	AllPassed           bool                                               `json:"all_passed"`
}

// VerifyWave96Assurance executes all four Wave 96 mathematical certifiers in-process.
func VerifyWave96Assurance(cfg Wave96AssuranceConfig) (*Wave96AssuranceBundle, error) {
	cwRep, err := commentzwalter.CertifyCommentzWalter(cfg.CommentzWalter)
	if err != nil {
		return nil, err
	}
	kcRep, err := kleincyclecanceling.CertifyKleinCycleCanceling(cfg.KleinCycleCanceling)
	if err != nil {
		return nil, err
	}
	crRep, err := crochemoreroutine.ScanCrochemoreRoutine(cfg.CrochemoreRoutine)
	if err != nil {
		return nil, err
	}
	lvRep, err := levinvtrans.SolveLevinV(cfg.LevinVTrans)
	if err != nil {
		return nil, err
	}
	return &Wave96AssuranceBundle{
		HighestOrdinal:      levinvtrans.PrimitiveOrdinal,
		SchemaV100Milestone: lvRep.SchemaV100Milestone,
		CommentzWalter:      cwRep,
		KleinCycleCanceling: kcRep,
		CrochemoreRoutine:   crRep,
		LevinVTrans:         lvRep,
		AllPassed:           cwRep.GateCommentzWalterSafe && kcRep.GateKleinCycleSafe && crRep.GateCrochemoreRoutineSafe && lvRep.GateLevinVSafe,
	}, nil
}
