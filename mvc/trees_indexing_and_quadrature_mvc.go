// Domain MVC Composition: Balanced/Dynamic Trees, Linear-Time Suffix/LCP Indexing & High-Order Numerical Quadrature.
package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/aatree"
	"github.com/ericsonweah/rawgo/primitives/ahocorasick"
	"github.com/ericsonweah/rawgo/primitives/aitken"
	"github.com/ericsonweah/rawgo/primitives/apostolico"
	"github.com/ericsonweah/rawgo/primitives/avltree"
	"github.com/ericsonweah/rawgo/primitives/barycentric"
	"github.com/ericsonweah/rawgo/primitives/bndm"
	"github.com/ericsonweah/rawgo/primitives/boyermoore"
	"github.com/ericsonweah/rawgo/primitives/bplustree"
	"github.com/ericsonweah/rawgo/primitives/clenshawcurtis"
	"github.com/ericsonweah/rawgo/primitives/colussi"
	"github.com/ericsonweah/rawgo/primitives/crochemoreperrin"
	"github.com/ericsonweah/rawgo/primitives/dc3skew"
	"github.com/ericsonweah/rawgo/primitives/duval"
	"github.com/ericsonweah/rawgo/primitives/eulertourtree"
	"github.com/ericsonweah/rawgo/primitives/fejer"
	"github.com/ericsonweah/rawgo/primitives/filonquad"
	"github.com/ericsonweah/rawgo/primitives/galilgiancarlo"
	"github.com/ericsonweah/rawgo/primitives/galilseiferas"
	"github.com/ericsonweah/rawgo/primitives/gausschebyshev"
	"github.com/ericsonweah/rawgo/primitives/gausshermite"
	"github.com/ericsonweah/rawgo/primitives/gaussjacobi"
	"github.com/ericsonweah/rawgo/primitives/gausskronrod"
	"github.com/ericsonweah/rawgo/primitives/gausslaguerre"
	"github.com/ericsonweah/rawgo/primitives/gausslobatto"
	"github.com/ericsonweah/rawgo/primitives/gaussradau"
	"github.com/ericsonweah/rawgo/primitives/gcr"
	"github.com/ericsonweah/rawgo/primitives/haoorlin"
	"github.com/ericsonweah/rawgo/primitives/heavyedgepath"
	"github.com/ericsonweah/rawgo/primitives/horspool"
	"github.com/ericsonweah/rawgo/primitives/inducedsa"
	"github.com/ericsonweah/rawgo/primitives/karkkainensanders"
	"github.com/ericsonweah/rawgo/primitives/kasai"
	"github.com/ericsonweah/rawgo/primitives/kmp"
	"github.com/ericsonweah/rawgo/primitives/larssonsadakane"
	"github.com/ericsonweah/rawgo/primitives/linkcuttree"
	"github.com/ericsonweah/rawgo/primitives/mainlorentz"
	"github.com/ericsonweah/rawgo/primitives/manbermyers"
	"github.com/ericsonweah/rawgo/primitives/nagamochi"
	"github.com/ericsonweah/rawgo/primitives/newtoncotes"
	"github.com/ericsonweah/rawgo/primitives/patriciatrie"
	"github.com/ericsonweah/rawgo/primitives/rabinkarp"
	"github.com/ericsonweah/rawgo/primitives/raita"
	"github.com/ericsonweah/rawgo/primitives/redblack"
	"github.com/ericsonweah/rawgo/primitives/romberg"
	"github.com/ericsonweah/rawgo/primitives/scapegoattree"
	"github.com/ericsonweah/rawgo/primitives/shiftor"
	"github.com/ericsonweah/rawgo/primitives/simonstrings"
	"github.com/ericsonweah/rawgo/primitives/simpsonquad"
	"github.com/ericsonweah/rawgo/primitives/skiplist"
	"github.com/ericsonweah/rawgo/primitives/splaytree"
	"github.com/ericsonweah/rawgo/primitives/suffixautomaton"
	"github.com/ericsonweah/rawgo/primitives/sundaysearch"
	"github.com/ericsonweah/rawgo/primitives/tanhsinh"
	"github.com/ericsonweah/rawgo/primitives/tarjanvishkin"
	"github.com/ericsonweah/rawgo/primitives/treap"
	"github.com/ericsonweah/rawgo/primitives/turbobm"
	"github.com/ericsonweah/rawgo/primitives/twoway"
	"github.com/ericsonweah/rawgo/primitives/ukkonenlcp"
	"github.com/ericsonweah/rawgo/primitives/wbtree"
	"github.com/ericsonweah/rawgo/primitives/zalgorithm"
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

// Wave57AssuranceBundle composes Karp-Rabin Modular Rolling-Hash & Las Vegas Stream Certification,
// Pugh Multi-Level SkipList Express-Lane Routing, Gusfield Linear-Time Z-Box [L,R] Telemetry
// Motif Scanning (450th RawGo Primitive), and Lyness Adaptive Simpson Burst-Tariff Quadrature.
type Wave57AssuranceBundle struct {
	RabinKarp   *rabinkarp.RabinKarpReport
	SkipList    *skiplist.SkipListReport
	ZAlgorithm  *zalgorithm.ZAlgorithmReport
	SimpsonQuad *simpsonquad.SimpsonQuadReport
	AllPassed   bool
}

// VerifyWave57Assurance executes all four Wave 57 verifiers across MVC.
func VerifyWave57Assurance(
	rkSpec rabinkarp.RabinKarpSpec,
	skSpec skiplist.SkipListSpec,
	zaSpec zalgorithm.ZAlgorithmSpec,
	sqSpec simpsonquad.SimpsonQuadSpec,
) (*Wave57AssuranceBundle, error) {
	rkRep, err := rabinkarp.CertifyRabinKarp(rkSpec)
	if err != nil {
		return nil, err
	}
	skRep, err := skiplist.CertifySkipList(skSpec)
	if err != nil {
		return nil, err
	}
	zaRep, err := zalgorithm.ScanZAlgorithm(zaSpec)
	if err != nil {
		return nil, err
	}
	sqRep, err := simpsonquad.SolveSimpsonQuad(sqSpec)
	if err != nil {
		return nil, err
	}
	return &Wave57AssuranceBundle{
		RabinKarp:   rkRep,
		SkipList:    skRep,
		ZAlgorithm:  zaRep,
		SimpsonQuad: sqRep,
		AllPassed:   rkRep.GateRabinKarpSafe && skRep.GateSkipListSafe && zaRep.GateZAlgorithmSafe && sqRep.GateSimpsonSafe,
	}, nil
}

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

// Wave59AssuranceBundle composes Sunday Quick-Search m+1 Next-Byte Stream Certification,
// Guibas-Sedgewick / CLRS Red-Black Strict Black-Height Routing, Crochemore-Perrin Critical
// Factorization Two-Way O(1)-Space Scanning, and Clenshaw-Curtis Spectral Quadrature.
type Wave59AssuranceBundle struct {
	SundaySearch   *sundaysearch.SundayReport
	RedBlack       *redblack.RedBlackReport
	TwoWay         *twoway.TwoWayReport
	ClenshawCurtis *clenshawcurtis.ClenshawCurtisReport
	AllPassed      bool
}

// VerifyWave59Assurance executes all four Wave 59 verifiers across MVC.
func VerifyWave59Assurance(
	sunSpec sundaysearch.SundaySpec,
	rbSpec redblack.RedBlackSpec,
	twSpec twoway.TwoWaySpec,
	ccSpec clenshawcurtis.ClenshawCurtisSpec,
) (*Wave59AssuranceBundle, error) {
	sunRep, err := sundaysearch.CertifySundaySearch(sunSpec)
	if err != nil {
		return nil, err
	}
	rbRep, err := redblack.CertifyRedBlack(rbSpec)
	if err != nil {
		return nil, err
	}
	twRep, err := twoway.ScanTwoWay(twSpec)
	if err != nil {
		return nil, err
	}
	ccRep, err := clenshawcurtis.SolveClenshawCurtis(ccSpec)
	if err != nil {
		return nil, err
	}
	return &Wave59AssuranceBundle{
		SundaySearch:   sunRep,
		RedBlack:       rbRep,
		TwoWay:         twRep,
		ClenshawCurtis: ccRep,
		AllPassed:      sunRep.GateSundaySafe && rbRep.GateRedBlackSafe && twRep.GateTwoWaySafe && ccRep.GateClenshawCurtisSafe,
	}, nil
}

// Wave60AssuranceBundle composes all four Wave 60 standalone RawGo primitives through public APIs.
type Wave60AssuranceBundle struct {
	ShiftOr      *shiftor.ShiftOrReport       `json:"shiftor"`
	PatriciaTrie *patriciatrie.PatriciaReport `json:"patriciatrie"`
	BPlusTree    *bplustree.BPlusReport       `json:"bplustree"`
	TanhSinh     *tanhsinh.TanhSinhReport     `json:"tanhsinh"`
	AllPassed    bool                         `json:"all_passed"`
}

// VerifyWave60Assurance executes all four Wave 60 mathematical certifiers in-process.
func VerifyWave60Assurance(
	soSpec shiftor.ShiftOrSpec,
	ptSpec patriciatrie.PatriciaSpec,
	bpSpec bplustree.BPlusSpec,
	tsSpec tanhsinh.TanhSinhSpec,
) (*Wave60AssuranceBundle, error) {
	soRep, err := shiftor.CertifyShiftOr(soSpec)
	if err != nil {
		return nil, err
	}
	ptRep, err := patriciatrie.CertifyPatriciaTrie(ptSpec)
	if err != nil {
		return nil, err
	}
	bpRep, err := bplustree.ScanBPlusTree(bpSpec)
	if err != nil {
		return nil, err
	}
	tsRep, err := tanhsinh.SolveTanhSinh(tsSpec)
	if err != nil {
		return nil, err
	}
	return &Wave60AssuranceBundle{
		ShiftOr:      soRep,
		PatriciaTrie: ptRep,
		BPlusTree:    bpRep,
		TanhSinh:     tsRep,
		AllPassed:    soRep.GateShiftOrSafe && ptRep.GatePatriciaSafe && bpRep.GateBPlusSafe && tsRep.GateTanhSinhSafe,
	}, nil
}

// Wave61AssuranceBundle composes all four Wave 61 standalone RawGo primitives through public APIs.
type Wave61AssuranceBundle struct {
	BNDM         *bndm.BNDMReport                 `json:"bndm"`
	AATree       *aatree.AATreeReport             `json:"aatree"`
	Kasai        *kasai.KasaiReport               `json:"kasai"`
	GaussLobatto *gausslobatto.GaussLobattoReport `json:"gausslobatto"`
	AllPassed    bool                             `json:"all_passed"`
}

// VerifyWave61Assurance executes all four Wave 61 mathematical certifiers in-process.
func VerifyWave61Assurance(
	bnSpec bndm.BNDMSpec,
	aaSpec aatree.AATreeSpec,
	ksSpec kasai.KasaiSpec,
	glSpec gausslobatto.GaussLobattoSpec,
) (*Wave61AssuranceBundle, error) {
	bnRep, err := bndm.CertifyBNDM(bnSpec)
	if err != nil {
		return nil, err
	}
	aaRep, err := aatree.CertifyAATree(aaSpec)
	if err != nil {
		return nil, err
	}
	ksRep, err := kasai.ScanKasaiLCP(ksSpec)
	if err != nil {
		return nil, err
	}
	glRep, err := gausslobatto.SolveGaussLobatto(glSpec)
	if err != nil {
		return nil, err
	}
	return &Wave61AssuranceBundle{
		BNDM:         bnRep,
		AATree:       aaRep,
		Kasai:        ksRep,
		GaussLobatto: glRep,
		AllPassed:    bnRep.GateBNDMSafe && aaRep.GateAATreeSafe && ksRep.GateKasaiSafe && glRep.GateGaussLobattoSafe,
	}, nil
}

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

// Wave65AssuranceBundle composes all four Wave 65 standalone RawGo primitives (480..483) through public APIs.
type Wave65AssuranceBundle struct {
	CrochemorePerrin *crochemoreperrin.CrochemorePerrinReport `json:"crochemoreperrin"`
	EulerTourTree    *eulertourtree.EulerTourReport           `json:"eulertourtree"`
	ManberMyers      *manbermyers.ManberMyersReport           `json:"manbermyers"`
	GaussHermite     *gausshermite.GaussHermiteReport         `json:"gausshermite"`
	AllPassed        bool                                     `json:"all_passed"`
}

// VerifyWave65Assurance executes all four Wave 65 mathematical certifiers in-process.
func VerifyWave65Assurance(
	cpSpec crochemoreperrin.CrochemorePerrinSpec,
	etSpec eulertourtree.EulerTourSpec,
	mmSpec manbermyers.ManberMyersSpec,
	ghSpec gausshermite.GaussHermiteSpec,
) (*Wave65AssuranceBundle, error) {
	cpRep, err := crochemoreperrin.CertifyCrochemorePerrin(cpSpec)
	if err != nil {
		return nil, err
	}
	etRep, err := eulertourtree.CertifyEulerTourTree(etSpec)
	if err != nil {
		return nil, err
	}
	mmRep, err := manbermyers.ScanManberMyers(mmSpec)
	if err != nil {
		return nil, err
	}
	ghRep, err := gausshermite.SolveGaussHermite(ghSpec)
	if err != nil {
		return nil, err
	}
	return &Wave65AssuranceBundle{
		CrochemorePerrin: cpRep,
		EulerTourTree:    etRep,
		ManberMyers:      mmRep,
		GaussHermite:     ghRep,
		AllPassed:        cpRep.GateCrochemorePerrinSafe && etRep.GateEulerTourSafe && mmRep.GateManberMyersSafe && ghRep.GateGaussHermiteSafe,
	}, nil
}

// Wave66AssuranceBundle composes all four Wave 66 standalone RawGo primitives (484..487) through public APIs.
type Wave66AssuranceBundle struct {
	SimonStrings      *simonstrings.SimonReport                  `json:"simonstrings"`
	HeavyEdgePath     *heavyedgepath.HeavyEdgeReport             `json:"heavyedgepath"`
	KarkkainenSanders *karkkainensanders.KarkkainenSandersReport `json:"karkkainensanders"`
	GaussJacobi       *gaussjacobi.GaussJacobiReport             `json:"gaussjacobi"`
	AllPassed         bool                                       `json:"all_passed"`
}

// VerifyWave66Assurance executes all four Wave 66 mathematical certifiers in-process.
func VerifyWave66Assurance(
	siSpec simonstrings.SimonSpec,
	heSpec heavyedgepath.HeavyEdgeSpec,
	ksSpec karkkainensanders.KarkkainenSandersSpec,
	gjSpec gaussjacobi.GaussJacobiSpec,
) (*Wave66AssuranceBundle, error) {
	siRep, err := simonstrings.CertifySimonStrings(siSpec)
	if err != nil {
		return nil, err
	}
	heRep, err := heavyedgepath.CertifyHeavyEdgePath(heSpec)
	if err != nil {
		return nil, err
	}
	ksRep, err := karkkainensanders.ScanKarkkainenSanders(ksSpec)
	if err != nil {
		return nil, err
	}
	gjRep, err := gaussjacobi.SolveGaussJacobi(gjSpec)
	if err != nil {
		return nil, err
	}
	return &Wave66AssuranceBundle{
		SimonStrings:      siRep,
		HeavyEdgePath:     heRep,
		KarkkainenSanders: ksRep,
		GaussJacobi:       gjRep,
		AllPassed:         siRep.GateSimonSafe && heRep.GateHeavyEdgeSafe && ksRep.GateKarkkainenSandersSafe && gjRep.GateGaussJacobiSafe,
	}, nil
}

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

// Wave68AssuranceBundle composes all four Wave 68 standalone RawGo primitives (492..495) through public APIs.
type Wave68AssuranceBundle struct {
	TurboBM   *turbobm.TurboBMReport     `json:"turbobm"`
	Nagamochi *nagamochi.NagamochiReport `json:"nagamochi"`
	Duval     *duval.DuvalReport         `json:"duval"`
	Fejer     *fejer.FejerReport         `json:"fejer"`
	AllPassed bool                       `json:"all_passed"`
}

// VerifyWave68Assurance executes all four Wave 68 mathematical certifiers in-process.
func VerifyWave68Assurance(
	tbmSpec turbobm.TurboBMSpec,
	nagSpec nagamochi.NagamochiSpec,
	duvSpec duval.DuvalSpec,
	fejSpec fejer.FejerSpec,
) (*Wave68AssuranceBundle, error) {
	tbmRep, err := turbobm.CertifyTurboBM(tbmSpec)
	if err != nil {
		return nil, err
	}
	nagRep, err := nagamochi.CertifyNagamochi(nagSpec)
	if err != nil {
		return nil, err
	}
	duvRep, err := duval.ScanDuval(duvSpec)
	if err != nil {
		return nil, err
	}
	fejRep, err := fejer.SolveFejer(fejSpec)
	if err != nil {
		return nil, err
	}
	return &Wave68AssuranceBundle{
		TurboBM:   tbmRep,
		Nagamochi: nagRep,
		Duval:     duvRep,
		Fejer:     fejRep,
		AllPassed: tbmRep.GateTurboBMSafe && nagRep.GateNagamochiSafe && duvRep.GateDuvalSafe && fejRep.GateFejerSafe,
	}, nil
}

// Wave69Milestone500Bundle composes all five Wave 69 standalone RawGo primitives (496..500)
// through their public APIs, crossing the historic 500-Primitive Milestone.
type Wave69Milestone500Bundle struct {
	MilestoneOrdinal int                            `json:"milestone_ordinal"`
	Raita            *raita.RaitaReport             `json:"raita"`
	HaoOrlin         *haoorlin.HaoOrlinReport       `json:"haoorlin"`
	MainLorentz      *mainlorentz.MainLorentzReport `json:"mainlorentz"`
	NewtonCotes      *newtoncotes.NewtonCotesReport `json:"newtoncotes"`
	Barycentric      *barycentric.BarycentricReport `json:"barycentric"`
	AllPassed        bool                           `json:"all_passed"`
}

// VerifyWave69Milestone500Assurance executes all five Wave 69 mathematical certifiers in-process.
func VerifyWave69Milestone500Assurance(
	rtaSpec raita.RaitaSpec,
	haoSpec haoorlin.HaoOrlinSpec,
	mlzSpec mainlorentz.MainLorentzSpec,
	nctSpec newtoncotes.NewtonCotesSpec,
	brcSpec barycentric.BarycentricSpec,
) (*Wave69Milestone500Bundle, error) {
	rtaRep, err := raita.CertifyRaita(rtaSpec)
	if err != nil {
		return nil, err
	}
	haoRep, err := haoorlin.CertifyHaoOrlin(haoSpec)
	if err != nil {
		return nil, err
	}
	mlzRep, err := mainlorentz.ScanMainLorentz(mlzSpec)
	if err != nil {
		return nil, err
	}
	nctRep, err := newtoncotes.SolveNewtonCotes(nctSpec)
	if err != nil {
		return nil, err
	}
	brcRep, err := barycentric.SolveBarycentric(brcSpec)
	if err != nil {
		return nil, err
	}
	return &Wave69Milestone500Bundle{
		MilestoneOrdinal: barycentric.MilestoneOrdinal,
		Raita:            rtaRep,
		HaoOrlin:         haoRep,
		MainLorentz:      mlzRep,
		NewtonCotes:      nctRep,
		Barycentric:      brcRep,
		AllPassed:        rtaRep.GateRaitaSafe && haoRep.GateHaoOrlinSafe && mlzRep.GateMainLorentzSafe && nctRep.GateNewtonCotesSafe && brcRep.GateBarycentricSafe,
	}, nil
}
