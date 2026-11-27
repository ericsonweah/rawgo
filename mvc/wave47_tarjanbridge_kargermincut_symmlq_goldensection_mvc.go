package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/goldensection"
	"github.com/ericsonweah/rawgo/primitives/kargermincut"
	"github.com/ericsonweah/rawgo/primitives/symmlq"
	"github.com/ericsonweah/rawgo/primitives/tarjanbridge"
)

// Wave47AssuranceBundle composes Tarjan O(V + E) DFS Lowlink Articulation & Bridge Certification,
// Stoer-Wagner + Karger-Stein Global Minimum Cut Certification, Paige-Saunders SYMMLQ Lanczos-LQ
// Symmetric Indefinite Error Minimization, and phi-Golden-Section + Kiefer-Fibonacci Tariff Minimization.
type Wave47AssuranceBundle struct {
	TarjanBridge  *tarjanbridge.TarjanBridgeReport
	KargerMinCut  *kargermincut.KargerMinCutReport
	SYMMLQ        *symmlq.SYMMLQReport
	GoldenSection *goldensection.GoldenSectionReport
	AllPassed     bool
}

// VerifyWave47Assurance executes all four Wave 47 verifiers across MVC.
func VerifyWave47Assurance(
	tjbSpec tarjanbridge.TarjanBridgeSpec,
	kmcSpec kargermincut.KargerMinCutSpec,
	slqSpec symmlq.SYMMLQSpec,
	gdsSpec goldensection.GoldenSectionSpec,
) (*Wave47AssuranceBundle, error) {
	tjbRep, err := tarjanbridge.CertifyTarjanBridgeResilience(tjbSpec)
	if err != nil {
		return nil, err
	}
	kmcRep, err := kargermincut.CertifyGlobalMinCut(kmcSpec)
	if err != nil {
		return nil, err
	}
	slqRep, err := symmlq.ScanSYMMLQ(slqSpec)
	if err != nil {
		return nil, err
	}
	gdsRep, err := goldensection.SolveGoldenSectionTariff(gdsSpec)
	if err != nil {
		return nil, err
	}
	return &Wave47AssuranceBundle{
		TarjanBridge:  tjbRep,
		KargerMinCut:  kmcRep,
		SYMMLQ:        slqRep,
		GoldenSection: gdsRep,
		AllPassed:     tjbRep.GateTarjanBridgeSafe && kmcRep.GateMinCutSafe && slqRep.GateSYMMLQSafe && gdsRep.GateGoldenSectionSafe,
	}, nil
}
