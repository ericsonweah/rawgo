package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/apostolicogiancarlo"
	"github.com/ericsonweah/rawgo/primitives/karpmillerrosenberg"
	"github.com/ericsonweah/rawgo/primitives/levinu"
	"github.com/ericsonweah/rawgo/primitives/padbergrao"
)

// Wave76AssuranceBundle composes all four Wave 76 standalone RawGo primitives (525..528)
// through their public APIs.
type Wave76AssuranceBundle struct {
	HighestOrdinal      int                                              `json:"highest_ordinal"`
	ApostolicoGiancarlo *apostolicogiancarlo.ApostolicoGiancarloReport   `json:"apostolico_giancarlo"`
	PadbergRao          *padbergrao.PadbergRaoReport                     `json:"padberg_rao"`
	KarpMillerRosenberg *karpmillerrosenberg.KarpMillerRosenbergReport   `json:"karp_miller_rosenberg"`
	LevinU              *levinu.LevinUReport                             `json:"levin_u"`
	AllPassed           bool                                             `json:"all_passed"`
}

// VerifyWave76Assurance executes all four Wave 76 mathematical certifiers in-process.
func VerifyWave76Assurance(
	agSpec apostolicogiancarlo.ApostolicoGiancarloSpec,
	pbrSpec padbergrao.PadbergRaoSpec,
	kmrSpec karpmillerrosenberg.KarpMillerRosenbergSpec,
	lvuSpec levinu.LevinUSpec,
) (*Wave76AssuranceBundle, error) {
	agRep, err := apostolicogiancarlo.CertifyApostolicoGiancarlo(agSpec)
	if err != nil {
		return nil, err
	}
	pbrRep, err := padbergrao.CertifyPadbergRao(pbrSpec)
	if err != nil {
		return nil, err
	}
	kmrRep, err := karpmillerrosenberg.ScanKarpMillerRosenberg(kmrSpec)
	if err != nil {
		return nil, err
	}
	lvuRep, err := levinu.SolveLevinU(lvuSpec)
	if err != nil {
		return nil, err
	}
	return &Wave76AssuranceBundle{
		HighestOrdinal:      levinu.PrimitiveOrdinal,
		ApostolicoGiancarlo: agRep,
		PadbergRao:          pbrRep,
		KarpMillerRosenberg: kmrRep,
		LevinU:              lvuRep,
		AllPassed:           agRep.GateApostolicoGiancarloSafe && pbrRep.GatePadbergRaoSafe && kmrRep.GateKMRSafe && lvuRep.GateLevinUSafe,
	}, nil
}
