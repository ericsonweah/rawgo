package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/fraenkelsimpson"
	"github.com/ericsonweah/rawgo/primitives/homeierjtrans"
	"github.com/ericsonweah/rawgo/primitives/myersbitvector"
	"github.com/ericsonweah/rawgo/primitives/weintraubcyclecanceling"
)

// Wave98AssuranceConfig configures in-process MVC verification across Wave 98
// (613..616 Standalone Primitives & SQLite Schema v102).
type Wave98AssuranceConfig struct {
	MyersBitVector          myersbitvector.MyersBitVectorSpec
	WeintraubCycleCanceling weintraubcyclecanceling.WeintraubCycleSpec
	FraenkelSimpson         fraenkelsimpson.FraenkelSimpsonSpec
	HomeierJTrans           homeierjtrans.HomeierJSpec
}

// DefaultWave98AssuranceConfig returns canonical equilibrium presets for Wave 98 (613..616).
func DefaultWave98AssuranceConfig() Wave98AssuranceConfig {
	return Wave98AssuranceConfig{
		MyersBitVector:          myersbitvector.PresetMyersBitVectorSpec("clean_myers_levenshtein_bitvector", "mvc-myers-613"),
		WeintraubCycleCanceling: weintraubcyclecanceling.PresetWeintraubCycleSpec("clean_weintraub_assignment_optimal", "mvc-weintraub-614"),
		FraenkelSimpson:         fraenkelsimpson.PresetFraenkelSimpsonSpec("clean_fraenkelsimpson_square_free", "mvc-fraenkelsimpson-615"),
		HomeierJTrans:           homeierjtrans.PresetHomeierJSpec("homeier_j_schema_v102_equilibrium", "mvc-homeierj-616"),
	}
}

// Wave98AssuranceBundle composes all four Wave 98 standalone RawGo primitives (613..616)
// through their supported public APIs.
type Wave98AssuranceBundle struct {
	HighestOrdinal          int                                            `json:"highest_ordinal"`
	SchemaV102Ready         bool                                           `json:"schema_v102_ready"`
	MyersBitVector          *myersbitvector.MyersBitVectorReport           `json:"myers_bit_vector"`
	WeintraubCycleCanceling *weintraubcyclecanceling.WeintraubCycleReport  `json:"weintraub_cycle_canceling"`
	FraenkelSimpson         *fraenkelsimpson.FraenkelSimpsonReport         `json:"fraenkel_simpson"`
	HomeierJTrans           *homeierjtrans.HomeierJReport                  `json:"homeier_j_trans"`
	AllPassed               bool                                           `json:"all_passed"`
}

// VerifyWave98Assurance executes all four Wave 98 mathematical certifiers in-process.
func VerifyWave98Assurance(cfg Wave98AssuranceConfig) (*Wave98AssuranceBundle, error) {
	mbRep, err := myersbitvector.CertifyMyersBitVector(cfg.MyersBitVector)
	if err != nil {
		return nil, err
	}
	wcRep, err := weintraubcyclecanceling.CertifyWeintraubCycle(cfg.WeintraubCycleCanceling)
	if err != nil {
		return nil, err
	}
	fsRep, err := fraenkelsimpson.ScanFraenkelSimpson(cfg.FraenkelSimpson)
	if err != nil {
		return nil, err
	}
	hjRep, err := homeierjtrans.SolveHomeierJ(cfg.HomeierJTrans)
	if err != nil {
		return nil, err
	}
	return &Wave98AssuranceBundle{
		HighestOrdinal:          homeierjtrans.PrimitiveOrdinal,
		SchemaV102Ready:         hjRep.SchemaV102Ready,
		MyersBitVector:          mbRep,
		WeintraubCycleCanceling: wcRep,
		FraenkelSimpson:         fsRep,
		HomeierJTrans:           hjRep,
		AllPassed:               mbRep.GateMyersSafe && wcRep.GateWeintraubSafe && fsRep.GateFraenkelSimpsonSafe && hjRep.GateHomeierJSafe,
	}, nil
}
