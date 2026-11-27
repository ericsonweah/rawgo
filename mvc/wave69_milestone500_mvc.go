package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/barycentric"
	"github.com/ericsonweah/rawgo/primitives/haoorlin"
	"github.com/ericsonweah/rawgo/primitives/mainlorentz"
	"github.com/ericsonweah/rawgo/primitives/newtoncotes"
	"github.com/ericsonweah/rawgo/primitives/raita"
)

// Wave69Milestone500Bundle composes all five Wave 69 standalone RawGo primitives (496..500)
// through their public APIs, crossing the historic 500-Primitive Milestone.
type Wave69Milestone500Bundle struct {
	MilestoneOrdinal int                              `json:"milestone_ordinal"`
	Raita            *raita.RaitaReport               `json:"raita"`
	HaoOrlin         *haoorlin.HaoOrlinReport         `json:"haoorlin"`
	MainLorentz      *mainlorentz.MainLorentzReport   `json:"mainlorentz"`
	NewtonCotes      *newtoncotes.NewtonCotesReport   `json:"newtoncotes"`
	Barycentric      *barycentric.BarycentricReport   `json:"barycentric"`
	AllPassed        bool                             `json:"all_passed"`
}

// VerifyWave69Milestone500Assurance executes all five Wave 69 mathematical certifiers in-process.
func VerifyWave69Milestone500Assurance(
	rtaSpec raita.RaitaSpec,
	haoSpec haoorlin.HaoOrlinSpec,
	mlzSpec mainlorentz.MainLorentzSpec,
	nctSpec newtoncotes.NewtonCotesSpec,
	brcSpec barycentric.BarycentricSpec,
) (*Wave69Milestone500Bundle, error) {
	rtaRep, err := raita.CertifyRaita(rtaSpec)
	if err != nil {
		return nil, err
	}
	haoRep, err := haoorlin.CertifyHaoOrlin(haoSpec)
	if err != nil {
		return nil, err
	}
	mlzRep, err := mainlorentz.ScanMainLorentz(mlzSpec)
	if err != nil {
		return nil, err
	}
	nctRep, err := newtoncotes.SolveNewtonCotes(nctSpec)
	if err != nil {
		return nil, err
	}
	brcRep, err := barycentric.SolveBarycentric(brcSpec)
	if err != nil {
		return nil, err
	}
	return &Wave69Milestone500Bundle{
		MilestoneOrdinal: barycentric.MilestoneOrdinal,
		Raita:            rtaRep,
		HaoOrlin:         haoRep,
		MainLorentz:      mlzRep,
		NewtonCotes:      nctRep,
		Barycentric:      brcRep,
		AllPassed:        rtaRep.GateRaitaSafe && haoRep.GateHaoOrlinSafe && mlzRep.GateMainLorentzSafe && nctRep.GateNewtonCotesSafe && brcRep.GateBarycentricSafe,
	}, nil
}
