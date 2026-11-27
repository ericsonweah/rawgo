package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/apostolico"
	"github.com/ericsonweah/rawgo/primitives/dc3skew"
	"github.com/ericsonweah/rawgo/primitives/filonquad"
	"github.com/ericsonweah/rawgo/primitives/wbtree"
)

// Wave63AssuranceBundle composes all four Wave 63 standalone RawGo primitives (reaching 475 primitives) through public APIs.
type Wave63AssuranceBundle struct {
	Apostolico *apostolico.ApostolicoReport `json:"apostolico"`
	WBTree     *wbtree.WBTreeReport         `json:"wbtree"`
	DC3Skew    *dc3skew.DC3SkewReport       `json:"dc3skew"`
	FilonQuad  *filonquad.FilonQuadReport   `json:"filonquad"`
	AllPassed  bool                         `json:"all_passed"`
}

// VerifyWave63Assurance executes all four Wave 63 mathematical certifiers in-process.
func VerifyWave63Assurance(
	apSpec apostolico.ApostolicoSpec,
	wbSpec wbtree.WBTreeSpec,
	dcSpec dc3skew.DC3SkewSpec,
	fqSpec filonquad.FilonQuadSpec,
) (*Wave63AssuranceBundle, error) {
	apRep, err := apostolico.CertifyApostolico(apSpec)
	if err != nil {
		return nil, err
	}
	wbRep, err := wbtree.CertifyWBTree(wbSpec)
	if err != nil {
		return nil, err
	}
	dcRep, err := dc3skew.ScanDC3Skew(dcSpec)
	if err != nil {
		return nil, err
	}
	fqRep, err := filonquad.SolveFilonQuad(fqSpec)
	if err != nil {
		return nil, err
	}
	return &Wave63AssuranceBundle{
		Apostolico: apRep,
		WBTree:     wbRep,
		DC3Skew:    dcRep,
		FilonQuad:  fqRep,
		AllPassed:  apRep.GateApostolicoSafe && wbRep.GateWBTreeSafe && dcRep.GateDC3SkewSafe && fqRep.GateFilonQuadSafe,
	}, nil
}
