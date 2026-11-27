package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/brezinskiepsilon"
	"github.com/ericsonweah/rawgo/primitives/gasieniecgalil"
	"github.com/ericsonweah/rawgo/primitives/goldbergblocking"
	"github.com/ericsonweah/rawgo/primitives/radoszewskiruns"
)

// Wave88AssuranceConfig configures in-process MVC verification across Wave 88 (573..576).
type Wave88AssuranceConfig struct {
	GasieniecGalil   gasieniecgalil.GasieniecGalilSpec
	GoldbergBlocking goldbergblocking.GoldbergBlockingSpec
	RadoszewskiRuns  radoszewskiruns.RadoszewskiRunsSpec
	BrezinskiEpsilon brezinskiepsilon.BrezinskiEpsilonSpec
}

// DefaultWave88AssuranceConfig returns canonical equilibrium presets for Wave 88 (573..576).
func DefaultWave88AssuranceConfig() Wave88AssuranceConfig {
	return Wave88AssuranceConfig{
		GasieniecGalil:   gasieniecgalil.PresetGasieniecGalilSpec("clean_gasieniecgalil_kperiod_lsm", "mvc-gasieniecgalil-573"),
		GoldbergBlocking: goldbergblocking.PresetGoldbergBlockingSpec("goldberg_rao_binary_blocking_optimal", "mvc-goldbergblocking-574"),
		RadoszewskiRuns:  radoszewskiruns.PresetRadoszewskiRunsSpec("clean_radoszewski_cubic_free_traces", "mvc-radoszewskiruns-575"),
		BrezinskiEpsilon: brezinskiepsilon.PresetBrezinskiEpsilonSpec("brezinski_vector_epsilon_equilibrium", "mvc-brezinskiepsilon-576"),
	}
}

// Wave88AssuranceBundle composes all four Wave 88 standalone RawGo primitives (573..576)
// through their supported public APIs.
type Wave88AssuranceBundle struct {
	HighestOrdinal   int                                        `json:"highest_ordinal"`
	GasieniecGalil   *gasieniecgalil.GasieniecGalilReport       `json:"gasieniec_galil"`
	GoldbergBlocking *goldbergblocking.GoldbergBlockingReport   `json:"goldberg_blocking"`
	RadoszewskiRuns  *radoszewskiruns.RadoszewskiRunsReport     `json:"radoszewski_runs"`
	BrezinskiEpsilon *brezinskiepsilon.BrezinskiEpsilonReport   `json:"brezinski_epsilon"`
	AllPassed        bool                                       `json:"all_passed"`
}

// VerifyWave88Assurance executes all four Wave 88 mathematical certifiers in-process.
func VerifyWave88Assurance(cfg Wave88AssuranceConfig) (*Wave88AssuranceBundle, error) {
	gglRep, err := gasieniecgalil.CertifyGasieniecGalil(cfg.GasieniecGalil)
	if err != nil {
		return nil, err
	}
	grbRep, err := goldbergblocking.CertifyGoldbergBlocking(cfg.GoldbergBlocking)
	if err != nil {
		return nil, err
	}
	rdrRep, err := radoszewskiruns.ScanRadoszewskiRuns(cfg.RadoszewskiRuns)
	if err != nil {
		return nil, err
	}
	bzeRep, err := brezinskiepsilon.SolveBrezinskiEpsilon(cfg.BrezinskiEpsilon)
	if err != nil {
		return nil, err
	}
	return &Wave88AssuranceBundle{
		HighestOrdinal:   brezinskiepsilon.PrimitiveOrdinal,
		GasieniecGalil:   gglRep,
		GoldbergBlocking: grbRep,
		RadoszewskiRuns:  rdrRep,
		BrezinskiEpsilon: bzeRep,
		AllPassed:        gglRep.GateGasieniecGalilSafe && grbRep.GateGoldbergBlockingSafe && rdrRep.GateRadoszewskiRunsSafe && bzeRep.GateBrezinskiEpsilonSafe,
	}, nil
}
