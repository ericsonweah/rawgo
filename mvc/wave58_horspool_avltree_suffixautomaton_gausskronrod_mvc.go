package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/avltree"
	"github.com/ericsonweah/rawgo/primitives/gausskronrod"
	"github.com/ericsonweah/rawgo/primitives/horspool"
	"github.com/ericsonweah/rawgo/primitives/suffixautomaton"
)

// Wave58AssuranceBundle composes Boyer-Moore-Horspool Last-Byte Shift Stream Certification,
// Adelson-Velsky & Landis Strict Height-Balanced AVL Routing, Blumer-Crochemore Online
// Suffix Automaton (DAWG) Substring Indexing, and Nested G7-K15 Gauss-Kronrod Quadrature.
type Wave58AssuranceBundle struct {
	Horspool        *horspool.HorspoolReport
	AVLTree         *avltree.AVLTreeReport
	SuffixAutomaton *suffixautomaton.SuffixAutomatonReport
	GaussKronrod    *gausskronrod.GaussKronrodReport
	AllPassed       bool
}

// VerifyWave58Assurance executes all four Wave 58 verifiers across MVC.
func VerifyWave58Assurance(
	hpSpec horspool.HorspoolSpec,
	avlSpec avltree.AVLTreeSpec,
	samSpec suffixautomaton.SuffixAutomatonSpec,
	gkSpec gausskronrod.GaussKronrodSpec,
) (*Wave58AssuranceBundle, error) {
	hpRep, err := horspool.CertifyHorspool(hpSpec)
	if err != nil {
		return nil, err
	}
	avlRep, err := avltree.CertifyAVLTree(avlSpec)
	if err != nil {
		return nil, err
	}
	samRep, err := suffixautomaton.ScanSuffixAutomaton(samSpec)
	if err != nil {
		return nil, err
	}
	gkRep, err := gausskronrod.SolveGaussKronrod(gkSpec)
	if err != nil {
		return nil, err
	}
	return &Wave58AssuranceBundle{
		Horspool:        hpRep,
		AVLTree:         avlRep,
		SuffixAutomaton: samRep,
		GaussKronrod:    gkRep,
		AllPassed:       hpRep.GateHorspoolSafe && avlRep.GateAVLSafe && samRep.GateSAMSafe && gkRep.GateGaussKronrodSafe,
	}, nil
}
