package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/birkhoffvon"
	"github.com/ericsonweah/rawgo/primitives/gittinsindex"
	"github.com/ericsonweah/rawgo/primitives/kalmanukf"
	"github.com/ericsonweah/rawgo/primitives/waldsequential"
)

// Wave36AssuranceBundle composes Gittins/Whittle Restless Bandit Canary Scheduling,
// Birkhoff-von Neumann Doubly-Stochastic Switch Decomposition,
// Wald Sequential Probability Ratio Test (SPRT) Canary Gating, and
// Unscented Kalman Filter (UKF) Sigma-Point Spend Estimation via standalone public APIs.
type Wave36AssuranceBundle struct {
	GittinsIndex   *gittinsindex.GittinsIndexReport
	BirkhoffVon    *birkhoffvon.BirkhoffSwitchReport
	WaldSequential *waldsequential.WaldSPRTReport
	KalmanUKF      *kalmanukf.KalmanUKFReport
	AllPassed      bool
}

// VerifyWave36Assurance executes all four Wave 36 verifiers across MVC.
func VerifyWave36Assurance(
	gitSpec gittinsindex.GittinsIndexSpec,
	bvnSpec birkhoffvon.BirkhoffSwitchSpec,
	wldSpec waldsequential.WaldSPRTSpec,
	ukfSpec kalmanukf.KalmanUKFSpec,
) (*Wave36AssuranceBundle, error) {
	gitRep, err := gittinsindex.ComputeGittinsBanditSchedule(gitSpec)
	if err != nil {
		return nil, err
	}
	bvnRep, err := birkhoffvon.DecomposeBirkhoffSwitch(bvnSpec)
	if err != nil {
		return nil, err
	}
	wldRep, err := waldsequential.EvaluateWaldSPRT(wldSpec)
	if err != nil {
		return nil, err
	}
	ukfRep, err := kalmanukf.RunKalmanUKFEstimator(ukfSpec)
	if err != nil {
		return nil, err
	}
	return &Wave36AssuranceBundle{
		GittinsIndex:   gitRep,
		BirkhoffVon:    bvnRep,
		WaldSequential: wldRep,
		KalmanUKF:      ukfRep,
		AllPassed:      gitRep.GateOptimal && bvnRep.GateConflictFree && wldRep.GateHealthy && ukfRep.GateSolvent,
	}, nil
}
