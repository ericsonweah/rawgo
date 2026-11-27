package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/ahocorasick"
	"github.com/ericsonweah/rawgo/primitives/aitken"
	"github.com/ericsonweah/rawgo/primitives/gcr"
	"github.com/ericsonweah/rawgo/primitives/splaytree"
)

// Wave55AssuranceBundle composes Aho-Corasick O(N+M+Z) Failure-Link Automaton Scanning,
// Sleator-Tarjan Self-Adjusting SplayTree Working-Set Caching, Eisenstat-Elman-Schultz
// GCR(m) A^T A-Orthogonal Solving, and Aitken Delta^2 & Wynn Epsilon-Table Tariff Acceleration.
type Wave55AssuranceBundle struct {
	AhoCorasick *ahocorasick.AhoCorasickReport
	SplayTree   *splaytree.SplayTreeReport
	GCR         *gcr.GCRReport
	Aitken      *aitken.AitkenReport
	AllPassed   bool
}

// VerifyWave55Assurance executes all four Wave 55 verifiers across MVC.
func VerifyWave55Assurance(
	ahcSpec ahocorasick.AhoCorasickSpec,
	splSpec splaytree.SplayTreeSpec,
	gcrSpec gcr.GCRSpec,
	aitSpec aitken.AitkenSpec,
) (*Wave55AssuranceBundle, error) {
	ahcRep, err := ahocorasick.CertifyAhoCorasick(ahcSpec)
	if err != nil {
		return nil, err
	}
	splRep, err := splaytree.CertifySplayTree(splSpec)
	if err != nil {
		return nil, err
	}
	gcrRep, err := gcr.ScanGCR(gcrSpec)
	if err != nil {
		return nil, err
	}
	aitRep, err := aitken.SolveAitkenTariff(aitSpec)
	if err != nil {
		return nil, err
	}
	return &Wave55AssuranceBundle{
		AhoCorasick: ahcRep,
		SplayTree:   splRep,
		GCR:         gcrRep,
		Aitken:      aitRep,
		AllPassed:   ahcRep.GateAhoCorasickSafe && splRep.GateSplaySafe && gcrRep.GateGCRSafe && aitRep.GateAitkenSafe,
	}, nil
}
