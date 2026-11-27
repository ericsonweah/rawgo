package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/crochemoreriposta"
	"github.com/ericsonweah/rawgo/primitives/franeksmyth"
	"github.com/ericsonweah/rawgo/primitives/homeier"
	"github.com/ericsonweah/rawgo/primitives/orlinmaxflow"
)

// Wave79AssuranceBundle composes all four Wave 79 standalone RawGo primitives (537..540,
// crossing the 540-Primitive Milestone!) through their supported public APIs.
type Wave79AssuranceBundle struct {
	HighestOrdinal    int                                          `json:"highest_ordinal"`
	CrochemoreRiposta *crochemoreriposta.CrochemoreRipostaReport   `json:"crochemore_riposta"`
	OrlinMaxFlow      *orlinmaxflow.OrlinMaxFlowReport             `json:"orlin_max_flow"`
	FranekSmyth       *franeksmyth.FranekSmythReport               `json:"franek_smyth"`
	Homeier           *homeier.HomeierReport                       `json:"homeier"`
	AllPassed         bool                                         `json:"all_passed"`
}

// VerifyWave79Assurance executes all four Wave 79 mathematical certifiers in-process.
func VerifyWave79Assurance(
	crpSpec crochemoreriposta.CrochemoreRipostaSpec,
	orlSpec orlinmaxflow.OrlinMaxFlowSpec,
	fsmSpec franeksmyth.FranekSmythSpec,
	hmrSpec homeier.HomeierSpec,
) (*Wave79AssuranceBundle, error) {
	crpRep, err := crochemoreriposta.CertifyCrochemoreRiposta(crpSpec)
	if err != nil {
		return nil, err
	}
	orlRep, err := orlinmaxflow.CertifyOrlinMaxFlow(orlSpec)
	if err != nil {
		return nil, err
	}
	fsmRep, err := franeksmyth.ScanFranekSmyth(fsmSpec)
	if err != nil {
		return nil, err
	}
	hmrRep, err := homeier.SolveHomeier(hmrSpec)
	if err != nil {
		return nil, err
	}
	return &Wave79AssuranceBundle{
		HighestOrdinal:    homeier.PrimitiveOrdinal,
		CrochemoreRiposta: crpRep,
		OrlinMaxFlow:      orlRep,
		FranekSmyth:       fsmRep,
		Homeier:           hmrRep,
		AllPassed:         crpRep.GateCrochemoreRipostaSafe && orlRep.GateOrlinMaxFlowSafe && fsmRep.GateFranekSmythSafe && hmrRep.GateHomeierSafe,
	}, nil
}
