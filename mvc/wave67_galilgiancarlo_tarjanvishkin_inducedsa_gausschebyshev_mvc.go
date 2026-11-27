package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/galilgiancarlo"
	"github.com/ericsonweah/rawgo/primitives/gausschebyshev"
	"github.com/ericsonweah/rawgo/primitives/inducedsa"
	"github.com/ericsonweah/rawgo/primitives/tarjanvishkin"
)

// Wave67AssuranceBundle composes all four Wave 67 standalone RawGo primitives (488..491 — crossing 490!) through public APIs.
type Wave67AssuranceBundle struct {
	GalilGiancarlo *galilgiancarlo.GalilGiancarloReport `json:"galilgiancarlo"`
	TarjanVishkin  *tarjanvishkin.TarjanVishkinReport   `json:"tarjanvishkin"`
	InducedSA      *inducedsa.InducedSAReport           `json:"inducedsa"`
	GaussChebyshev *gausschebyshev.GaussChebyshevReport `json:"gausschebyshev"`
	AllPassed      bool                                 `json:"all_passed"`
}

// VerifyWave67Assurance executes all four Wave 67 mathematical certifiers in-process.
func VerifyWave67Assurance(
	ggSpec galilgiancarlo.GalilGiancarloSpec,
	tvSpec tarjanvishkin.TarjanVishkinSpec,
	isSpec inducedsa.InducedSASpec,
	gcSpec gausschebyshev.GaussChebyshevSpec,
) (*Wave67AssuranceBundle, error) {
	ggRep, err := galilgiancarlo.CertifyGalilGiancarlo(ggSpec)
	if err != nil {
		return nil, err
	}
	tvRep, err := tarjanvishkin.CertifyTarjanVishkin(tvSpec)
	if err != nil {
		return nil, err
	}
	isRep, err := inducedsa.ScanInducedSA(isSpec)
	if err != nil {
		return nil, err
	}
	gcRep, err := gausschebyshev.SolveGaussChebyshev(gcSpec)
	if err != nil {
		return nil, err
	}
	return &Wave67AssuranceBundle{
		GalilGiancarlo: ggRep,
		TarjanVishkin:  tvRep,
		InducedSA:      isRep,
		GaussChebyshev: gcRep,
		AllPassed:      ggRep.GateGalilGiancarloSafe && tvRep.GateTarjanVishkinSafe && isRep.GateInducedSASafe && gcRep.GateGaussChebyshevSafe,
	}, nil
}
