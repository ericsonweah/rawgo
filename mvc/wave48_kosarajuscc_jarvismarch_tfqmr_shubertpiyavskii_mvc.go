package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/jarvismarch"
	"github.com/ericsonweah/rawgo/primitives/kosarajuscc"
	"github.com/ericsonweah/rawgo/primitives/shubertpiyavskii"
	"github.com/ericsonweah/rawgo/primitives/tfqmr"
)

// Wave48AssuranceBundle composes Kosaraju-Sharir Two-Pass Transpose-DFS Strongly Connected Components
// & Condensation DAG Certification, Jarvis March O(nh) Gift-Wrapping Peering Hull Certification,
// Freund Transpose-Free Quasi-Minimal Residual (TFQMR) Non-Symmetric Bi-Lanczos Solving, and
// Shubert-Piyavskii Sawtooth Minorant Global Lipschitz Non-Convex Tariff Optimization.
type Wave48AssuranceBundle struct {
	KosarajuSCC      *kosarajuscc.KosarajuSCCReport
	JarvisMarch      *jarvismarch.JarvisMarchReport
	TFQMR            *tfqmr.TFQMRReport
	ShubertPiyavskii *shubertpiyavskii.ShubertPiyavskiiReport
	AllPassed        bool
}

// VerifyWave48Assurance executes all four Wave 48 verifiers across MVC.
func VerifyWave48Assurance(
	ksjSpec kosarajuscc.KosarajuSCCSpec,
	jvmSpec jarvismarch.JarvisMarchSpec,
	tfqSpec tfqmr.TFQMRSpec,
	shpSpec shubertpiyavskii.ShubertPiyavskiiSpec,
) (*Wave48AssuranceBundle, error) {
	ksjRep, err := kosarajuscc.CertifyKosarajuSCC(ksjSpec)
	if err != nil {
		return nil, err
	}
	jvmRep, err := jarvismarch.CertifyJarvisMarchHull(jvmSpec)
	if err != nil {
		return nil, err
	}
	tfqRep, err := tfqmr.ScanTFQMR(tfqSpec)
	if err != nil {
		return nil, err
	}
	shpRep, err := shubertpiyavskii.SolveShubertPiyavskii(shpSpec)
	if err != nil {
		return nil, err
	}
	return &Wave48AssuranceBundle{
		KosarajuSCC:      ksjRep,
		JarvisMarch:      jvmRep,
		TFQMR:            tfqRep,
		ShubertPiyavskii: shpRep,
		AllPassed:        ksjRep.GateKosarajuSafe && jvmRep.GateJarvisSafe && tfqRep.GateTFQMRSafe && shpRep.GateShubertSafe,
	}, nil
}
