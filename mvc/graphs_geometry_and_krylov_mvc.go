// Domain MVC Composition: Graph Connectivity, Computational Geometry, Krylov Subspace Solvers & Superlinear Root-Finding.
package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/bicg"
	"github.com/ericsonweah/rawgo/primitives/biconnected"
	"github.com/ericsonweah/rawgo/primitives/cgs"
	"github.com/ericsonweah/rawgo/primitives/chanhull"
	"github.com/ericsonweah/rawgo/primitives/dekkerroot"
	"github.com/ericsonweah/rawgo/primitives/dialshortest"
	"github.com/ericsonweah/rawgo/primitives/edmondsbranching"
	"github.com/ericsonweah/rawgo/primitives/eulerian"
	"github.com/ericsonweah/rawgo/primitives/floydcycle"
	"github.com/ericsonweah/rawgo/primitives/gabowscc"
	"github.com/ericsonweah/rawgo/primitives/goldensection"
	"github.com/ericsonweah/rawgo/primitives/halleyroot"
	"github.com/ericsonweah/rawgo/primitives/idrs"
	"github.com/ericsonweah/rawgo/primitives/illinoisroot"
	"github.com/ericsonweah/rawgo/primitives/jarvismarch"
	"github.com/ericsonweah/rawgo/primitives/kargermincut"
	"github.com/ericsonweah/rawgo/primitives/kirkpatrickseidel"
	"github.com/ericsonweah/rawgo/primitives/kosarajuscc"
	"github.com/ericsonweah/rawgo/primitives/lsmr"
	"github.com/ericsonweah/rawgo/primitives/lsqr"
	"github.com/ericsonweah/rawgo/primitives/monotonechain"
	"github.com/ericsonweah/rawgo/primitives/mullerroot"
	"github.com/ericsonweah/rawgo/primitives/qmr"
	"github.com/ericsonweah/rawgo/primitives/quickhull"
	"github.com/ericsonweah/rawgo/primitives/ridderroot"
	"github.com/ericsonweah/rawgo/primitives/shubertpiyavskii"
	"github.com/ericsonweah/rawgo/primitives/spfa"
	"github.com/ericsonweah/rawgo/primitives/steffensen"
	"github.com/ericsonweah/rawgo/primitives/symmlq"
	"github.com/ericsonweah/rawgo/primitives/tarjanbridge"
	"github.com/ericsonweah/rawgo/primitives/tarjanlca"
	"github.com/ericsonweah/rawgo/primitives/tfqmr"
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

// Wave49AssuranceBundle composes Chu-Liu / Edmonds Directed Minimum Spanning Arborescence
// Certification, Andrew's O(n log n) Lower/Upper Monotone Chain & Minkowski Support Certification,
// Sonneveld Conjugate Gradient Squared (CGS) Polynomial-Squaring Non-Symmetric Solving, and
// Muller's Three-Point Quadratic Parabolic Interpolation Equilibrium Tariff Solving.
type Wave49AssuranceBundle struct {
	EdmondsBranching *edmondsbranching.EdmondsBranchingReport
	MonotoneChain    *monotonechain.MonotoneChainReport
	CGS              *cgs.CGSReport
	MullerRoot       *mullerroot.MullerRootReport
	AllPassed        bool
}

// VerifyWave49Assurance executes all four Wave 49 verifiers across MVC.
func VerifyWave49Assurance(
	edbSpec edmondsbranching.EdmondsBranchingSpec,
	mchSpec monotonechain.MonotoneChainSpec,
	cgsSpec cgs.CGSSpec,
	mlrSpec mullerroot.MullerRootSpec,
) (*Wave49AssuranceBundle, error) {
	edbRep, err := edmondsbranching.CertifyEdmondsBranching(edbSpec)
	if err != nil {
		return nil, err
	}
	mchRep, err := monotonechain.CertifyMonotoneChainEnvelope(mchSpec)
	if err != nil {
		return nil, err
	}
	cgsRep, err := cgs.ScanCGS(cgsSpec)
	if err != nil {
		return nil, err
	}
	mlrRep, err := mullerroot.SolveMullerRootTariff(mlrSpec)
	if err != nil {
		return nil, err
	}
	return &Wave49AssuranceBundle{
		EdmondsBranching: edbRep,
		MonotoneChain:    mchRep,
		CGS:              cgsRep,
		MullerRoot:       mlrRep,
		AllPassed:        edbRep.GateEdmondsBranchingSafe && mchRep.GateMonotoneChainSafe && cgsRep.GateCGSSafe && mlrRep.GateMullerSafe,
	}, nil
}

// Wave50AssuranceBundle composes Gabow Path-Based Two-Stack O(V + E) Strongly Connected
// Components Certification, Timothy Chan's Optimal O(n log h) Shattered-Subhull Peering
// Envelope Certification, Freund-Nachtigal Two-Sided Bi-Lanczos QMR Solving, and Halley's
// Cubic-Order (p = 3) Rational Hyperbolic-Tangent Tariff Optimization.
type Wave50AssuranceBundle struct {
	GabowSCC   *gabowscc.GabowSCCReport
	ChanHull   *chanhull.ChanHullReport
	QMR        *qmr.QMRReport
	HalleyRoot *halleyroot.HalleyRootReport
	AllPassed  bool
}

// VerifyWave50Assurance executes all four Wave 50 verifiers across MVC.
func VerifyWave50Assurance(
	gbwSpec gabowscc.GabowSCCSpec,
	chnSpec chanhull.ChanHullSpec,
	qmrSpec qmr.QMRSpec,
	hlySpec halleyroot.HalleyRootSpec,
) (*Wave50AssuranceBundle, error) {
	gbwRep, err := gabowscc.CertifyGabowSCC(gbwSpec)
	if err != nil {
		return nil, err
	}
	chnRep, err := chanhull.CertifyChanHull(chnSpec)
	if err != nil {
		return nil, err
	}
	qmrRep, err := qmr.ScanQMR(qmrSpec)
	if err != nil {
		return nil, err
	}
	hlyRep, err := halleyroot.SolveHalleyRootTariff(hlySpec)
	if err != nil {
		return nil, err
	}
	return &Wave50AssuranceBundle{
		GabowSCC:   gbwRep,
		ChanHull:   chnRep,
		QMR:        qmrRep,
		HalleyRoot: hlyRep,
		AllPassed:  gbwRep.GateGabowSCCSafe && chnRep.GateChanHullSafe && qmrRep.GateQMRSafe && hlyRep.GateHalleySafe,
	}, nil
}

// Wave51AssuranceBundle composes Tarjan's Offline Disjoint-Set Union-Find O((V + Q) alpha(V))
// LCA & Blast-Radius Certification, Kirkpatrick-Seidel "Marriage-Before-Conquest" O(n log h)
// Bridge Hull Certification, Sonneveld-van Gijzen Induced Dimension Reduction IDR(s) Solving,
// and Ridders' Exponential-Factor False-Position (p = sqrt(2)) Tariff Optimization.
type Wave51AssuranceBundle struct {
	TarjanLCA         *tarjanlca.TarjanLCAReport
	KirkpatrickSeidel *kirkpatrickseidel.KirkpatrickSeidelReport
	IDRS              *idrs.IDRSReport
	RidderRoot        *ridderroot.RidderRootReport
	AllPassed         bool
}

// VerifyWave51Assurance executes all four Wave 51 verifiers across MVC.
func VerifyWave51Assurance(
	tlcaSpec tarjanlca.TarjanLCASpec,
	ksSpec kirkpatrickseidel.KirkpatrickSeidelSpec,
	idrsSpec idrs.IDRSSpec,
	rdrSpec ridderroot.RidderRootSpec,
) (*Wave51AssuranceBundle, error) {
	tlcaRep, err := tarjanlca.CertifyTarjanLCA(tlcaSpec)
	if err != nil {
		return nil, err
	}
	ksRep, err := kirkpatrickseidel.CertifyKirkpatrickSeidel(ksSpec)
	if err != nil {
		return nil, err
	}
	idrsRep, err := idrs.ScanIDRS(idrsSpec)
	if err != nil {
		return nil, err
	}
	rdrRep, err := ridderroot.SolveRidderRootTariff(rdrSpec)
	if err != nil {
		return nil, err
	}
	return &Wave51AssuranceBundle{
		TarjanLCA:         tlcaRep,
		KirkpatrickSeidel: ksRep,
		IDRS:              idrsRep,
		RidderRoot:        rdrRep,
		AllPassed:         tlcaRep.GateTarjanLCASafe && ksRep.GateKSBridgeSafe && idrsRep.GateIDRSSafe && rdrRep.GateRiddersSafe,
	}, nil
}

// Wave52AssuranceBundle composes Hopcroft-Tarjan O(V + E) Edge-Stack Biconnected Components
// & Articulation Cut-Vertex Certification, Barber-Dobkin-Huhdanpaa Quickhull Farthest-Apex
// Peering Envelope Certification, Fletcher's Dual-Tridiagonal Biconjugate Gradient (BiCG)
// Solving, and Dekker's Contrapoint Secant-Bisection Tariff Optimization.
type Wave52AssuranceBundle struct {
	Biconnected *biconnected.BiconnectedReport
	Quickhull   *quickhull.QuickhullReport
	BiCG        *bicg.BiCGReport
	DekkerRoot  *dekkerroot.DekkerRootReport
	AllPassed   bool
}

// VerifyWave52Assurance executes all four Wave 52 verifiers across MVC.
func VerifyWave52Assurance(
	bccSpec biconnected.BiconnectedSpec,
	qhSpec quickhull.QuickhullSpec,
	bicgSpec bicg.BiCGSpec,
	dkrSpec dekkerroot.DekkerRootSpec,
) (*Wave52AssuranceBundle, error) {
	bccRep, err := biconnected.CertifyBiconnected(bccSpec)
	if err != nil {
		return nil, err
	}
	qhRep, err := quickhull.CertifyQuickhull(qhSpec)
	if err != nil {
		return nil, err
	}
	bicgRep, err := bicg.ScanBiCG(bicgSpec)
	if err != nil {
		return nil, err
	}
	dkrRep, err := dekkerroot.SolveDekkerRootTariff(dkrSpec)
	if err != nil {
		return nil, err
	}
	return &Wave52AssuranceBundle{
		Biconnected: bccRep,
		Quickhull:   qhRep,
		BiCG:        bicgRep,
		DekkerRoot:  dkrRep,
		AllPassed:   bccRep.GateBiconnectedSafe && qhRep.GateQuickhullSafe && bicgRep.GateBiCGSafe && dkrRep.GateDekkerSafe,
	}, nil
}

// Wave53AssuranceBundle composes Hierholzer O(E) Directed/Undirected Eulerian Circuit
// & Trail Ring-Sweep Certification, Duan's SPFA SLF/LLL Queue & Negative-Cycle Peering
// Certification, Paige-Saunders Golub-Kahan Bidiagonalization LSQR Damped Least-Squares
// Solving, and Steffensen Derivative-Free Aitken-Delta^2 Quadratic Tariff Optimization.
type Wave53AssuranceBundle struct {
	Eulerian   *eulerian.EulerianReport
	SPFA       *spfa.SPFAReport
	LSQR       *lsqr.LSQRReport
	Steffensen *steffensen.SteffensenReport
	AllPassed  bool
}

// VerifyWave53Assurance executes all four Wave 53 verifiers across MVC.
func VerifyWave53Assurance(
	eulSpec eulerian.EulerianSpec,
	spfaSpec spfa.SPFASpec,
	lsqrSpec lsqr.LSQRSpec,
	stfSpec steffensen.SteffensenSpec,
) (*Wave53AssuranceBundle, error) {
	eulRep, err := eulerian.CertifyEulerian(eulSpec)
	if err != nil {
		return nil, err
	}
	spfaRep, err := spfa.CertifySPFA(spfaSpec)
	if err != nil {
		return nil, err
	}
	lsqrRep, err := lsqr.ScanLSQR(lsqrSpec)
	if err != nil {
		return nil, err
	}
	stfRep, err := steffensen.SolveSteffensenTariff(stfSpec)
	if err != nil {
		return nil, err
	}
	return &Wave53AssuranceBundle{
		Eulerian:   eulRep,
		SPFA:       spfaRep,
		LSQR:       lsqrRep,
		Steffensen: stfRep,
		AllPassed:  eulRep.GateEulerianSafe && spfaRep.GateSPFASafe && lsqrRep.GateLSQRSafe && stfRep.GateSteffensenSafe,
	}, nil
}

// Wave54AssuranceBundle composes Brent-Floyd O(1)-Space State-Machine Cycle Certification,
// Dial's O(V + E + C) Modulo-Bucket Shortest-Path Routing, Fong-Saunders Golub-Kahan LSMR
// Monotone Normal-Equation Solving, and Dowell-Jarratt Illinois 1/2-Retention Tariff Clearing.
type Wave54AssuranceBundle struct {
	FloydCycle   *floydcycle.FloydCycleReport
	DialShortest *dialshortest.DialShortestReport
	LSMR         *lsmr.LSMRReport
	IllinoisRoot *illinoisroot.IllinoisRootReport
	AllPassed    bool
}

// VerifyWave54Assurance executes all four Wave 54 verifiers across MVC.
func VerifyWave54Assurance(
	flcSpec floydcycle.FloydCycleSpec,
	dlbSpec dialshortest.DialShortestSpec,
	lsmrSpec lsmr.LSMRSpec,
	ilrSpec illinoisroot.IllinoisRootSpec,
) (*Wave54AssuranceBundle, error) {
	flcRep, err := floydcycle.CertifyFloydCycle(flcSpec)
	if err != nil {
		return nil, err
	}
	dlbRep, err := dialshortest.CertifyDialShortest(dlbSpec)
	if err != nil {
		return nil, err
	}
	lsmrRep, err := lsmr.ScanLSMR(lsmrSpec)
	if err != nil {
		return nil, err
	}
	ilrRep, err := illinoisroot.SolveIllinoisRootTariff(ilrSpec)
	if err != nil {
		return nil, err
	}
	return &Wave54AssuranceBundle{
		FloydCycle:   flcRep,
		DialShortest: dlbRep,
		LSMR:         lsmrRep,
		IllinoisRoot: ilrRep,
		AllPassed:    flcRep.GateFloydCycleSafe && dlbRep.GateDialSafe && lsmrRep.GateLSMRSafe && ilrRep.GateIllinoisSafe,
	}, nil
}
