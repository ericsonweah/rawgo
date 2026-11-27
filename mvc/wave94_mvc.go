package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/allauzenraffinot"
	"github.com/ericsonweah/rawgo/primitives/brezinskitheta"
	"github.com/ericsonweah/rawgo/primitives/stoyegusfield"
	"github.com/ericsonweah/rawgo/primitives/tardosmincost"
)

// Wave94AssuranceConfig configures in-process MVC verification across Wave 94
// (597..600 — Crossing the Historic 600-Primitive Milestone!!).
type Wave94AssuranceConfig struct {
	AllauzenRaffinot allauzenraffinot.AllauzenRaffinotSpec
	TardosMinCost    tardosmincost.TardosMinCostSpec
	StoyeGusfield    stoyegusfield.StoyeGusfieldSpec
	BrezinskiTheta   brezinskitheta.BrezinskiThetaSpec
}

// DefaultWave94AssuranceConfig returns canonical equilibrium presets for Wave 94 (597..600).
func DefaultWave94AssuranceConfig() Wave94AssuranceConfig {
	return Wave94AssuranceConfig{
		AllauzenRaffinot: allauzenraffinot.PresetAllauzenRaffinotSpec("clean_bom_factor_oracle", "mvc-allauzenraffinot-597"),
		TardosMinCost:    tardosmincost.PresetTardosMinCostSpec("tardos_strongly_poly_optimal", "mvc-tardosmincost-598"),
		StoyeGusfield:    stoyegusfield.PresetStoyeGusfieldSpec("clean_stoye_gusfield_square_free", "mvc-stoyegusfield-599"),
		BrezinskiTheta:   brezinskitheta.PresetBrezinskiThetaSpec("brezinski_theta_600th_equilibrium", "mvc-brezinskitheta-600"),
	}
}

// Wave94AssuranceBundle composes all four Wave 94 standalone RawGo primitives (597..600)
// through their supported public APIs, celebrating the 600-Primitive Milestone.
type Wave94AssuranceBundle struct {
	HighestOrdinal      int                                        `json:"highest_ordinal"`
	Milestone600Reached bool                                       `json:"milestone_600_reached"`
	MilestoneBanner     string                                     `json:"milestone_banner"`
	AllauzenRaffinot    *allauzenraffinot.AllauzenRaffinotReport   `json:"allauzen_raffinot"`
	TardosMinCost       *tardosmincost.TardosMinCostReport         `json:"tardos_min_cost"`
	StoyeGusfield       *stoyegusfield.StoyeGusfieldReport         `json:"stoye_gusfield"`
	BrezinskiTheta      *brezinskitheta.BrezinskiThetaReport       `json:"brezinski_theta"`
	AllPassed           bool                                       `json:"all_passed"`
}

// VerifyWave94Assurance executes all four Wave 94 mathematical certifiers in-process.
func VerifyWave94Assurance(cfg Wave94AssuranceConfig) (*Wave94AssuranceBundle, error) {
	arRep, err := allauzenraffinot.CertifyAllauzenRaffinot(cfg.AllauzenRaffinot)
	if err != nil {
		return nil, err
	}
	tmRep, err := tardosmincost.CertifyTardosMinCost(cfg.TardosMinCost)
	if err != nil {
		return nil, err
	}
	sgRep, err := stoyegusfield.ScanStoyeGusfield(cfg.StoyeGusfield)
	if err != nil {
		return nil, err
	}
	btRep, err := brezinskitheta.SolveBrezinskiTheta(cfg.BrezinskiTheta)
	if err != nil {
		return nil, err
	}
	return &Wave94AssuranceBundle{
		HighestOrdinal:      brezinskitheta.PrimitiveOrdinal,
		Milestone600Reached: btRep.Milestone600Reached && brezinskitheta.PrimitiveOrdinal == 600,
		MilestoneBanner:     btRep.MilestoneBanner,
		AllauzenRaffinot:    arRep,
		TardosMinCost:       tmRep,
		StoyeGusfield:       sgRep,
		BrezinskiTheta:      btRep,
		AllPassed:           arRep.GateAllauzenRaffinotSafe && tmRep.GateTardosMinCostSafe && sgRep.GateStoyeGusfieldSafe && btRep.GateBrezinskiThetaSafe,
	}, nil
}
