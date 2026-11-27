package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/cfrregret"
	"github.com/ericsonweah/rawgo/primitives/driftpenalty"
	"github.com/ericsonweah/rawgo/primitives/paritygame"
	"github.com/ericsonweah/rawgo/primitives/sdfdataflow"
)

// Wave32AssuranceBundle composes Neely Lyapunov Drift-Plus-Penalty Virtual-Queue Control,
// Zielonka Recursive Parity Game Reactive Controller Synthesis,
// Zinkevich CFR+ Imperfect-Information Extensive-Form Game Solving, and
// Lee-Messerschmitt Synchronous Dataflow Balance-Equation & Buffer Sizing via standalone public APIs.
type Wave32AssuranceBundle struct {
	DriftPenalty *driftpenalty.DriftPenaltyReport
	ParityGame   *paritygame.ParityGameReport
	CFRRegret    *cfrregret.CFRRegretReport
	SDFDataflow  *sdfdataflow.SDFDataflowReport
	AllPassed    bool
}

// VerifyWave32Assurance executes all four Wave 32 verifiers across MVC.
func VerifyWave32Assurance(
	dpSpec driftpenalty.DriftPenaltySpec,
	pgSpec paritygame.ParityGameSpec,
	cfrSpec cfrregret.CFRRegretSpec,
	sdfSpec sdfdataflow.SDFDataflowSpec,
) (*Wave32AssuranceBundle, error) {
	dpRep, err := driftpenalty.EvaluateDriftPenalty(dpSpec)
	if err != nil {
		return nil, err
	}
	pgRep, err := paritygame.SynthesizeParityController(pgSpec)
	if err != nil {
		return nil, err
	}
	cfrRep, err := cfrregret.SolveCFREquilibrium(cfrSpec)
	if err != nil {
		return nil, err
	}
	sdfRep, err := sdfdataflow.AnalyzeSDFDataflow(sdfSpec)
	if err != nil {
		return nil, err
	}
	return &Wave32AssuranceBundle{
		DriftPenalty: dpRep,
		ParityGame:   pgRep,
		CFRRegret:    cfrRep,
		SDFDataflow:  sdfRep,
		AllPassed:    dpRep.GateSafe && pgRep.GateSafe && cfrRep.GateSafe && sdfRep.GateHealthy,
	}, nil
}
