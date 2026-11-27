package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/brezinskilevin"
	"github.com/ericsonweah/rawgo/primitives/colussihancart"
	"github.com/ericsonweah/rawgo/primitives/goldbergtarjanradix"
	"github.com/ericsonweah/rawgo/primitives/mainlorentzsquares"
)

// Wave92AssuranceConfig configures in-process MVC verification across Wave 92 (589..592 — Crossing 590!).
type Wave92AssuranceConfig struct {
	ColussiHancart      colussihancart.ColussiHancartSpec
	GoldbergTarjanRadix goldbergtarjanradix.GoldbergTarjanRadixSpec
	MainLorentzSquares  mainlorentzsquares.MainLorentzSquaresSpec
	BrezinskiLevin      brezinskilevin.BrezinskiLevinSpec
}

// DefaultWave92AssuranceConfig returns canonical equilibrium presets for Wave 92 (589..592 — Crossing 590!).
func DefaultWave92AssuranceConfig() Wave92AssuranceConfig {
	return Wave92AssuranceConfig{
		ColussiHancart:      colussihancart.PresetColussiHancartSpec("clean_colussi_hancart_partition_lsm", "mvc-colussihancart-589"),
		GoldbergTarjanRadix: goldbergtarjanradix.PresetGoldbergTarjanRadixSpec("goldberg_tarjan_radix_590th_optimal", "mvc-goldbergtarjanradix-590"),
		MainLorentzSquares:  mainlorentzsquares.PresetMainLorentzSquaresSpec("clean_main_lorentz_square_free_traces", "mvc-mainlorentzsquares-591"),
		BrezinskiLevin:      brezinskilevin.PresetBrezinskiLevinSpec("brezinski_e_algorithm_equilibrium", "mvc-brezinskilevin-592"),
	}
}

// Wave92AssuranceBundle composes all four Wave 92 standalone RawGo primitives (589..592 — Crossing 590!)
// through their supported public APIs.
type Wave92AssuranceBundle struct {
	HighestOrdinal      int                                              `json:"highest_ordinal"`
	Milestone590Reached bool                                             `json:"milestone_590_reached"`
	ColussiHancart      *colussihancart.ColussiHancartReport             `json:"colussi_hancart"`
	GoldbergTarjanRadix *goldbergtarjanradix.GoldbergTarjanRadixReport   `json:"goldberg_tarjan_radix"`
	MainLorentzSquares  *mainlorentzsquares.MainLorentzSquaresReport     `json:"main_lorentz_squares"`
	BrezinskiLevin      *brezinskilevin.BrezinskiLevinReport             `json:"brezinski_levin"`
	AllPassed           bool                                             `json:"all_passed"`
}

// VerifyWave92Assurance executes all four Wave 92 mathematical certifiers in-process.
func VerifyWave92Assurance(cfg Wave92AssuranceConfig) (*Wave92AssuranceBundle, error) {
	chRep, err := colussihancart.CertifyColussiHancart(cfg.ColussiHancart)
	if err != nil {
		return nil, err
	}
	gtRep, err := goldbergtarjanradix.CertifyGoldbergTarjanRadix(cfg.GoldbergTarjanRadix)
	if err != nil {
		return nil, err
	}
	mlRep, err := mainlorentzsquares.ScanMainLorentzSquares(cfg.MainLorentzSquares)
	if err != nil {
		return nil, err
	}
	blRep, err := brezinskilevin.SolveBrezinskiLevin(cfg.BrezinskiLevin)
	if err != nil {
		return nil, err
	}
	return &Wave92AssuranceBundle{
		HighestOrdinal:      brezinskilevin.PrimitiveOrdinal,
		Milestone590Reached: gtRep.Milestone590Reached,
		ColussiHancart:      chRep,
		GoldbergTarjanRadix: gtRep,
		MainLorentzSquares:  mlRep,
		BrezinskiLevin:      blRep,
		AllPassed:           chRep.GateColussiHancartSafe && gtRep.GateGoldbergTarjanRadixSafe && mlRep.GateMainLorentzSquaresSafe && blRep.GateBrezinskiLevinSafe,
	}, nil
}
