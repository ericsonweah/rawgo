package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/cheriyanflow"
	"github.com/ericsonweah/rawgo/primitives/coleduel"
	"github.com/ericsonweah/rawgo/primitives/crochemoreiliopoulos"
	"github.com/ericsonweah/rawgo/primitives/wynnrho"
)

// Wave84AssuranceConfig configures in-process MVC verification across Wave 84 (557..560 — 560th Milestone!).
type Wave84AssuranceConfig struct {
	ColeDuel             coleduel.ColeDuelSpec
	CheriyanFlow         cheriyanflow.CheriyanFlowSpec
	CrochemoreIliopoulos crochemoreiliopoulos.CrochemoreIliopoulosSpec
	WynnRho              wynnrho.WynnRhoSpec
}

// DefaultWave84AssuranceConfig returns canonical equilibrium presets for Wave 84 (557..560).
func DefaultWave84AssuranceConfig() Wave84AssuranceConfig {
	return Wave84AssuranceConfig{
		ColeDuel:             coleduel.PresetColeDuelSpec("clean_cole_harmonic_lsm", "mvc-coleduel-557"),
		CheriyanFlow:         cheriyanflow.PresetCheriyanFlowSpec("cheriyan_highest_label_optimal", "mvc-cheriyanflow-558"),
		CrochemoreIliopoulos: crochemoreiliopoulos.PresetCrochemoreIliopoulosSpec("clean_lyndon_cubic_free_traces", "mvc-crochemoreiliopoulos-559"),
		WynnRho:              wynnrho.PresetWynnRhoSpec("wynn_rho_milestone_560_equilibrium", "mvc-wynnrho-560th-milestone"),
	}
}

// Wave84AssuranceBundle composes all four Wave 84 standalone RawGo primitives (557..560,
// crossing the 560-Primitive Milestone with wynnrho!) through their supported public APIs.
type Wave84AssuranceBundle struct {
	HighestOrdinal       int                                                  `json:"highest_ordinal"`
	Includes560Milestone bool                                                 `json:"includes_560_milestone"`
	ColeDuel             *coleduel.ColeDuelReport                             `json:"cole_duel"`
	CheriyanFlow         *cheriyanflow.CheriyanFlowReport                     `json:"cheriyan_flow"`
	CrochemoreIliopoulos *crochemoreiliopoulos.CrochemoreIliopoulosReport     `json:"crochemore_iliopoulos"`
	WynnRho              *wynnrho.WynnRhoReport                               `json:"wynn_rho"`
	AllPassed            bool                                                 `json:"all_passed"`
}

// VerifyWave84Assurance executes all four Wave 84 mathematical certifiers in-process.
func VerifyWave84Assurance(cfg Wave84AssuranceConfig) (*Wave84AssuranceBundle, error) {
	cldRep, err := coleduel.CertifyColeDuel(cfg.ColeDuel)
	if err != nil {
		return nil, err
	}
	chfRep, err := cheriyanflow.CertifyCheriyanFlow(cfg.CheriyanFlow)
	if err != nil {
		return nil, err
	}
	cilRep, err := crochemoreiliopoulos.ScanCrochemoreIliopoulos(cfg.CrochemoreIliopoulos)
	if err != nil {
		return nil, err
	}
	wrhRep, err := wynnrho.SolveWynnRho(cfg.WynnRho)
	if err != nil {
		return nil, err
	}
	return &Wave84AssuranceBundle{
		HighestOrdinal:       wynnrho.PrimitiveOrdinal,
		Includes560Milestone: wrhRep.IsMilestone560 && wrhRep.PrimitiveOrdinal == 560,
		ColeDuel:             cldRep,
		CheriyanFlow:         chfRep,
		CrochemoreIliopoulos: cilRep,
		WynnRho:              wrhRep,
		AllPassed:            cldRep.GateColeDuelSafe && chfRep.GateCheriyanFlowSafe && cilRep.GateCrochemoreIliopoulosSafe && wrhRep.GateWynnRhoSafe,
	}, nil
}
