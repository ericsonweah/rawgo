package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/apostolicopreparata"
	"github.com/ericsonweah/rawgo/primitives/fordsidi"
	"github.com/ericsonweah/rawgo/primitives/orlinlinmincost"
	"github.com/ericsonweah/rawgo/primitives/reversefactor"
)

// Wave93AssuranceConfig configures in-process MVC verification across Wave 93 (593..596 — 4 Away from 600!).
type Wave93AssuranceConfig struct {
	ReverseFactor       reversefactor.ReverseFactorSpec
	OrlinLinMinCost     orlinlinmincost.OrlinLinMinCostSpec
	ApostolicoPreparata apostolicopreparata.ApostolicoPreparataSpec
	FordSidi            fordsidi.FordSidiSpec
}

// DefaultWave93AssuranceConfig returns canonical equilibrium presets for Wave 93 (593..596).
func DefaultWave93AssuranceConfig() Wave93AssuranceConfig {
	return Wave93AssuranceConfig{
		ReverseFactor:       reversefactor.PresetReverseFactorSpec("clean_reverse_factor_dawg_lsm", "mvc-reversefactor-593"),
		OrlinLinMinCost:     orlinlinmincost.PresetOrlinLinMinCostSpec("orlin_strongly_poly_optimal", "mvc-orlinlinmincost-594"),
		ApostolicoPreparata: apostolicopreparata.PresetApostolicoPreparataSpec("clean_apostolico_preparata_square_free", "mvc-apostolicopreparata-595"),
		FordSidi:            fordsidi.PresetFordSidiSpec("ford_sidi_psi_equilibrium", "mvc-fordsidi-596"),
	}
}

// Wave93AssuranceBundle composes all four Wave 93 standalone RawGo primitives (593..596)
// through their supported public APIs.
type Wave93AssuranceBundle struct {
	HighestOrdinal      int                                              `json:"highest_ordinal"`
	ReverseFactor       *reversefactor.ReverseFactorReport               `json:"reverse_factor"`
	OrlinLinMinCost     *orlinlinmincost.OrlinLinMinCostReport           `json:"orlin_lin_min_cost"`
	ApostolicoPreparata *apostolicopreparata.ApostolicoPreparataReport   `json:"apostolico_preparata"`
	FordSidi            *fordsidi.FordSidiReport                         `json:"ford_sidi"`
	AllPassed           bool                                             `json:"all_passed"`
}

// VerifyWave93Assurance executes all four Wave 93 mathematical certifiers in-process.
func VerifyWave93Assurance(cfg Wave93AssuranceConfig) (*Wave93AssuranceBundle, error) {
	rfRep, err := reversefactor.CertifyReverseFactor(cfg.ReverseFactor)
	if err != nil {
		return nil, err
	}
	olRep, err := orlinlinmincost.CertifyOrlinLinMinCost(cfg.OrlinLinMinCost)
	if err != nil {
		return nil, err
	}
	apRep, err := apostolicopreparata.ScanApostolicoPreparata(cfg.ApostolicoPreparata)
	if err != nil {
		return nil, err
	}
	fsRep, err := fordsidi.SolveFordSidi(cfg.FordSidi)
	if err != nil {
		return nil, err
	}
	return &Wave93AssuranceBundle{
		HighestOrdinal:      fordsidi.PrimitiveOrdinal,
		ReverseFactor:       rfRep,
		OrlinLinMinCost:     olRep,
		ApostolicoPreparata: apRep,
		FordSidi:            fsRep,
		AllPassed:           rfRep.GateReverseFactorSafe && olRep.GateOrlinLinMinCostSafe && apRep.GateApostolicoPreparataSafe && fsRep.GateFordSidiSafe,
	}, nil
}
