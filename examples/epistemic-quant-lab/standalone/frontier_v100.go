package standalone

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/bft"
	"github.com/ericsonweah/rawgo/primitives/gentzen"
	"github.com/ericsonweah/rawgo/primitives/infogeo"
	"github.com/ericsonweah/rawgo/primitives/lattice"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/ot"
	"github.com/ericsonweah/rawgo/primitives/pdr"
	"github.com/ericsonweah/rawgo/primitives/sinkhorn"
)

// FrontierV100Request configures an end-to-end standalone <-> MVC parity run across all 3
// RawGo v1.0.0 Frontier tracks (MLTT/Heyting/Galois, Wasserstein Barycenters/InfoGeo, BFT/PDR).
type FrontierV100Request struct {
	RunID                  string `json:"run_id"`
	Currency               string `json:"currency"`
	BudgetCapUnits         int    `json:"budget_cap_units"`
	ProposedSpendUnits     int    `json:"proposed_spend_units"`
	PortfolioNotionalMinor int64  `json:"portfolio_notional_minor"`
}

// FrontierV100Report captures bit-exact outputs across Track A, Track B, and Track C.
type FrontierV100Report struct {
	Mode                            string   `json:"mode"`
	RunID                           string   `json:"run_id"`
	Currency                        string   `json:"currency"`
	// Track A: Constructive Philosophy, MLTT Dependent Types & Heyting/Galois Order Theory
	MLTTGirardParadoxBlocked        bool     `json:"mltt_girard_paradox_blocked"`
	MLTTConstructiveChoiceVerified  bool     `json:"mltt_constructive_choice_verified"`
	MLTTSigmaSlackWitness           int      `json:"mltt_sigma_slack_witness"`
	MLTTSigmaProofNormalized        string   `json:"mltt_sigma_proof_normalized"`
	HeytingIntuitionisticNonLEM     bool     `json:"heyting_intuitionistic_non_lem"`
	HeytingGlivenkoVerified         bool     `json:"heyting_glivenko_verified"`
	GaloisFixedPointSoundVerified   bool     `json:"galois_fixed_point_sound_verified"`
	// Track B: Optimal Transport, Wasserstein Regime Barycenter, Exact Ledger Hold & InfoGeo
	KantorovichSimplexZeroGapOK     bool     `json:"kantorovich_simplex_zero_gap_ok"`
	UnbalancedSinkhornZeroGapOK     bool     `json:"unbalanced_sinkhorn_zero_gap_ok"`
	DebiasedSinkhornSelfZeroOK      bool     `json:"debiased_sinkhorn_self_zero_ok"`
	LogBarycenterUnderflowFreeOK    bool     `json:"log_barycenter_underflow_free_ok"`
	BarycenterEffectiveRiskFraction float64  `json:"barycenter_effective_risk_fraction"`
	ExactBarycenterMarginRational   string   `json:"exact_barycenter_margin_rational"`
	BarycenterMarginHoldMinor       int64    `json:"barycenter_margin_hold_minor"`
	BarycenterMarginHoldMinorStr    string   `json:"barycenter_margin_hold_minor_str"`
	BarycenterLedgerConservedOK     bool     `json:"barycenter_ledger_conserved_ok"`
	SPDMidpointGeodesicVerified     bool     `json:"spd_midpoint_geodesic_verified"`
	AmariPythagoreanVerified        bool     `json:"amari_pythagorean_verified"`
	AmariPythagoreanResidual        float64  `json:"amari_pythagorean_residual"`
	NaturalGradientInvarianceOK     bool     `json:"natural_gradient_invariance_ok"`
	// Track C: Distributed Consensus Invariants (PDR + k-Induction + HotStuff + Accountable BFT)
	QuorumHonestOverlapGuaranteed   bool     `json:"quorum_honest_overlap_guaranteed"`
	HotStuffCrossViewAgreementOK    bool     `json:"hotstuff_cross_view_agreement_ok"`
	HotStuffReachableStates         int      `json:"hotstuff_reachable_states"`
	PDRMinimalCoreIrreducibleOK     bool     `json:"pdr_minimal_core_irreducible_ok"`
	KInductionQuorumSafeOK          bool     `json:"k_induction_quorum_safe_ok"`
	AccountableForkCulprits         []string `json:"accountable_fork_culprits"`
}

// ExecuteFrontierV100Suite runs the deterministic v1.0.0 mathematical, constructive-philosophical,
// and distributed-consensus verification suite using ZERO mvc imports.
func ExecuteFrontierV100Suite(mode string, led *ledger.Engine, req FrontierV100Request) (FrontierV100Report, error) {
	runID := strings.TrimSpace(req.RunID)
	if runID == "" {
		runID = "v100-run-1"
	}
	ccy := strings.ToUpper(strings.TrimSpace(req.Currency))
	if ccy == "" {
		ccy = "USD"
	}
	capUnits := req.BudgetCapUnits
	if capUnits <= 0 {
		capUnits = 24
	}
	spendUnits := req.ProposedSpendUnits
	if spendUnits <= 0 {
		spendUnits = 17
	}
	if spendUnits > capUnits {
		return FrontierV100Report{}, fmt.Errorf("standalone/v100: proposed_spend_units (%d) exceeds budget_cap_units (%d)", spendUnits, capUnits)
	}
	notional := req.PortfolioNotionalMinor
	if notional <= 0 {
		notional = 4_000_000
	}

	// =========================================================================
	// TRACK A: Constructive MLTT + Intuitionistic Heyting Algebras + Galois
	// =========================================================================
	mlttBench, err := gentzen.VerifyMLTTConstructiveBenchmark()
	if err != nil {
		return FrontierV100Report{}, err
	}
	slack := capUnits - spendUnits
	addFn := gentzen.BuildPeanoAddTerm()
	goalTy := gentzen.MLTTSigma("slack", gentzen.MLTTNat(),
		gentzen.MLTTId(
			gentzen.MLTTNat(),
			gentzen.MLTTApps(addFn, gentzen.MLTTNatLit(spendUnits), gentzen.MLTTVar("slack")),
			gentzen.MLTTNatLit(capUnits),
		),
	)
	proofPair := gentzen.MLTTPair(gentzen.MLTTNatLit(slack), gentzen.MLTTRefl(gentzen.MLTTNatLit(capUnits)))
	sigmaJudg, err := gentzen.CheckMLTTTheorem(proofPair, goalTy)
	if err != nil {
		return FrontierV100Report{}, err
	}

	cha, err := lattice.NewKripkeOpenSetHeytingAlgebra(2, [][2]int{{0, 1}})
	if err != nil {
		return FrontierV100Report{}, err
	}
	galois, err := lattice.BuildSignGaloisAbstractInterpretationBenchmark()
	if err != nil {
		return FrontierV100Report{}, err
	}

	// =========================================================================
	// TRACK B: Optimal Transport, Wasserstein Barycenters, Ledger & InfoGeo
	// =========================================================================
	lossGrid := []float64{0.01, 0.05, 0.09, 0.13, 0.17}
	m := len(lossGrid)
	cost := make([][]float64, m)
	for i := 0; i < m; i++ {
		cost[i] = make([]float64, m)
		for j := 0; j < m; j++ {
			d := lossGrid[i] - lossGrid[j]
			cost[i][j] = d * d
		}
	}
	deskHists := [][]float64{
		{0.70, 0.20, 0.05, 0.03, 0.02},
		{0.02, 0.03, 0.05, 0.20, 0.70},
	}
	weights := []float64{0.5, 0.5}
	logBary, err := sinkhorn.ComputeLogStabilizedBarycenter(deskHists, weights, cost, 0.002, 450, 1e-10)
	if err != nil {
		return FrontierV100Report{}, err
	}
	baryCoords1D, baryMass1D, _, err := ot.ExactWasserstein2Barycenter1D([][]float64{lossGrid, lossGrid}, deskHists, weights, 64)
	if err != nil {
		return FrontierV100Report{}, err
	}
	kant, err := ot.SolveExactKantorovichOT(deskHists[0], logBary.Barycenter, cost)
	if err != nil {
		return FrontierV100Report{}, err
	}
	unbal, err := sinkhorn.ComputeUnbalancedSinkhornOT(sinkhorn.UnbalancedTransportRequest{
		SourceMeasure: []float64{1.1, 0.3, 0.1, 0.05, 0.05},
		TargetMeasure: []float64{0.05, 0.05, 0.1, 0.3, 0.7},
		CostMatrix:    cost,
		Epsilon:       0.02,
		TauSource:     0.8,
		TauTarget:     0.8,
	})
	if err != nil {
		return FrontierV100Report{}, err
	}
	selfDiv, err := sinkhorn.ComputeSinkhornDivergence(logBary.Barycenter, logBary.Barycenter, cost, 0.002, 500, 1e-10)
	if err != nil {
		return FrontierV100Report{}, err
	}

	tailCVaR := func(supp, probs []float64, alpha float64) float64 {
		tp := 1.0 - alpha
		rem := tp
		acc := 0.0
		for i := len(supp) - 1; i >= 0 && rem > 0; i-- {
			take := math.Min(probs[i], rem)
			acc += take * supp[i]
			rem -= take
		}
		return acc / tp
	}
	effRisk := math.Max(tailCVaR(lossGrid, logBary.Barycenter, 0.90), tailCVaR(baryCoords1D, baryMass1D, 0.90))
	ratHold := new(big.Rat).Mul(big.NewRat(notional, 1), new(big.Rat).SetFloat64(effRisk))
	holdMinor, err := CeilingMinorFromBigRat(ratHold)
	if err != nil {
		return FrontierV100Report{}, err
	}

	srcAcct := "acct_v100_cash_" + runID
	holdAcct := ledger.FXCSAMarginHeldAccountID(ccy) + "_v100_" + runID
	if _, err := led.Mint("mint-v100-"+runID, srcAcct, DefaultCashSeedMinor); err != nil {
		return FrontierV100Report{}, err
	}
	if _, err := led.CommitTransaction(ledger.Transaction{
		TxID:           "tx-v100-bary-" + runID,
		IdempotencyKey: "idem-v100-bary-" + runID,
		Description:    "v100-wasserstein-barycenter-hold",
		Postings: []ledger.Posting{
			{AccountID: srcAcct, Type: ledger.EntryDebit, AmountCents: holdMinor, Currency: ccy},
			{AccountID: holdAcct, Type: ledger.EntryCredit, AmountCents: holdMinor, Currency: ccy},
		},
	}); err != nil {
		return FrontierV100Report{}, err
	}
	conserved := led.Balance(srcAcct)+led.Balance(holdAcct) == DefaultCashSeedMinor

	cov1 := [][]float64{{2.0, 0.6}, {0.6, 1.2}}
	cov2 := [][]float64{{0.9, -0.3}, {-0.3, 2.8}}
	dFull, err := infogeo.FisherRaoDistanceSPD(cov1, cov2)
	if err != nil {
		return FrontierV100Report{}, err
	}
	midCov, err := infogeo.GeodesicInterpolateSPD(cov1, cov2, 0.5)
	if err != nil {
		return FrontierV100Report{}, err
	}
	dHalf, err := infogeo.FisherRaoDistanceSPD(cov1, midCov)
	if err != nil {
		return FrontierV100Report{}, err
	}
	pyth, err := infogeo.VerifyAmariLegendrePythagoreanSimplex([]float64{0.55, 0.30, 0.15}, []float64{0.20, 0.35, 0.45}, []float64{1.0, 2.0, 4.0})
	if err != nil {
		return FrontierV100Report{}, err
	}
	natFit, err := infogeo.CompareNaturalVsEuclideanGaussianFit(
		infogeo.GaussianManifoldPoint{Mu: 2.5, Sigma: 0.25},
		infogeo.GaussianManifoldPoint{Mu: 0.0, Sigma: 1.8},
		35,
	)
	if err != nil {
		return FrontierV100Report{}, err
	}

	// =========================================================================
	// TRACK C: Distributed Consensus Invariants (PDR + k-Induction + BFT)
	// =========================================================================
	qCert, err := bft.ProveQuorumIntersectionTheorem(4, 1, 3)
	if err != nil {
		return FrontierV100Report{}, err
	}
	hsSafe, err := bft.VerifyHotStuffLockedQCSafety(4, 1, 3)
	if err != nil {
		return FrontierV100Report{}, err
	}
	safeProto := pdr.BuildBFTQuorumLockSafeProtocol()
	pdrSafe, err := pdr.ProveProtocolPDR(safeProto)
	if err != nil {
		return FrontierV100Report{}, err
	}
	safeSys, _, err := pdr.CompileGuardedProtocolToSystem(safeProto)
	if err != nil {
		return FrontierV100Report{}, err
	}
	kInd, err := pdr.ProveKInduction(safeSys, 8)
	if err != nil {
		return FrontierV100Report{}, err
	}

	vals := []string{"val-0", "val-1", "val-2", "val-3"}
	engA, _ := bft.NewEngine(vals, "v100-forensics-secret")
	engB, _ := bft.NewEngine(vals, "v100-forensics-secret")
	var qcA, qcB *bft.QuorumCertificate
	for _, vID := range []string{"val-0", "val-2", "val-3"} {
		if qc, _, _ := engA.CastVote(vID, bft.PhasePrepare, 0, 1, "blk-alpha"); qc != nil {
			qcA = qc
		}
	}
	for _, vID := range []string{"val-1", "val-2", "val-3"} {
		if qc, _, _ := engB.CastVote(vID, bft.PhasePrepare, 0, 1, "blk-beta"); qc != nil {
			qcB = qc
		}
	}
	forkEv, err := engA.ExtractAccountableForkEvidence(qcA, qcB)
	if err != nil {
		return FrontierV100Report{}, err
	}

	return FrontierV100Report{
		Mode:                            mode,
		RunID:                           runID,
		Currency:                        ccy,
		MLTTGirardParadoxBlocked:        mlttBench.GirardUniverseSelfTypeBlocked,
		MLTTConstructiveChoiceVerified:  mlttBench.ConstructiveAxiomOfChoiceVerified,
		MLTTSigmaSlackWitness:           slack,
		MLTTSigmaProofNormalized:        sigmaJudg.NormalizedTerm,
		HeytingIntuitionisticNonLEM:     cha.AdjunctionVerified && !cha.ExcludedMiddleHoldsEverywhere,
		HeytingGlivenkoVerified:         cha.GlivenkoDoubleNegLEMVerified,
		GaloisFixedPointSoundVerified:   galois.FixedPointOverApproxVerified,
		KantorovichSimplexZeroGapOK:     kant.ZeroDualityGapVerified && kant.DualFeasibleVerified,
		UnbalancedSinkhornZeroGapOK:     unbal.FenchelDualityGapVerified,
		DebiasedSinkhornSelfZeroOK:      math.Abs(selfDiv.SinkhornDivergence) <= 1e-9,
		LogBarycenterUnderflowFreeOK:    logBary.UnderflowFreeVerified,
		BarycenterEffectiveRiskFraction: effRisk,
		ExactBarycenterMarginRational:   ratHold.RatString(),
		BarycenterMarginHoldMinor:       holdMinor,
		BarycenterMarginHoldMinorStr:    strconv.FormatInt(holdMinor, 10),
		BarycenterLedgerConservedOK:     conserved,
		SPDMidpointGeodesicVerified:     math.Abs(dHalf-0.5*dFull) <= 1e-9,
		AmariPythagoreanVerified:        pyth.PythagoreanTheoremHolds,
		AmariPythagoreanResidual:        pyth.PythagoreanResidual,
		NaturalGradientInvarianceOK:     natFit.CoordinateInvarianceVerified && natFit.NaturalStrictlyFasterVerified,
		QuorumHonestOverlapGuaranteed:   qCert.HonestIntersectionGuaranteed,
		HotStuffCrossViewAgreementOK:    hsSafe.CrossViewAgreementVerified && hsSafe.LockedQCMonotonicityVerified,
		HotStuffReachableStates:         hsSafe.ReachableStatesExplored,
		PDRMinimalCoreIrreducibleOK:     pdrSafe.Safe && pdrSafe.MinimalCoreIrreducible,
		KInductionQuorumSafeOK:          kInd.Safe && kInd.SimplePathStepVerified,
		AccountableForkCulprits:         forkEv.CulpritValidators,
	}, nil
}
