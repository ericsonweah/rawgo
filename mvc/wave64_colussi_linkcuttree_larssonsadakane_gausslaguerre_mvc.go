package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/colussi"
	"github.com/ericsonweah/rawgo/primitives/gausslaguerre"
	"github.com/ericsonweah/rawgo/primitives/larssonsadakane"
	"github.com/ericsonweah/rawgo/primitives/linkcuttree"
)

// Wave64AssuranceBundle composes all four Wave 64 standalone RawGo primitives (476..479) through public APIs.
type Wave64AssuranceBundle struct {
	Colussi         *colussi.ColussiReport                 `json:"colussi"`
	LinkCutTree     *linkcuttree.LinkCutReport             `json:"linkcuttree"`
	LarssonSadakane *larssonsadakane.LarssonSadakaneReport `json:"larssonsadakane"`
	GaussLaguerre   *gausslaguerre.GaussLaguerreReport     `json:"gausslaguerre"`
	AllPassed       bool                                   `json:"all_passed"`
}

// VerifyWave64Assurance executes all four Wave 64 mathematical certifiers in-process.
func VerifyWave64Assurance(
	coSpec colussi.ColussiSpec,
	lcSpec linkcuttree.LinkCutSpec,
	lsSpec larssonsadakane.LarssonSadakaneSpec,
	glSpec gausslaguerre.GaussLaguerreSpec,
) (*Wave64AssuranceBundle, error) {
	coRep, err := colussi.CertifyColussi(coSpec)
	if err != nil {
		return nil, err
	}
	lcRep, err := linkcuttree.CertifyLinkCutTree(lcSpec)
	if err != nil {
		return nil, err
	}
	lsRep, err := larssonsadakane.ScanLarssonSadakane(lsSpec)
	if err != nil {
		return nil, err
	}
	glRep, err := gausslaguerre.SolveGaussLaguerre(glSpec)
	if err != nil {
		return nil, err
	}
	return &Wave64AssuranceBundle{
		Colussi:         coRep,
		LinkCutTree:     lcRep,
		LarssonSadakane: lsRep,
		GaussLaguerre:   glRep,
		AllPassed:       coRep.GateColussiSafe && lcRep.GateLinkCutSafe && lsRep.GateLarssonSadakaneSafe && glRep.GateGaussLaguerreSafe,
	}, nil
}
