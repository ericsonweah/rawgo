package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/karzanovflow"
	"github.com/ericsonweah/rawgo/primitives/lubkinw"
	"github.com/ericsonweah/rawgo/primitives/mainlorentzruns"
	"github.com/ericsonweah/rawgo/primitives/vishkinwitness"
)

// Wave83AssuranceBundle composes all four Wave 83 standalone RawGo primitives (553..556)
// through their supported public APIs.
type Wave83AssuranceBundle struct {
	HighestOrdinal  int                                       `json:"highest_ordinal"`
	VishkinWitness  *vishkinwitness.VishkinWitnessReport      `json:"vishkin_witness"`
	KarzanovFlow    *karzanovflow.KarzanovFlowReport          `json:"karzanov_flow"`
	MainLorentzRuns *mainlorentzruns.MainLorentzRunsReport    `json:"main_lorentz_runs"`
	LubkinW         *lubkinw.LubkinWReport                    `json:"lubkin_w"`
	AllPassed       bool                                      `json:"all_passed"`
}

// VerifyWave83Assurance executes all four Wave 83 mathematical certifiers in-process.
func VerifyWave83Assurance(
	vkwSpec vishkinwitness.VishkinWitnessSpec,
	krzSpec karzanovflow.KarzanovFlowSpec,
	mlrSpec mainlorentzruns.MainLorentzRunsSpec,
	lbwSpec lubkinw.LubkinWSpec,
) (*Wave83AssuranceBundle, error) {
	vkwRep, err := vishkinwitness.CertifyVishkinWitness(vkwSpec)
	if err != nil {
		return nil, err
	}
	krzRep, err := karzanovflow.CertifyKarzanovFlow(krzSpec)
	if err != nil {
		return nil, err
	}
	mlrRep, err := mainlorentzruns.ScanMainLorentzRuns(mlrSpec)
	if err != nil {
		return nil, err
	}
	lbwRep, err := lubkinw.SolveLubkinW(lbwSpec)
	if err != nil {
		return nil, err
	}
	return &Wave83AssuranceBundle{
		HighestOrdinal:  lubkinw.PrimitiveOrdinal,
		VishkinWitness:  vkwRep,
		KarzanovFlow:    krzRep,
		MainLorentzRuns: mlrRep,
		LubkinW:         lbwRep,
		AllPassed:       vkwRep.GateVishkinWitnessSafe && krzRep.GateKarzanovFlowSafe && mlrRep.GateMainLorentzRunsSafe && lbwRep.GateLubkinWSafe,
	}, nil
}
