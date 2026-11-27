package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/blackwell"
	"github.com/ericsonweah/rawgo/primitives/convexhull"
	"github.com/ericsonweah/rawgo/primitives/intervalode"
	"github.com/ericsonweah/rawgo/primitives/meanpayoff"
)

// Wave33AssuranceBundle composes Zwick-Paterson Mean-Payoff Game Throughput Synthesis,
// Lohner QR-Preconditioned Interval Taylor-Model ODE Flowpipe Enclosures,
// Blackwell Vector-Payoff Approachability Steering, and
// Barber-Dobkin-Huhdanpaa 3D Quickhull Telemetry Envelopes via standalone public APIs.
type Wave33AssuranceBundle struct {
	MeanPayoff  *meanpayoff.MeanPayoffReport
	IntervalODE *intervalode.IntervalODEReport
	Blackwell   *blackwell.BlackwellReport
	ConvexHull  *convexhull.ConvexHullReport
	AllPassed   bool
}

// VerifyWave33Assurance executes all four Wave 33 verifiers across MVC.
func VerifyWave33Assurance(
	mpgSpec meanpayoff.MeanPayoffSpec,
	odeSpec intervalode.IntervalODESpec,
	bkwSpec blackwell.BlackwellSpec,
	cvhSpec convexhull.ConvexHullSpec,
) (*Wave33AssuranceBundle, error) {
	mpgRep, err := meanpayoff.SynthesizeMeanPayoff(mpgSpec)
	if err != nil {
		return nil, err
	}
	odeRep, err := intervalode.VerifyIntervalODEFlowpipe(odeSpec)
	if err != nil {
		return nil, err
	}
	bkwRep, err := blackwell.SteerBlackwellPolytope(bkwSpec)
	if err != nil {
		return nil, err
	}
	cvhRep, err := convexhull.AnalyzeConvexHull(cvhSpec)
	if err != nil {
		return nil, err
	}
	return &Wave33AssuranceBundle{
		MeanPayoff:  mpgRep,
		IntervalODE: odeRep,
		Blackwell:   bkwRep,
		ConvexHull:  cvhRep,
		AllPassed:   mpgRep.GateSafe && odeRep.GateSafe && bkwRep.GateStable && cvhRep.GateHealthy,
	}, nil
}
