// Domain MVC Composition: Mathematical Optimization, Decomposition, Interior-Point, Bandits, Matching & Matrix Factorizations.
package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/admmconvex"
	"github.com/ericsonweah/rawgo/primitives/astar"
	"github.com/ericsonweah/rawgo/primitives/aumanncep"
	"github.com/ericsonweah/rawgo/primitives/bellmanford"
	"github.com/ericsonweah/rawgo/primitives/bendersdecomp"
	"github.com/ericsonweah/rawgo/primitives/birkhoffvon"
	"github.com/ericsonweah/rawgo/primitives/boruvka"
	"github.com/ericsonweah/rawgo/primitives/branchbound"
	"github.com/ericsonweah/rawgo/primitives/brent"
	"github.com/ericsonweah/rawgo/primitives/cholesky"
	"github.com/ericsonweah/rawgo/primitives/conjugategrad"
	"github.com/ericsonweah/rawgo/primitives/conjugateresidual"
	"github.com/ericsonweah/rawgo/primitives/dantzigwolfe"
	"github.com/ericsonweah/rawgo/primitives/dijkstra"
	"github.com/ericsonweah/rawgo/primitives/dualaveraging"
	"github.com/ericsonweah/rawgo/primitives/edmondsblossom"
	"github.com/ericsonweah/rawgo/primitives/edmondskarp"
	"github.com/ericsonweah/rawgo/primitives/ellipsoid"
	"github.com/ericsonweah/rawgo/primitives/floydwarshall"
	"github.com/ericsonweah/rawgo/primitives/fordfulkerson"
	"github.com/ericsonweah/rawgo/primitives/frankwolfelp"
	"github.com/ericsonweah/rawgo/primitives/gittinsindex"
	"github.com/ericsonweah/rawgo/primitives/gmres"
	"github.com/ericsonweah/rawgo/primitives/gomorycut"
	"github.com/ericsonweah/rawgo/primitives/grahamscan"
	"github.com/ericsonweah/rawgo/primitives/hungarian"
	"github.com/ericsonweah/rawgo/primitives/isotonicreg"
	"github.com/ericsonweah/rawgo/primitives/johnsonsapsp"
	"github.com/ericsonweah/rawgo/primitives/kaczmarz"
	"github.com/ericsonweah/rawgo/primitives/kalmanukf"
	"github.com/ericsonweah/rawgo/primitives/karmarkar"
	"github.com/ericsonweah/rawgo/primitives/kellycriterion"
	"github.com/ericsonweah/rawgo/primitives/kruskal"
	"github.com/ericsonweah/rawgo/primitives/kuhnmunkres"
	"github.com/ericsonweah/rawgo/primitives/lagrangiandual"
	"github.com/ericsonweah/rawgo/primitives/levinson"
	"github.com/ericsonweah/rawgo/primitives/minres"
	"github.com/ericsonweah/rawgo/primitives/neldermead"
	"github.com/ericsonweah/rawgo/primitives/pagerank"
	"github.com/ericsonweah/rawgo/primitives/pontryagin"
	"github.com/ericsonweah/rawgo/primitives/prim"
	"github.com/ericsonweah/rawgo/primitives/proximalgrad"
	"github.com/ericsonweah/rawgo/primitives/qrhouseholder"
	"github.com/ericsonweah/rawgo/primitives/simplex"
	"github.com/ericsonweah/rawgo/primitives/sinkhornbary"
	"github.com/ericsonweah/rawgo/primitives/sinkhornknopp"
	"github.com/ericsonweah/rawgo/primitives/steinvariational"
	"github.com/ericsonweah/rawgo/primitives/subgradient"
	"github.com/ericsonweah/rawgo/primitives/tarjanscc"
	"github.com/ericsonweah/rawgo/primitives/thompsonsamp"
	"github.com/ericsonweah/rawgo/primitives/viterbihmm"
	"github.com/ericsonweah/rawgo/primitives/waldsequential"
)

// Wave34AssuranceBundle composes Dantzig-Wolfe Column Generation Packing,
// Aumann Correlated Equilibrium & Swap-Regret Traffic Coordination,
// Fractional Kelly Doob-Supermartingale Spot Portfolio Allocation, and
// Cuturi Entropic Sinkhorn Wasserstein Barycenter Telemetry Aggregation via standalone public APIs.
type Wave34AssuranceBundle struct {
	DantzigWolfe *dantzigwolfe.DantzigWolfeReport
	AumannCEP    *aumanncep.AumannCEPReport
	Kelly        *kellycriterion.KellyCriterionReport
	SinkhornBary *sinkhornbary.SinkhornBaryReport
	AllPassed    bool
}

// VerifyWave34Assurance executes all four Wave 34 verifiers across MVC.
func VerifyWave34Assurance(
	dwSpec dantzigwolfe.DantzigWolfeSpec,
	cepSpec aumanncep.AumannCEPSpec,
	klySpec kellycriterion.KellyCriterionSpec,
	skbSpec sinkhornbary.SinkhornBarySpec,
) (*Wave34AssuranceBundle, error) {
	dwRep, err := dantzigwolfe.OptimizeDantzigWolfePacking(dwSpec)
	if err != nil {
		return nil, err
	}
	cepRep, err := aumanncep.CoordinateAumannEquilibrium(cepSpec)
	if err != nil {
		return nil, err
	}
	klyRep, err := kellycriterion.OptimizeKellyPortfolio(klySpec)
	if err != nil {
		return nil, err
	}
	skbRep, err := sinkhornbary.ComputeWassersteinBarycenter(skbSpec)
	if err != nil {
		return nil, err
	}
	return &Wave34AssuranceBundle{
		DantzigWolfe: dwRep,
		AumannCEP:    cepRep,
		Kelly:        klyRep,
		SinkhornBary: skbRep,
		AllPassed:    dwRep.GateSafe && cepRep.GateHealthy && klyRep.GateStable && skbRep.GateHealthy,
	}, nil
}

// Wave35AssuranceBundle composes Land-Doig Branch-and-Bound 0-1 MILP Placement,
// Pontryagin Maximum Principle TPBVP Burst Autoscaling,
// Stein Variational Gradient Descent (SVGD) RKHS Fleet Risk Posteriors, and
// Viterbi Max-Sum & Forward-Backward Latent Regime Decoding via standalone public APIs.
type Wave35AssuranceBundle struct {
	BranchBound      *branchbound.BranchBoundReport
	Pontryagin       *pontryagin.PontryaginReport
	SteinVariational *steinvariational.SteinVariationalReport
	ViterbiHMM       *viterbihmm.ViterbiHMMReport
	AllPassed        bool
}

// VerifyWave35Assurance executes all four Wave 35 verifiers across MVC.
func VerifyWave35Assurance(
	bnbSpec branchbound.BranchBoundSpec,
	pmpSpec pontryagin.PontryaginSpec,
	svgSpec steinvariational.SteinVariationalSpec,
	vhmSpec viterbihmm.ViterbiHMMSpec,
) (*Wave35AssuranceBundle, error) {
	bnbRep, err := branchbound.SolveBranchBoundMILP(bnbSpec)
	if err != nil {
		return nil, err
	}
	pmpRep, err := pontryagin.SynthesizePontryaginAutoscaler(pmpSpec)
	if err != nil {
		return nil, err
	}
	svgRep, err := steinvariational.RunSteinVariationalPosterior(svgSpec)
	if err != nil {
		return nil, err
	}
	vhmRep, err := viterbihmm.DecodeViterbiHMM(vhmSpec)
	if err != nil {
		return nil, err
	}
	return &Wave35AssuranceBundle{
		BranchBound:      bnbRep,
		Pontryagin:       pmpRep,
		SteinVariational: svgRep,
		ViterbiHMM:       vhmRep,
		AllPassed:        bnbRep.GateSafe && pmpRep.GateSafe && svgRep.GateStable && vhmRep.GateHealthy,
	}, nil
}

// Wave36AssuranceBundle composes Gittins/Whittle Restless Bandit Canary Scheduling,
// Birkhoff-von Neumann Doubly-Stochastic Switch Decomposition,
// Wald Sequential Probability Ratio Test (SPRT) Canary Gating, and
// Unscented Kalman Filter (UKF) Sigma-Point Spend Estimation via standalone public APIs.
type Wave36AssuranceBundle struct {
	GittinsIndex   *gittinsindex.GittinsIndexReport
	BirkhoffVon    *birkhoffvon.BirkhoffSwitchReport
	WaldSequential *waldsequential.WaldSPRTReport
	KalmanUKF      *kalmanukf.KalmanUKFReport
	AllPassed      bool
}

// VerifyWave36Assurance executes all four Wave 36 verifiers across MVC.
func VerifyWave36Assurance(
	gitSpec gittinsindex.GittinsIndexSpec,
	bvnSpec birkhoffvon.BirkhoffSwitchSpec,
	wldSpec waldsequential.WaldSPRTSpec,
	ukfSpec kalmanukf.KalmanUKFSpec,
) (*Wave36AssuranceBundle, error) {
	gitRep, err := gittinsindex.ComputeGittinsBanditSchedule(gitSpec)
	if err != nil {
		return nil, err
	}
	bvnRep, err := birkhoffvon.DecomposeBirkhoffSwitch(bvnSpec)
	if err != nil {
		return nil, err
	}
	wldRep, err := waldsequential.EvaluateWaldSPRT(wldSpec)
	if err != nil {
		return nil, err
	}
	ukfRep, err := kalmanukf.RunKalmanUKFEstimator(ukfSpec)
	if err != nil {
		return nil, err
	}
	return &Wave36AssuranceBundle{
		GittinsIndex:   gitRep,
		BirkhoffVon:    bvnRep,
		WaldSequential: wldRep,
		KalmanUKF:      ukfRep,
		AllPassed:      gitRep.GateOptimal && bvnRep.GateConflictFree && wldRep.GateHealthy && ukfRep.GateSolvent,
	}, nil
}

// Wave37AssuranceBundle composes Kuhn-Munkres Hungarian Primal-Dual Assignment,
// Lagrangian Dual Multi-Region Capacity Decomposition,
// Pool-Adjacent-Violators (PAVA) Isotonic Calibration, and
// Thompson Sampling Conjugate-Posterior Spot Allocation via standalone public APIs.
type Wave37AssuranceBundle struct {
	Hungarian      *hungarian.HungarianReport
	LagrangianDual *lagrangiandual.LagrangianDualReport
	IsotonicReg    *isotonicreg.IsotonicRegReport
	ThompsonSamp   *thompsonsamp.ThompsonSampReport
	AllPassed      bool
}

// VerifyWave37Assurance executes all four Wave 37 verifiers across MVC.
func VerifyWave37Assurance(
	hngSpec hungarian.HungarianSpec,
	lgdSpec lagrangiandual.LagrangianDualSpec,
	isoSpec isotonicreg.IsotonicRegSpec,
	thsSpec thompsonsamp.ThompsonSampSpec,
) (*Wave37AssuranceBundle, error) {
	hngRep, err := hungarian.SolveHungarianAssignment(hngSpec)
	if err != nil {
		return nil, err
	}
	lgdRep, err := lagrangiandual.SolveLagrangianDual(lgdSpec)
	if err != nil {
		return nil, err
	}
	isoRep, err := isotonicreg.CalibrateIsotonicPAVA(isoSpec)
	if err != nil {
		return nil, err
	}
	thsRep, err := thompsonsamp.AllocateThompsonSpotBandit(thsSpec)
	if err != nil {
		return nil, err
	}
	return &Wave37AssuranceBundle{
		Hungarian:      hngRep,
		LagrangianDual: lgdRep,
		IsotonicReg:    isoRep,
		ThompsonSamp:   thsRep,
		AllPassed:      hngRep.GateSafe && lgdRep.GateFeasible && isoRep.GateHealthy && thsRep.GateSolvent,
	}, nil
}

// Wave38AssuranceBundle composes Alternating Direction Method of Multipliers (ADMM),
// Edmonds-Karp & Dinic Maximum-Flow / Minimum-Cut Certification,
// Two-Stage Stochastic Benders Decomposition, and
// Xiao-Nesterov Regularized Primal-Dual Averaging via standalone public APIs.
type Wave38AssuranceBundle struct {
	ADMMConvex    *admmconvex.ADMMConvexReport
	EdmondsKarp   *edmondskarp.EdmondsKarpReport
	BendersDecomp *bendersdecomp.BendersDecompReport
	DualAveraging *dualaveraging.DualAveragingReport
	AllPassed     bool
}

// VerifyWave38Assurance executes all four Wave 38 verifiers across MVC.
func VerifyWave38Assurance(
	admSpec admmconvex.ADMMConvexSpec,
	ekfSpec edmondskarp.EdmondsKarpSpec,
	bndSpec bendersdecomp.BendersDecompSpec,
	davSpec dualaveraging.DualAveragingSpec,
) (*Wave38AssuranceBundle, error) {
	admRep, err := admmconvex.SolveADMMConvex(admSpec)
	if err != nil {
		return nil, err
	}
	ekfRep, err := edmondskarp.CertifyEdmondsKarpMaxFlow(ekfSpec)
	if err != nil {
		return nil, err
	}
	bndRep, err := bendersdecomp.PlanBendersFailover(bndSpec)
	if err != nil {
		return nil, err
	}
	davRep, err := dualaveraging.OptimizeDualAveraging(davSpec)
	if err != nil {
		return nil, err
	}
	return &Wave38AssuranceBundle{
		ADMMConvex:    admRep,
		EdmondsKarp:   ekfRep,
		BendersDecomp: bndRep,
		DualAveraging: davRep,
		AllPassed:     admRep.GateSafe && ekfRep.GatePassable && bndRep.GateResilient && davRep.GateSolvent,
	}, nil
}

// Wave39AssuranceBundle composes Bellman-Ford-Tarjan Negative-Cycle Detection,
// Tarjan O(V+E) Strongly Connected Components & 2-SAT Condensation,
// Khachiyan-Shor Deep-Cut Ellipsoid Feasibility, and
// Extended Motzkin-Kaczmarz Telemetry Tomography via standalone public APIs.
type Wave39AssuranceBundle struct {
	BellmanFord *bellmanford.BellmanFordReport
	TarjanSCC   *tarjanscc.TarjanSCCReport
	Ellipsoid   *ellipsoid.EllipsoidReport
	Kaczmarz    *kaczmarz.KaczmarzReport
	AllPassed   bool
}

// VerifyWave39Assurance executes all four Wave 39 verifiers across MVC.
func VerifyWave39Assurance(
	bmfSpec bellmanford.BellmanFordSpec,
	tscSpec tarjanscc.TarjanSCCSpec,
	elpSpec ellipsoid.EllipsoidSpec,
	kczSpec kaczmarz.KaczmarzSpec,
) (*Wave39AssuranceBundle, error) {
	bmfRep, err := bellmanford.DetectBellmanFordNegativeCycle(bmfSpec)
	if err != nil {
		return nil, err
	}
	tscRep, err := tarjanscc.CondenseTarjanSCC(tscSpec)
	if err != nil {
		return nil, err
	}
	elpRep, err := ellipsoid.CertifyEllipsoidFeasibility(elpSpec)
	if err != nil {
		return nil, err
	}
	kczRep, err := kaczmarz.ReconstructKaczmarzTomography(kczSpec)
	if err != nil {
		return nil, err
	}
	return &Wave39AssuranceBundle{
		BellmanFord: bmfRep,
		TarjanSCC:   tscRep,
		Ellipsoid:   elpRep,
		Kaczmarz:    kczRep,
		AllPassed:   bmfRep.GateConsistent && tscRep.GateRealizable && elpRep.GateSafe && kczRep.GateHealthy,
	}, nil
}

// Wave40AssuranceBundle composes Floyd-Warshall-Kleene All-Pairs Tropical Closure,
// Boruvka-Sollin Parallel Minimum-Spanning Broadcast Forests,
// Sinkhorn-Knopp Entropic Optimal Transport, and
// Gomory-Chvatal Fractional Cutting-Plane Integer Quota Solving via standalone public APIs.
type Wave40AssuranceBundle struct {
	FloydWarshall *floydwarshall.FloydWarshallReport
	Boruvka       *boruvka.BoruvkaReport
	SinkhornKnopp *sinkhornknopp.SinkhornKnoppReport
	GomoryCut     *gomorycut.GomoryCutReport
	AllPassed     bool
}

// VerifyWave40Assurance executes all four Wave 40 verifiers across MVC.
func VerifyWave40Assurance(
	fwSpec floydwarshall.FloydWarshallSpec,
	brvSpec boruvka.BoruvkaSpec,
	sknSpec sinkhornknopp.SinkhornKnoppSpec,
	gmcSpec gomorycut.GomoryCutSpec,
) (*Wave40AssuranceBundle, error) {
	fwRep, err := floydwarshall.ComputeFloydWarshallClosure(fwSpec)
	if err != nil {
		return nil, err
	}
	brvRep, err := boruvka.SynthesizeBoruvkaForest(brvSpec)
	if err != nil {
		return nil, err
	}
	sknRep, err := sinkhornknopp.BalanceSinkhornTransport(sknSpec)
	if err != nil {
		return nil, err
	}
	gmcRep, err := gomorycut.SolveGomoryCuttingPlane(gmcSpec)
	if err != nil {
		return nil, err
	}
	return &Wave40AssuranceBundle{
		FloydWarshall: fwRep,
		Boruvka:       brvRep,
		SinkhornKnopp: sknRep,
		GomoryCut:     gmcRep,
		AllPassed:     fwRep.GateMetric && brvRep.GateBroadcastSafe && sknRep.GateBalanced && gmcRep.GateIntegralSolvent,
	}, nil
}

// Wave41AssuranceBundle composes Hart-Nilsson-Raphael A* Failover Planning,
// Kruskal Graphic-Matroid Minimum-Weight Basis Certification,
// Hestenes-Stiefel Preconditioned Conjugate Gradient Krylov Solving, and
// Karmarkar-Nesterov Central-Path Barrier Allocation via standalone public APIs.
type Wave41AssuranceBundle struct {
	AStar         *astar.AStarReport
	Kruskal       *kruskal.KruskalReport
	ConjugateGrad *conjugategrad.ConjugateGradReport
	Karmarkar     *karmarkar.KarmarkarReport
	AllPassed     bool
}

// VerifyWave41Assurance executes all four Wave 41 verifiers across MVC.
func VerifyWave41Assurance(
	astSpec astar.AStarSpec,
	krkSpec kruskal.KruskalSpec,
	pcgSpec conjugategrad.ConjugateGradSpec,
	kmkSpec karmarkar.KarmarkarSpec,
) (*Wave41AssuranceBundle, error) {
	astRep, err := astar.PlanAStarFailover(astSpec)
	if err != nil {
		return nil, err
	}
	krkRep, err := kruskal.CertifyKruskalMatroid(krkSpec)
	if err != nil {
		return nil, err
	}
	pcgRep, err := conjugategrad.SolveConjugateGradKrylov(pcgSpec)
	if err != nil {
		return nil, err
	}
	kmkRep, err := karmarkar.AllocateKarmarkarBarrier(kmkSpec)
	if err != nil {
		return nil, err
	}
	return &Wave41AssuranceBundle{
		AStar:         astRep,
		Kruskal:       krkRep,
		ConjugateGrad: pcgRep,
		Karmarkar:     kmkRep,
		AllPassed:     astRep.GateOptimal && krkRep.GateMatroidSafe && pcgRep.GateConverged && kmkRep.GateCentralSafe,
	}, nil
}

// Wave42AssuranceBundle composes Pairing-Heap Dijkstra Arborescence & LP Dual Certification,
// Prim-Jarnik Priority-Cut Broadcast MST & Minimax Bottleneck Certification,
// Saad-Schultz Restarted GMRES(m) Arnoldi-Givens Non-Symmetric Solving, and
// Beck-Teboulle MFISTA l1-Sparse SKU Pruning via standalone public APIs.
type Wave42AssuranceBundle struct {
	Dijkstra     *dijkstra.DijkstraReport
	Prim         *prim.PrimReport
	GMRES        *gmres.GMRESReport
	ProximalGrad *proximalgrad.ProximalGradReport
	AllPassed    bool
}

// VerifyWave42Assurance executes all four Wave 42 verifiers across MVC.
func VerifyWave42Assurance(
	djkSpec dijkstra.DijkstraSpec,
	prmSpec prim.PrimSpec,
	gmrSpec gmres.GMRESSpec,
	pxgSpec proximalgrad.ProximalGradSpec,
) (*Wave42AssuranceBundle, error) {
	djkRep, err := dijkstra.CertifyDijkstraArborescence(djkSpec)
	if err != nil {
		return nil, err
	}
	prmRep, err := prim.SynthesizePrimBroadcastTree(prmSpec)
	if err != nil {
		return nil, err
	}
	gmrRep, err := gmres.SolveGMRESArnoldi(gmrSpec)
	if err != nil {
		return nil, err
	}
	pxgRep, err := proximalgrad.OptimizeProximalGradSparse(pxgSpec)
	if err != nil {
		return nil, err
	}
	return &Wave42AssuranceBundle{
		Dijkstra:     djkRep,
		Prim:         prmRep,
		GMRES:        gmrRep,
		ProximalGrad: pxgRep,
		AllPassed:    djkRep.GateArborescenceSafe && prmRep.GateBroadcastSafe && gmrRep.GateConverged && pxgRep.GateSparseSafe,
	}, nil
}

// Wave43AssuranceBundle composes Dantzig Two-Phase Revised Simplex & Bland Anti-Cycling Certification,
// Brin-Page Power-Iteration & Perron-Frobenius Spectral Centrality Auditing,
// Businger-Golub Rank-Revealing Householder QR Sensor Regression, and
// Lagarias-Reeds-Wright-Wright Nelder-Mead Derivative-Free Polytope Optimization via standalone APIs.
type Wave43AssuranceBundle struct {
	Simplex       *simplex.SimplexReport
	PageRank      *pagerank.PageRankReport
	QRHouseholder *qrhouseholder.QRHouseholderReport
	NelderMead    *neldermead.NelderMeadReport
	AllPassed     bool
}

// VerifyWave43Assurance executes all four Wave 43 verifiers across MVC.
func VerifyWave43Assurance(
	spxSpec simplex.SimplexSpec,
	prkSpec pagerank.PageRankSpec,
	qrhSpec qrhouseholder.QRHouseholderSpec,
	nmdSpec neldermead.NelderMeadSpec,
) (*Wave43AssuranceBundle, error) {
	spxRep, err := simplex.CertifySimplexPlacement(spxSpec)
	if err != nil {
		return nil, err
	}
	prkRep, err := pagerank.AuditPageRankCentrality(prkSpec)
	if err != nil {
		return nil, err
	}
	qrhRep, err := qrhouseholder.FactorizeAndSolveRRQR(qrhSpec)
	if err != nil {
		return nil, err
	}
	nmdRep, err := neldermead.OptimizeNelderMeadTuner(nmdSpec)
	if err != nil {
		return nil, err
	}
	return &Wave43AssuranceBundle{
		Simplex:       spxRep,
		PageRank:      prkRep,
		QRHouseholder: qrhRep,
		NelderMead:    nmdRep,
		AllPassed:     spxRep.GateVertexSafe && prkRep.GateCentralitySafe && qrhRep.GateOrthogonalSafe && nmdRep.GateTunerSafe,
	}, nil
}

// Wave44AssuranceBundle composes Banachiewicz-Cholesky L*L^T & Sylvester Inertia Certification,
// Gabow Delta-Capacity-Scaling Ford-Fulkerson Max-Flow & Min-Cut Certification,
// Levinson-Durbin Toeplitz Yule-Walker AR(p) & Schur Stability Scanning, and
// Polyak Step-Size Subgradient Nonsmooth Piecewise Spend Optimization via standalone APIs.
type Wave44AssuranceBundle struct {
	Cholesky      *cholesky.CholeskyReport
	FordFulkerson *fordfulkerson.FordFulkersonReport
	Levinson      *levinson.LevinsonReport
	Subgradient   *subgradient.SubgradientReport
	AllPassed     bool
}

// VerifyWave44Assurance executes all four Wave 44 verifiers across MVC.
func VerifyWave44Assurance(
	chlSpec cholesky.CholeskySpec,
	ffsSpec fordfulkerson.FordFulkersonSpec,
	levSpec levinson.LevinsonSpec,
	sbgSpec subgradient.SubgradientSpec,
) (*Wave44AssuranceBundle, error) {
	chlRep, err := cholesky.CertifyCholeskyInertia(chlSpec)
	if err != nil {
		return nil, err
	}
	ffsRep, err := fordfulkerson.CertifyFordFulkersonScaling(ffsSpec)
	if err != nil {
		return nil, err
	}
	levRep, err := levinson.ScanLevinsonToeplitz(levSpec)
	if err != nil {
		return nil, err
	}
	sbgRep, err := subgradient.OptimizeSubgradientPolyak(sbgSpec)
	if err != nil {
		return nil, err
	}
	return &Wave44AssuranceBundle{
		Cholesky:      chlRep,
		FordFulkerson: ffsRep,
		Levinson:      levRep,
		Subgradient:   sbgRep,
		AllPassed:     chlRep.GateSPDInertiaSafe && ffsRep.GateMaxFlowSafe && levRep.GateSchurStable && sbgRep.GateSubgradSafe,
	}, nil
}

// Wave45AssuranceBundle composes Edmonds Shrinking-Blossom General-Graph Matching & Tutte-Berge Certification,
// Johnson Potential-Reweighted All-Pairs Shortest Paths, Paige-Saunders MINRES Symmetric Indefinite Lanczos
// Saddle-Point Scanning, and Brent Safeguarded Parabolic-Golden & Dekker-Brent Equilibrium Optimization.
type Wave45AssuranceBundle struct {
	EdmondsBlossom *edmondsblossom.EdmondsBlossomReport
	JohnsonsAPSP   *johnsonsapsp.JohnsonsAPSPReport
	MINRES         *minres.MINRESReport
	Brent          *brent.BrentReport
	AllPassed      bool
}

// VerifyWave45Assurance executes all four Wave 45 verifiers across MVC.
func VerifyWave45Assurance(
	eblSpec edmondsblossom.EdmondsBlossomSpec,
	jhnSpec johnsonsapsp.JohnsonsAPSPSpec,
	mnrSpec minres.MINRESSpec,
	brtSpec brent.BrentSpec,
) (*Wave45AssuranceBundle, error) {
	eblRep, err := edmondsblossom.CertifyEdmondsBlossomMatching(eblSpec)
	if err != nil {
		return nil, err
	}
	jhnRep, err := johnsonsapsp.CertifyJohnsonsAPSP(jhnSpec)
	if err != nil {
		return nil, err
	}
	mnrRep, err := minres.ScanMINRESSaddle(mnrSpec)
	if err != nil {
		return nil, err
	}
	brtRep, err := brent.SolveBrentEquilibrium(brtSpec)
	if err != nil {
		return nil, err
	}
	return &Wave45AssuranceBundle{
		EdmondsBlossom: eblRep,
		JohnsonsAPSP:   jhnRep,
		MINRES:         mnrRep,
		Brent:          brtRep,
		AllPassed:      eblRep.GateBlossomSafe && jhnRep.GateAPSPVerified && mnrRep.GateMINRESSafe && brtRep.GateBrentSafe,
	}, nil
}

// Wave46AssuranceBundle composes Kuhn-Munkres O(n^3) Primal-Dual Assignment Certification,
// Graham Scan Polar-Angle Monotone-Stack Convex Hull & Pareto Frontier Certification,
// Stiefel-Hestenes Conjugate Residual (CR) Hermitian Indefinite Minimization, and
// Away-Step Frank-Wolfe Conditional Gradient Projection-Free Polytope Optimization.
type Wave46AssuranceBundle struct {
	KuhnMunkres       *kuhnmunkres.KuhnMunkresReport
	GrahamScan        *grahamscan.GrahamScanReport
	ConjugateResidual *conjugateresidual.ConjugateResidualReport
	FrankWolfeLP      *frankwolfelp.FrankWolfeLPReport
	AllPassed         bool
}

// VerifyWave46Assurance executes all four Wave 46 verifiers across MVC.
func VerifyWave46Assurance(
	kmkSpec kuhnmunkres.KuhnMunkresSpec,
	grsSpec grahamscan.GrahamScanSpec,
	cjrSpec conjugateresidual.ConjugateResidualSpec,
	fwlSpec frankwolfelp.FrankWolfeLPSpec,
) (*Wave46AssuranceBundle, error) {
	kmkRep, err := kuhnmunkres.CertifyKuhnMunkresAssignment(kmkSpec)
	if err != nil {
		return nil, err
	}
	grsRep, err := grahamscan.CertifyGrahamScanHull(grsSpec)
	if err != nil {
		return nil, err
	}
	cjrRep, err := conjugateresidual.ScanConjugateResidual(cjrSpec)
	if err != nil {
		return nil, err
	}
	fwlRep, err := frankwolfelp.SolveFrankWolfePortfolio(fwlSpec)
	if err != nil {
		return nil, err
	}
	return &Wave46AssuranceBundle{
		KuhnMunkres:       kmkRep,
		GrahamScan:        grsRep,
		ConjugateResidual: cjrRep,
		FrankWolfeLP:      fwlRep,
		AllPassed:         kmkRep.GateKuhnMunkresSafe && grsRep.GateGrahamHullSafe && cjrRep.GateCRSafe && fwlRep.GateFrankWolfeSafe,
	}, nil
}
