package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/galilseiferas"
	"github.com/ericsonweah/rawgo/primitives/gaussradau"
	"github.com/ericsonweah/rawgo/primitives/scapegoattree"
	"github.com/ericsonweah/rawgo/primitives/ukkonenlcp"
)

// Wave62AssuranceBundle composes all four Wave 62 standalone RawGo primitives through public APIs.
type Wave62AssuranceBundle struct {
	GalilSeiferas *galilseiferas.GalilSeiferasReport `json:"galilseiferas"`
	ScapegoatTree *scapegoattree.ScapegoatReport     `json:"scapegoattree"`
	UkkonenLCP    *ukkonenlcp.UkkonenLCPReport       `json:"ukkonenlcp"`
	GaussRadau    *gaussradau.GaussRadauReport       `json:"gaussradau"`
	AllPassed     bool                               `json:"all_passed"`
}

// VerifyWave62Assurance executes all four Wave 62 mathematical certifiers in-process.
func VerifyWave62Assurance(
	gsSpec galilseiferas.GalilSeiferasSpec,
	sgSpec scapegoattree.ScapegoatSpec,
	ukSpec ukkonenlcp.UkkonenLCPSpec,
	grSpec gaussradau.GaussRadauSpec,
) (*Wave62AssuranceBundle, error) {
	gsRep, err := galilseiferas.CertifyGalilSeiferas(gsSpec)
	if err != nil {
		return nil, err
	}
	sgRep, err := scapegoattree.CertifyScapegoatTree(sgSpec)
	if err != nil {
		return nil, err
	}
	ukRep, err := ukkonenlcp.ScanUkkonenLCP(ukSpec)
	if err != nil {
		return nil, err
	}
	grRep, err := gaussradau.SolveGaussRadau(grSpec)
	if err != nil {
		return nil, err
	}
	return &Wave62AssuranceBundle{
		GalilSeiferas: gsRep,
		ScapegoatTree: sgRep,
		UkkonenLCP:    ukRep,
		GaussRadau:    grRep,
		AllPassed:     gsRep.GateGalilSeiferasSafe && sgRep.GateScapegoatSafe && ukRep.GateUkkonenLCPSafe && grRep.GateGaussRadauSafe,
	}, nil
}
