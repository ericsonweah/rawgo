package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/cegar"
	"github.com/ericsonweah/rawgo/primitives/cmdp"
	"github.com/ericsonweah/rawgo/primitives/maxplus"
	"github.com/ericsonweah/rawgo/primitives/mirrorprox"
)

// Wave31AssuranceBundle composes Max-Plus Tropical Semiring Timed Event-Graphs,
// Constrained Markov Decision Process Occupation-Measure Controllers,
// Counterexample-Guided Abstraction Refinement & Craig Interpolation, and
// Nemirovski Mirror-Prox KL-Simplex Saddle Optimization via standalone public APIs.
type Wave31AssuranceBundle struct {
	MaxPlus    *maxplus.MaxPlusReport
	CMDP       *cmdp.CMDPReport
	CEGAR      *cegar.CEGARReport
	MirrorProx *mirrorprox.MirrorProxReport
	AllPassed  bool
}

// VerifyWave31Assurance executes all four Wave 31 verifiers across MVC.
func VerifyWave31Assurance(
	mpSpec maxplus.MaxPlusSpec,
	cmdpSpec cmdp.CMDPSpec,
	cegarSpec cegar.CEGARSpec,
	mpxSpec mirrorprox.MirrorProxSpec,
) (*Wave31AssuranceBundle, error) {
	mpRep, err := maxplus.AnalyzeTropicalEventGraph(mpSpec)
	if err != nil {
		return nil, err
	}
	cmRep, err := cmdp.SolveCMDPController(cmdpSpec)
	if err != nil {
		return nil, err
	}
	cgRep, err := cegar.VerifyCEGARModel(cegarSpec)
	if err != nil {
		return nil, err
	}
	mxRep, err := mirrorprox.SolveMirrorProxSaddle(mpxSpec)
	if err != nil {
		return nil, err
	}
	return &Wave31AssuranceBundle{
		MaxPlus:    mpRep,
		CMDP:       cmRep,
		CEGAR:      cgRep,
		MirrorProx: mxRep,
		AllPassed:  mpRep.GateSafe && cmRep.GateSafe && cgRep.GateSafe && mxRep.GateHealthy,
	}, nil
}
