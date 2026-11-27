package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/boyermoore"
	"github.com/ericsonweah/rawgo/primitives/kmp"
	"github.com/ericsonweah/rawgo/primitives/romberg"
	"github.com/ericsonweah/rawgo/primitives/treap"
)

// Wave56AssuranceBundle composes Knuth-Morris-Pratt O(N+M) Prefix-Border Frame Certification,
// Seidel-Aragon Randomized Treap Split/Merge Heap-BST Routing, Boyer-Moore Sublinear
// Bad-Character/Good-Suffix Anomaly Scanning, and Romberg Neville-Richardson SLA Quadrature.
type Wave56AssuranceBundle struct {
	KMP        *kmp.KMPReport
	Treap      *treap.TreapReport
	BoyerMoore *boyermoore.BoyerMooreReport
	Romberg    *romberg.RombergReport
	AllPassed  bool
}

// VerifyWave56Assurance executes all four Wave 56 verifiers across MVC.
func VerifyWave56Assurance(
	kmpSpec kmp.KMPSpec,
	trpSpec treap.TreapSpec,
	bmrSpec boyermoore.BoyerMooreSpec,
	rmbSpec romberg.RombergSpec,
) (*Wave56AssuranceBundle, error) {
	kmpRep, err := kmp.CertifyKMP(kmpSpec)
	if err != nil {
		return nil, err
	}
	trpRep, err := treap.CertifyTreap(trpSpec)
	if err != nil {
		return nil, err
	}
	bmrRep, err := boyermoore.ScanBoyerMoore(bmrSpec)
	if err != nil {
		return nil, err
	}
	rmbRep, err := romberg.SolveRombergTariff(rmbSpec)
	if err != nil {
		return nil, err
	}
	return &Wave56AssuranceBundle{
		KMP:        kmpRep,
		Treap:      trpRep,
		BoyerMoore: bmrRep,
		Romberg:    rmbRep,
		AllPassed:  kmpRep.GateKMPSafe && trpRep.GateTreapSafe && bmrRep.GateBoyerMooreSafe && rmbRep.GateRombergSafe,
	}, nil
}
