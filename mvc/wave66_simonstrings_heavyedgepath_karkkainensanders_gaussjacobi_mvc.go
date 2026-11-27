package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/gaussjacobi"
	"github.com/ericsonweah/rawgo/primitives/heavyedgepath"
	"github.com/ericsonweah/rawgo/primitives/karkkainensanders"
	"github.com/ericsonweah/rawgo/primitives/simonstrings"
)

// Wave66AssuranceBundle composes all four Wave 66 standalone RawGo primitives (484..487) through public APIs.
type Wave66AssuranceBundle struct {
	SimonStrings      *simonstrings.SimonReport                    `json:"simonstrings"`
	HeavyEdgePath     *heavyedgepath.HeavyEdgeReport               `json:"heavyedgepath"`
	KarkkainenSanders *karkkainensanders.KarkkainenSandersReport   `json:"karkkainensanders"`
	GaussJacobi       *gaussjacobi.GaussJacobiReport               `json:"gaussjacobi"`
	AllPassed         bool                                         `json:"all_passed"`
}

// VerifyWave66Assurance executes all four Wave 66 mathematical certifiers in-process.
func VerifyWave66Assurance(
	siSpec simonstrings.SimonSpec,
	heSpec heavyedgepath.HeavyEdgeSpec,
	ksSpec karkkainensanders.KarkkainenSandersSpec,
	gjSpec gaussjacobi.GaussJacobiSpec,
) (*Wave66AssuranceBundle, error) {
	siRep, err := simonstrings.CertifySimonStrings(siSpec)
	if err != nil {
		return nil, err
	}
	heRep, err := heavyedgepath.CertifyHeavyEdgePath(heSpec)
	if err != nil {
		return nil, err
	}
	ksRep, err := karkkainensanders.ScanKarkkainenSanders(ksSpec)
	if err != nil {
		return nil, err
	}
	gjRep, err := gaussjacobi.SolveGaussJacobi(gjSpec)
	if err != nil {
		return nil, err
	}
	return &Wave66AssuranceBundle{
		SimonStrings:      siRep,
		HeavyEdgePath:     heRep,
		KarkkainenSanders: ksRep,
		GaussJacobi:       gjRep,
		AllPassed:         siRep.GateSimonSafe && heRep.GateHeavyEdgeSafe && ksRep.GateKarkkainenSandersSafe && gjRep.GateGaussJacobiSafe,
	}, nil
}
