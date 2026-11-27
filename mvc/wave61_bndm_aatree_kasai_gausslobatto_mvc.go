package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/aatree"
	"github.com/ericsonweah/rawgo/primitives/bndm"
	"github.com/ericsonweah/rawgo/primitives/gausslobatto"
	"github.com/ericsonweah/rawgo/primitives/kasai"
)

// Wave61AssuranceBundle composes all four Wave 61 standalone RawGo primitives through public APIs.
type Wave61AssuranceBundle struct {
	BNDM         *bndm.BNDMReport                 `json:"bndm"`
	AATree       *aatree.AATreeReport             `json:"aatree"`
	Kasai        *kasai.KasaiReport               `json:"kasai"`
	GaussLobatto *gausslobatto.GaussLobattoReport `json:"gausslobatto"`
	AllPassed    bool                             `json:"all_passed"`
}

// VerifyWave61Assurance executes all four Wave 61 mathematical certifiers in-process.
func VerifyWave61Assurance(
	bnSpec bndm.BNDMSpec,
	aaSpec aatree.AATreeSpec,
	ksSpec kasai.KasaiSpec,
	glSpec gausslobatto.GaussLobattoSpec,
) (*Wave61AssuranceBundle, error) {
	bnRep, err := bndm.CertifyBNDM(bnSpec)
	if err != nil {
		return nil, err
	}
	aaRep, err := aatree.CertifyAATree(aaSpec)
	if err != nil {
		return nil, err
	}
	ksRep, err := kasai.ScanKasaiLCP(ksSpec)
	if err != nil {
		return nil, err
	}
	glRep, err := gausslobatto.SolveGaussLobatto(glSpec)
	if err != nil {
		return nil, err
	}
	return &Wave61AssuranceBundle{
		BNDM:         bnRep,
		AATree:       aaRep,
		Kasai:        ksRep,
		GaussLobatto: glRep,
		AllPassed:    bnRep.GateBNDMSafe && aaRep.GateAATreeSafe && ksRep.GateKasaiSafe && glRep.GateGaussLobattoSafe,
	}, nil
}
