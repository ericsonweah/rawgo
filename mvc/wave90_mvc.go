package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/fraenkelsquares"
	"github.com/ericsonweah/rawgo/primitives/orlinscaling"
	"github.com/ericsonweah/rawgo/primitives/simonautomaton"
	"github.com/ericsonweah/rawgo/primitives/stoerneville"
)

// Wave90AssuranceConfig configures in-process MVC verification across Wave 90 (581..584).
type Wave90AssuranceConfig struct {
	SimonAutomaton  simonautomaton.SimonAutomatonSpec
	OrlinScaling    orlinscaling.OrlinScalingSpec
	FraenkelSquares fraenkelsquares.FraenkelSquaresSpec
	StoerNeville    stoerneville.StoerNevilleSpec
}

// DefaultWave90AssuranceConfig returns canonical equilibrium presets for Wave 90 (581..584).
func DefaultWave90AssuranceConfig() Wave90AssuranceConfig {
	return Wave90AssuranceConfig{
		SimonAutomaton:  simonautomaton.PresetSimonAutomatonSpec("clean_simon_hancart_sparse_lsm", "mvc-simonautomaton-581"),
		OrlinScaling:    orlinscaling.PresetOrlinScalingSpec("orlin_abundant_arc_scaling_optimal", "mvc-orlinscaling-582"),
		FraenkelSquares: fraenkelsquares.PresetFraenkelSquaresSpec("clean_fraenkel_square_free_traces", "mvc-fraenkelsquares-583"),
		StoerNeville:    stoerneville.PresetStoerNevilleSpec("stoer_neville_quadrature_equilibrium", "mvc-stoerneville-584"),
	}
}

// Wave90AssuranceBundle composes all four Wave 90 standalone RawGo primitives (581..584)
// through their supported public APIs.
type Wave90AssuranceBundle struct {
	HighestOrdinal  int                                      `json:"highest_ordinal"`
	SimonAutomaton  *simonautomaton.SimonAutomatonReport     `json:"simon_automaton"`
	OrlinScaling    *orlinscaling.OrlinScalingReport         `json:"orlin_scaling"`
	FraenkelSquares *fraenkelsquares.FraenkelSquaresReport   `json:"fraenkel_squares"`
	StoerNeville    *stoerneville.StoerNevilleReport         `json:"stoer_neville"`
	AllPassed       bool                                     `json:"all_passed"`
}

// VerifyWave90Assurance executes all four Wave 90 mathematical certifiers in-process.
func VerifyWave90Assurance(cfg Wave90AssuranceConfig) (*Wave90AssuranceBundle, error) {
	simRep, err := simonautomaton.CertifySimonAutomaton(cfg.SimonAutomaton)
	if err != nil {
		return nil, err
	}
	orlRep, err := orlinscaling.CertifyOrlinScaling(cfg.OrlinScaling)
	if err != nil {
		return nil, err
	}
	frkRep, err := fraenkelsquares.ScanFraenkelSquares(cfg.FraenkelSquares)
	if err != nil {
		return nil, err
	}
	stnRep, err := stoerneville.SolveStoerNeville(cfg.StoerNeville)
	if err != nil {
		return nil, err
	}
	return &Wave90AssuranceBundle{
		HighestOrdinal:  stoerneville.PrimitiveOrdinal,
		SimonAutomaton:  simRep,
		OrlinScaling:    orlRep,
		FraenkelSquares: frkRep,
		StoerNeville:    stnRep,
		AllPassed:       simRep.GateSimonAutomatonSafe && orlRep.GateOrlinScalingSafe && frkRep.GateFraenkelSquaresSafe && stnRep.GateStoerNevilleSafe,
	}, nil
}
