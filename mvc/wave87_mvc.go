package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/brezinskithiele"
	"github.com/ericsonweah/rawgo/primitives/crochemoregalil"
	"github.com/ericsonweah/rawgo/primitives/iliopoulosruns"
	"github.com/ericsonweah/rawgo/primitives/sleatortarjanflow"
)

// Wave87AssuranceConfig configures in-process MVC verification across Wave 87 (569..572 — Crossing 570!).
type Wave87AssuranceConfig struct {
	CrochemoreGalil   crochemoregalil.CrochemoreGalilSpec
	SleatorTarjanFlow sleatortarjanflow.SleatorTarjanFlowSpec
	IliopoulosRuns    iliopoulosruns.IliopoulosRunsSpec
	BrezinskiThiele   brezinskithiele.BrezinskiThieleSpec
}

// DefaultWave87AssuranceConfig returns canonical equilibrium presets for Wave 87 (569..572).
func DefaultWave87AssuranceConfig() Wave87AssuranceConfig {
	return Wave87AssuranceConfig{
		CrochemoreGalil:   crochemoregalil.PresetCrochemoreGalilSpec("clean_crochemoregalil_sixrussian_lsm", "mvc-crochemoregalil-569"),
		SleatorTarjanFlow: sleatortarjanflow.PresetSleatorTarjanFlowSpec("sleator_tarjan_dynamic_tree_optimal", "mvc-sleatortarjanflow-570"),
		IliopoulosRuns:    iliopoulosruns.PresetIliopoulosRunsSpec("clean_iliopoulos_threesquares_traces", "mvc-iliopoulosruns-571"),
		BrezinskiThiele:   brezinskithiele.PresetBrezinskiThieleSpec("brezinski_thiele_rational_equilibrium", "mvc-brezinskithiele-572"),
	}
}

// Wave87AssuranceBundle composes all four Wave 87 standalone RawGo primitives (569..572 — 570th Milestone!)
// through their supported public APIs.
type Wave87AssuranceBundle struct {
	HighestOrdinal    int                                        `json:"highest_ordinal"`
	CrochemoreGalil   *crochemoregalil.CrochemoreGalilReport     `json:"crochemore_galil"`
	SleatorTarjanFlow *sleatortarjanflow.SleatorTarjanFlowReport `json:"sleator_tarjan_flow"`
	IliopoulosRuns    *iliopoulosruns.IliopoulosRunsReport       `json:"iliopoulos_runs"`
	BrezinskiThiele   *brezinskithiele.BrezinskiThieleReport     `json:"brezinski_thiele"`
	AllPassed         bool                                       `json:"all_passed"`
}

// VerifyWave87Assurance executes all four Wave 87 mathematical certifiers in-process.
func VerifyWave87Assurance(cfg Wave87AssuranceConfig) (*Wave87AssuranceBundle, error) {
	cglRep, err := crochemoregalil.CertifyCrochemoreGalil(cfg.CrochemoreGalil)
	if err != nil {
		return nil, err
	}
	stfRep, err := sleatortarjanflow.CertifySleatorTarjanFlow(cfg.SleatorTarjanFlow)
	if err != nil {
		return nil, err
	}
	ilrRep, err := iliopoulosruns.ScanIliopoulosRuns(cfg.IliopoulosRuns)
	if err != nil {
		return nil, err
	}
	bztRep, err := brezinskithiele.SolveBrezinskiThiele(cfg.BrezinskiThiele)
	if err != nil {
		return nil, err
	}
	return &Wave87AssuranceBundle{
		HighestOrdinal:    brezinskithiele.PrimitiveOrdinal,
		CrochemoreGalil:   cglRep,
		SleatorTarjanFlow: stfRep,
		IliopoulosRuns:    ilrRep,
		BrezinskiThiele:   bztRep,
		AllPassed:         cglRep.GateCrochemoreGalilSafe && stfRep.GateSleatorTarjanSafe && ilrRep.GateIliopoulosRunsSafe && bztRep.GateBrezinskiThieleSafe,
	}, nil
}
