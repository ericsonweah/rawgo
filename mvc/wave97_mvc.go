package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/baezayatesgonnet"
	"github.com/ericsonweah/rawgo/primitives/barahonatardos"
	"github.com/ericsonweah/rawgo/primitives/drummondlevin"
	"github.com/ericsonweah/rawgo/primitives/mainlorentzmax"
)

// Wave97AssuranceConfig configures in-process MVC verification across Wave 97
// (609..612 Standalone Primitives & SQLite Schema v101).
type Wave97AssuranceConfig struct {
	BaezaYatesGonnet baezayatesgonnet.BaezaYatesGonnetSpec
	BarahonaTardos   barahonatardos.BarahonaTardosSpec
	MainLorentzMax   mainlorentzmax.MainLorentzMaxSpec
	DrummondLevin    drummondlevin.DrummondLevinSpec
}

// DefaultWave97AssuranceConfig returns canonical equilibrium presets for Wave 97 (609..612).
func DefaultWave97AssuranceConfig() Wave97AssuranceConfig {
	return Wave97AssuranceConfig{
		BaezaYatesGonnet: baezayatesgonnet.PresetBaezaYatesGonnetSpec("clean_baezayates_shiftor_bitap", "mvc-baezayates-609"),
		BarahonaTardos:   barahonatardos.PresetBarahonaTardosSpec("clean_barahonatardos_optimal", "mvc-barahonatardos-610"),
		MainLorentzMax:   mainlorentzmax.PresetMainLorentzMaxSpec("clean_mainlorentz_run_free", "mvc-mainlorentzmax-611"),
		DrummondLevin:    drummondlevin.PresetDrummondLevinSpec("drummond_levin_equilibrium", "mvc-drummondlevin-612"),
	}
}

// Wave97AssuranceBundle composes all four Wave 97 standalone RawGo primitives (609..612)
// through their supported public APIs.
type Wave97AssuranceBundle struct {
	HighestOrdinal   int                                          `json:"highest_ordinal"`
	SchemaV101Ready  bool                                         `json:"schema_v101_ready"`
	BaezaYatesGonnet *baezayatesgonnet.BaezaYatesGonnetReport     `json:"baeza_yates_gonnet"`
	BarahonaTardos   *barahonatardos.BarahonaTardosReport         `json:"barahona_tardos"`
	MainLorentzMax   *mainlorentzmax.MainLorentzMaxReport         `json:"main_lorentz_max"`
	DrummondLevin    *drummondlevin.DrummondLevinReport           `json:"drummond_levin"`
	AllPassed        bool                                         `json:"all_passed"`
}

// VerifyWave97Assurance executes all four Wave 97 mathematical certifiers in-process.
func VerifyWave97Assurance(cfg Wave97AssuranceConfig) (*Wave97AssuranceBundle, error) {
	byRep, err := baezayatesgonnet.CertifyBaezaYatesGonnet(cfg.BaezaYatesGonnet)
	if err != nil {
		return nil, err
	}
	btRep, err := barahonatardos.CertifyBarahonaTardos(cfg.BarahonaTardos)
	if err != nil {
		return nil, err
	}
	mlRep, err := mainlorentzmax.ScanMainLorentzMax(cfg.MainLorentzMax)
	if err != nil {
		return nil, err
	}
	dlRep, err := drummondlevin.SolveDrummondLevin(cfg.DrummondLevin)
	if err != nil {
		return nil, err
	}
	return &Wave97AssuranceBundle{
		HighestOrdinal:   drummondlevin.PrimitiveOrdinal,
		SchemaV101Ready:  dlRep.SchemaV101Ready,
		BaezaYatesGonnet: byRep,
		BarahonaTardos:   btRep,
		MainLorentzMax:   mlRep,
		DrummondLevin:    dlRep,
		AllPassed:        byRep.GateBaezaYatesSafe && btRep.GateBarahonaTardosSafe && mlRep.GateMainLorentzMaxSafe && dlRep.GateDrummondLevinSafe,
	}, nil
}
