package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/crochemoreperrin"
	"github.com/ericsonweah/rawgo/primitives/eulertourtree"
	"github.com/ericsonweah/rawgo/primitives/gausshermite"
	"github.com/ericsonweah/rawgo/primitives/manbermyers"
)

// Wave65AssuranceBundle composes all four Wave 65 standalone RawGo primitives (480..483) through public APIs.
type Wave65AssuranceBundle struct {
	CrochemorePerrin *crochemoreperrin.CrochemorePerrinReport `json:"crochemoreperrin"`
	EulerTourTree    *eulertourtree.EulerTourReport           `json:"eulertourtree"`
	ManberMyers      *manbermyers.ManberMyersReport           `json:"manbermyers"`
	GaussHermite     *gausshermite.GaussHermiteReport         `json:"gausshermite"`
	AllPassed        bool                                     `json:"all_passed"`
}

// VerifyWave65Assurance executes all four Wave 65 mathematical certifiers in-process.
func VerifyWave65Assurance(
	cpSpec crochemoreperrin.CrochemorePerrinSpec,
	etSpec eulertourtree.EulerTourSpec,
	mmSpec manbermyers.ManberMyersSpec,
	ghSpec gausshermite.GaussHermiteSpec,
) (*Wave65AssuranceBundle, error) {
	cpRep, err := crochemoreperrin.CertifyCrochemorePerrin(cpSpec)
	if err != nil {
		return nil, err
	}
	etRep, err := eulertourtree.CertifyEulerTourTree(etSpec)
	if err != nil {
		return nil, err
	}
	mmRep, err := manbermyers.ScanManberMyers(mmSpec)
	if err != nil {
		return nil, err
	}
	ghRep, err := gausshermite.SolveGaussHermite(ghSpec)
	if err != nil {
		return nil, err
	}
	return &Wave65AssuranceBundle{
		CrochemorePerrin: cpRep,
		EulerTourTree:    etRep,
		ManberMyers:      mmRep,
		GaussHermite:     ghRep,
		AllPassed:        cpRep.GateCrochemorePerrinSafe && etRep.GateEulerTourSafe && mmRep.GateManberMyersSafe && ghRep.GateGaussHermiteSafe,
	}, nil
}
