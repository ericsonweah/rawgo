package standalone

import (
	"context"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/absinterp"
	"github.com/ericsonweah/rawgo/primitives/buchi"
	"github.com/ericsonweah/rawgo/primitives/dg"
	"github.com/ericsonweah/rawgo/primitives/dkg"
	"github.com/ericsonweah/rawgo/primitives/fhe"
	"github.com/ericsonweah/rawgo/primitives/gentzen"
	"github.com/ericsonweah/rawgo/primitives/ipa"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/mpc"
	"github.com/ericsonweah/rawgo/primitives/parareal"
)

// FrontierV160Request configures an end-to-end standalone <-> MVC parity run across all
// RawGo v1.6.0 Frontier Wave VI & Grand Unification II primitives:
//   - gentzen v0.7.0   (Riehl-Shulman Simplicial / Directed HoTT: Segal Horns, Reversible Core & Directed Yoneda)
//   - absinterp v0.2.0 (Miné Relational Octagon DBM Domain: Dual-Account Conservation Loop vs Interval Loss)
//   - buchi v0.2.0     (LTL-to-Büchi GPVW + Courcoubetis NDFS: Fair Settlement Liveness & Starvation Lasso)
//   - dg v0.2.0        (High-Order Nodal LGL Discontinuous Galerkin + HLLC + TVB Liquidity Shock Wave vs Stoker)
//   - parareal v0.2.0  (Parallel-in-Time Parareal & 2L/3L MGRIT FCF-Relaxation Space-Time Contraction)
//   - dkg v0.2.0       (RFC 9591 (3,5) FROST Threshold Schnorr Custody + Proactive Zero-Sum Share Refresh)
//   - mpc v0.2.0       (Maliciously-Secure Active SPDZ over F_{2^127-1} Multi-Desk Exposure & HHI + MAC Check)
//   - fhe v0.2.0       (Ring-LWE BFV N=256 Homomorphic SIMD Encrypted Risk Dot-Product via Relin & Galois Keys)
//   - ipa v0.2.0       (Trustless Halo-Style Succinct Challenge Polynomial Folding across 4 Opening Claims)
//   - ledger v0.10.0   (Unified Basel III Pillar-1 FRTB SBM + DRC + RRAO Capital & Exact int64 Margin Hold)
type FrontierV160Request struct {
	RunID                  string `json:"run_id"`
	Currency               string `json:"currency"`
	PortfolioNotionalMinor int64  `json:"portfolio_notional_minor"`
	DGOrderP               int    `json:"dg_order_p,omitempty"`
}

// FrontierV160Report captures 100% bit-exact deterministic outputs across all Frontier Wave VI & v1.6.0 tracks.
// Randomized cryptographic masks/nonces/ciphertexts/EC coordinates from FROST, SPDZ, and BFV are verified
// in-memory and never serialized so standalone <-> MVC reflect.DeepEqual JSON parity holds bit-for-bit.
type FrontierV160Report struct {
	Mode     string `json:"mode"`
	RunID    string `json:"run_id"`
	Currency string `json:"currency"`

	// Track A1: Riehl-Shulman Simplicial / Directed HoTT (gentzen v0.7.0)
	DirectedIntervalLatticeOK        bool   `json:"directed_interval_lattice_ok"`
	DirectedPathReversalRejectedOK   bool   `json:"directed_path_reversal_rejected_ok"`
	DirectedCosimplicialIdentitiesOK bool   `json:"directed_cosimplicial_identities_ok"`
	DirectedSegalInnerHornOK         bool   `json:"directed_segal_inner_horn_ok"`
	DirectedSegalCompositeID         string `json:"directed_segal_composite_id"`
	DirectedDelta3WitnessCount       int    `json:"directed_delta3_witness_count"`
	DirectedNonInvertibilityOK       bool   `json:"directed_non_invertibility_ok"`
	DirectedReversibleCoreMorphisms  int    `json:"directed_reversible_core_morphisms"`
	DirectedReversibleCoreGroupoidOK bool   `json:"directed_reversible_core_groupoid_ok"`
	DirectedYonedaBijectionOK        bool   `json:"directed_yoneda_bijection_ok"`
	DirectedHoTTAllChecksPassed      bool   `json:"directed_hott_all_checks_passed"`

	// Track A2: Relational Octagon Abstract Interpretation (absinterp v0.2.0) & LTL-to-Büchi Lasso (buchi v0.2.0)
	OctagonTotalSupply               int64    `json:"octagon_total_supply"`
	OctagonExitSumLow                int64    `json:"octagon_exit_sum_low"`
	OctagonExitSumHigh               int64    `json:"octagon_exit_sum_high"`
	OctagonConservationCertifiedOK   bool     `json:"octagon_conservation_certified_ok"`
	OctagonAccountBoundsCertifiedOK  bool     `json:"octagon_account_bounds_certified_ok"`
	IntervalLosesConservationOK      bool     `json:"interval_loses_conservation_ok"`
	BuchiFairSettlementLiveOK        bool     `json:"buchi_fair_settlement_live_ok"`
	BuchiUnfairStarvationDetectedOK  bool     `json:"buchi_unfair_starvation_detected_ok"`
	BuchiStarvationLassoPrefix       []string `json:"buchi_starvation_lasso_prefix"`
	BuchiStarvationLassoCycle        []string `json:"buchi_starvation_lasso_cycle"`
	BuchiStrongCompassionRestoresOK  bool     `json:"buchi_strong_compassion_restores_ok"`
	BuchiAllChecksPassed             bool     `json:"buchi_all_checks_passed"`

	// Track B: High-Order Nodal DG Liquidity Shock Wave (dg v0.2.0) & Parallel-in-Time Parareal/MGRIT (parareal v0.2.0)
	DGSpectralOrderP           int       `json:"dg_spectral_order_p"`
	DGSpectralAverageOrderL2   float64   `json:"dg_spectral_average_order_l2"`
	DGSpectralOrderVerifiedOK  bool      `json:"dg_spectral_order_verified_ok"`
	DGShockOrderP              int       `json:"dg_shock_order_p"`
	DGGridX                    []float64 `json:"dg_grid_x"`
	DGDepthH                   []float64 `json:"dg_depth_h"`
	DGMomentumQ                []float64 `json:"dg_momentum_q"`
	DGExactStokerH             []float64 `json:"dg_exact_stoker_h"`
	DGMinNodalDepth            float64   `json:"dg_min_nodal_depth"`
	DGMassDriftAbs             float64   `json:"dg_mass_drift_abs"`
	DGStokerL1ErrorDepth       float64   `json:"dg_stoker_l1_error_depth"`
	DGShockSpeedS              float64   `json:"dg_shock_speed_s"`
	DGPositivityVerifiedOK     bool      `json:"dg_positivity_verified_ok"`
	DGMassConservationOK       bool      `json:"dg_mass_conservation_ok"`
	DGNonOscillatoryOK         bool      `json:"dg_non_oscillatory_ok"`
	DGStokerAgreementOK        bool      `json:"dg_stoker_agreement_ok"`
	PinTPararealIterations     int       `json:"pint_parareal_iterations"`
	PinTMGRITFCF2LIterations   int       `json:"pint_mgrit_fcf_2l_iterations"`
	PinTMGRITFCF3LIterations   int       `json:"pint_mgrit_fcf_3l_iterations"`
	PinTPararealResiduals      []float64 `json:"pint_parareal_residuals"`
	PinTMGRITFCF2LResiduals    []float64 `json:"pint_mgrit_fcf_2l_residuals"`
	PinTMGRITFCF3LResiduals    []float64 `json:"pint_mgrit_fcf_3l_residuals"`
	PinTPararealMeanFactor     float64   `json:"pint_parareal_mean_factor"`
	PinTMGRITFCF2LMeanFactor   float64   `json:"pint_mgrit_fcf_2l_mean_factor"`
	PinTMGRITFCF3LMeanFactor   float64   `json:"pint_mgrit_fcf_3l_mean_factor"`
	PinTFCFFasterThanParareal  bool      `json:"pint_fcf_faster_than_parareal"`
	PinTAllMatchSerialFineOK   bool      `json:"pint_all_match_serial_fine_ok"`

	// Track C: Threshold FROST Custody, Active SPDZ MPC, Ring-LWE BFV FHE & Halo IPA Accumulation
	FROSTThreshold                int     `json:"frost_threshold"`
	FROSTParticipants             int     `json:"frost_participants"`
	FROSTInitialSignVerifiedOK    bool    `json:"frost_initial_sign_verified_ok"`
	FROSTRefreshPreservedPubKeyOK bool    `json:"frost_refresh_preserved_pubkey_ok"`
	FROSTRefreshedSignVerifiedOK  bool    `json:"frost_refreshed_sign_verified_ok"`
	SPDZNumInstitutions           int     `json:"spdz_num_institutions"`
	SPDZNumCounterparties         int     `json:"spdz_num_counterparties"`
	SPDZNetExposures              []int64 `json:"spdz_net_exposures"`
	SPDZGrossNetExposure          int64   `json:"spdz_gross_net_exposure"`
	SPDZHHIConcentrationBps       int64   `json:"spdz_hhi_concentration_bps"`
	SPDZMACCheckVerifiedOK        bool    `json:"spdz_mac_check_verified_ok"`
	BFVRingDegreeN                int     `json:"bfv_ring_degree_n"`
	BFVPlaintextModulusT          uint64  `json:"bfv_plaintext_modulus_t"`
	BFVExpectedInnerProductModT   int64   `json:"bfv_expected_inner_product_mod_t"`
	BFVDecryptedInnerProductModT  int64   `json:"bfv_decrypted_inner_product_mod_t"`
	BFVAllSIMDSlotsExactOK        bool    `json:"bfv_all_simd_slots_exact_ok"`
	HaloNumClaimsFolded           int     `json:"halo_num_claims_folded"`
	HaloPolyDimension             int     `json:"halo_poly_dimension"`
	HaloAlphaChallengeHex         string  `json:"halo_alpha_challenge_hex"`
	HaloAccumulatedVerifiedOK     bool    `json:"halo_accumulated_verified_ok"`

	// Track D: Basel III Unified Pillar-1 Market Risk (FRTB SBM + DRC + RRAO, ledger v0.10.0) & Exact int64 Margin Hold
	SBMCapitalChargeMinor        int64  `json:"sbm_capital_charge_minor"`
	DRCCapitalChargeMinor        int64  `json:"drc_capital_charge_minor"`
	RRAOCapitalChargeMinor       int64  `json:"rrao_capital_charge_minor"`
	TotalPillar1CapitalMinor     int64  `json:"total_pillar1_capital_minor"`
	TotalPillar1RWAMinor         int64  `json:"total_pillar1_rwa_minor"`
	FRTBBindingScenario          string `json:"frtb_binding_scenario"`
	FRTBPillar1AuditHashHex      string `json:"frtb_pillar1_audit_hash_hex"`
	Wave6MarginRational          string `json:"wave6_margin_rational"`
	RequiredMarginMinor          int64  `json:"required_margin_minor"`
	RequiredMarginMinorStr       string `json:"required_margin_minor_str"`
	SeedCashMinor                int64  `json:"seed_cash_minor"`
	SeedCashMinorStr             string `json:"seed_cash_minor_str"`
	PostHoldCashMinor            int64  `json:"post_hold_cash_minor"`
	PostHoldCashMinorStr         string `json:"post_hold_cash_minor_str"`
	LedgerConservationVerifiedOK bool   `json:"ledger_conservation_verified_ok"`
	AllTracksCertifiedOK         bool   `json:"all_tracks_certified_ok"`
}

func runFROSTThresholdSignCheck(pub *dkg.FROSTGroupPublic, signers []dkg.FROSTSignerKeyShare, msg []byte) (bool, error) {
	nonces := make([]*dkg.FROSTSigningNonces, len(signers))
	comms := make([]dkg.FROSTCommitment, len(signers))
	for i, s := range signers {
		n, c, err := dkg.FROSTRound1Commit(s)
		if err != nil {
			return false, err
		}
		nonces[i] = n
		comms[i] = c
	}
	sigShares := make([]dkg.FROSTSignatureShare, len(signers))
	for i, s := range signers {
		sh, err := dkg.FROSTRound2SignShare(s, nonces[i], msg, comms, pub.GroupPublicKey, pub.Threshold)
		if err != nil {
			return false, err
		}
		sigShares[i] = sh
	}
	sig, cheaters, err := dkg.FROSTAggregate(pub, msg, comms, sigShares)
	if err != nil {
		return false, err
	}
	if len(cheaters) != 0 {
		return false, nil
	}
	return dkg.FROSTVerify(pub.GroupPublicKey, msg, sig), nil
}

// ExecuteFrontierV160Suite executes all Wave VI + Grand Unification II v1.6.0 standalone primitives,
// computes unified Basel III Pillar-1 FRTB (SBM + DRC + RRAO) capital + confidential multiparty/FHE/Halo
// cryptographic checks, and posts an exact int64 minor-unit reserve hold onto ledger.Engine with ZERO mvc imports.
func ExecuteFrontierV160Suite(mode string, led *ledger.Engine, req FrontierV160Request) (FrontierV160Report, error) {
	runID := strings.TrimSpace(req.RunID)
	if runID == "" {
		runID = "v160-run-1"
	}
	ccy := strings.ToUpper(strings.TrimSpace(req.Currency))
	if ccy == "" {
		ccy = "USD"
	}
	notional := req.PortfolioNotionalMinor
	if notional <= 0 {
		notional = 5_000_000 // $50,000.00 in minor units
	}
	dgOrderP := req.DGOrderP
	if dgOrderP < 2 || dgOrderP > 4 {
		dgOrderP = 3
	}

	// 1. Track A1: Riehl-Shulman Simplicial / Directed HoTT (gentzen v0.7.0)
	dhRep, err := gentzen.VerifyDirectedHoTTSuite()
	if err != nil {
		return FrontierV160Report{}, err
	}
	settleST, err := gentzen.BuildSettlementSegalType()
	if err != nil {
		return FrontierV160Report{}, err
	}
	settleMorph, _ := settleST.MorphismByID("settle")
	archiveMorph, _ := settleST.MorphismByID("archive")
	compSA, _, err := gentzen.ComposeDirected(settleST, settleMorph, archiveMorph)
	if err != nil {
		return FrontierV160Report{}, err
	}
	yonedaOK := dhRep.CovariantFibrationVerified &&
		dhRep.DirectedYonedaPosetAndCategoryOK &&
		dhRep.RepresentableYonedaEmbeddingChecked

	// 2. Track A2: Relational Octagon DBM (absinterp v0.2.0) & LTL-to-Büchi Lasso (buchi v0.2.0)
	const octagonSupply int64 = 1_000_000
	octRep, err := absinterp.VerifyConservationLoopOctagon(octagonSupply, 250, 1_000)
	if err != nil {
		return FrontierV160Report{}, err
	}
	intervalLosesOK := !octRep.IntervalConservationCertified

	buchiRep, err := buchi.VerifySettlementLivenessSuite()
	if err != nil {
		return FrontierV160Report{}, err
	}
	var lassoPrefix, lassoCycle []string
	if buchiRep.UnfairStarvationLasso != nil {
		lassoPrefix = append([]string(nil), buchiRep.UnfairStarvationLasso.Prefix...)
		lassoCycle = append([]string(nil), buchiRep.UnfairStarvationLasso.Cycle...)
	}

	// 3. Track B: High-Order Nodal DG Liquidity Shock Wave (dg v0.2.0) & Parareal/MGRIT (parareal v0.2.0)
	specRep, err := dg.VerifyNodalDGSpectralOrder(3, true, 50.0)
	if err != nil {
		return FrontierV160Report{}, err
	}
	const shockFinalT = 0.30
	shockRep, err := dg.SimulateLiquidityShockWaveDG(dg.LiquidityDamBreakConfig{
		NumElements: 160,
		OrderP:      dgOrderP,
		DomainA:     -1.0,
		DomainB:     1.0,
		DamX0:       0.0,
		BidDepthHL:  2.0,
		AskDepthHR:  0.5,
		ElasticityG: 1.0,
		FinalTime:   shockFinalT,
		TVBM:        0.0,
	})
	if err != nil {
		return FrontierV160Report{}, err
	}
	stokerH := make([]float64, len(shockRep.Simulation.CellCenters))
	for i, x := range shockRep.Simulation.CellCenters {
		hEx, _, _ := shockRep.ExactStoker.Evaluate(x, shockFinalT)
		stokerH[i] = hEx
	}

	pintRep, err := parareal.VerifyPinTContractionSuite(context.Background(), 4)
	if err != nil {
		return FrontierV160Report{}, err
	}
	parMeanFactor := 0.0
	if n := len(pintRep.PararealResult.ContractionFactors); n > 0 {
		sumF := 0.0
		for _, cf := range pintRep.PararealResult.ContractionFactors {
			sumF += cf
		}
		parMeanFactor = sumF / float64(n)
	}

	// 4. Track C: Threshold FROST Custody (dkg v0.2.0), Active SPDZ MPC (mpc v0.2.0),
	//    Ring-LWE BFV FHE (fhe v0.2.0), and Halo IPA Accumulation (ipa v0.2.0)
	frostKG, err := dkg.RunFROSTKeyGen(3, 5)
	if err != nil {
		return FrontierV160Report{}, err
	}
	frostMsg := []byte("rawgo:v160:frost-custody-authorization:" + runID)
	frostInitOK, err := runFROSTThresholdSignCheck(
		frostKG.GroupPublic,
		[]dkg.FROSTSignerKeyShare{frostKG.SignerShares[0], frostKG.SignerShares[1], frostKG.SignerShares[2]},
		frostMsg,
	)
	if err != nil {
		return FrontierV160Report{}, err
	}
	frostRefreshed, err := dkg.FROSTRefreshShares(frostKG)
	if err != nil {
		return FrontierV160Report{}, err
	}
	sharesRotated := frostRefreshed.SignerShares[0].SecretShare.Cmp(frostKG.SignerShares[0].SecretShare) != 0
	pubKeyPreserved := frostRefreshed.GroupPublic.GroupPublicKey.Equal(frostKG.GroupPublic.GroupPublicKey) && sharesRotated
	frostRefreshedOK, err := runFROSTThresholdSignCheck(
		frostRefreshed.GroupPublic,
		[]dkg.FROSTSignerKeyShare{frostRefreshed.SignerShares[1], frostRefreshed.SignerShares[2], frostRefreshed.SignerShares[4]},
		frostMsg,
	)
	if err != nil {
		return FrontierV160Report{}, err
	}

	deskExposureMatrix := [][]int64{
		{420, -180, 95, 310},
		{-120, 340, -45, 190},
		{200, -60, 150, -100},
	}
	spdzRep, err := mpc.ComputeConfidentialNetExposureSPDZ(deskExposureMatrix)
	if err != nil {
		return FrontierV160Report{}, err
	}
	spdzMACOK := spdzRep.MACTranscript != nil && spdzRep.MACTranscript.TotalSigma.IsZero()

	bfvParams := fhe.DefaultBFVParams()
	bfvEnc, err := fhe.NewBFVEncoder(bfvParams)
	if err != nil {
		return FrontierV160Report{}, err
	}
	bfvKeys, err := fhe.BFVKeyGen(bfvParams)
	if err != nil {
		return FrontierV160Report{}, err
	}
	wActive := []int64{12, 19, 7, 25, 14, 9, 31, 16}
	xActive := []int64{45, 30, 62, 18, 50, 41, 22, 35}
	wSlots := make([]int64, bfvParams.N)
	xSlots := make([]int64, bfvParams.N)
	var expectedDot int64
	for i := range wActive {
		wSlots[i] = wActive[i]
		xSlots[i] = xActive[i]
		expectedDot += wActive[i] * xActive[i]
	}
	tMod := int64(bfvParams.T)
	expectedDotModT := ((expectedDot % tMod) + tMod) % tMod

	ctW, err := fhe.BFVEncryptSIMD(bfvParams, bfvEnc, bfvKeys.PublicKey, wSlots)
	if err != nil {
		return FrontierV160Report{}, err
	}
	ctX, err := fhe.BFVEncryptSIMD(bfvParams, bfvEnc, bfvKeys.PublicKey, xSlots)
	if err != nil {
		return FrontierV160Report{}, err
	}
	ctDot, err := fhe.BFVEncryptedInnerProduct(bfvParams, ctW, ctX, bfvKeys.RelinKey, bfvKeys.RotationKeys)
	if err != nil {
		return FrontierV160Report{}, err
	}
	decSlots, err := fhe.BFVDecryptSIMD(bfvParams, bfvEnc, bfvKeys.SecretKey, ctDot)
	if err != nil {
		return FrontierV160Report{}, err
	}
	bfvAllSlotsOK := len(decSlots) == bfvParams.N
	var decryptedDotModT int64
	if len(decSlots) > 0 {
		decryptedDotModT = decSlots[0]
	}
	for _, v := range decSlots {
		if v != expectedDotModT {
			bfvAllSlotsOK = false
			break
		}
	}

	const haloDim = 8
	const haloBatch = 4
	ipaParams, err := ipa.DefaultIPAParams(haloDim)
	if err != nil {
		return FrontierV160Report{}, err
	}
	haloClaims := make([]*ipa.IPAOpeningClaim, haloBatch)
	for m := 0; m < haloBatch; m++ {
		coeffs := make([]*big.Int, haloDim)
		for j := 0; j < haloDim; j++ {
			coeffs[j] = big.NewInt(int64((m+2)*(j+3) + 5))
		}
		zPt := big.NewInt(int64(7 + 3*m))
		cl, _, cErr := ipa.ProveOpeningWithSuccinctChallengePoly(ipaParams, coeffs, zPt)
		if cErr != nil {
			return FrontierV160Report{}, cErr
		}
		haloClaims[m] = cl
	}
	haloAcc, err := ipa.FoldIPA(ipaParams, haloClaims)
	if err != nil {
		return FrontierV160Report{}, err
	}
	haloOK := ipa.VerifyAccumulatedIPA(ipaParams, haloClaims, haloAcc)

	// 5. Track D: Unified Basel III Pillar-1 Market Risk (FRTB SBM + DRC + RRAO, ledger v0.10.0)
	//    & Exact int64 Ledger Margin Hold on deterministic account lab:<mode>:v160:<run_id>:cash
	scaleFactor := max(int64(1), notional/1_000_000)
	pillar1Rep, err := ledger.ComputeFRTBPillar1Capital(ledger.FRTBPillar1Portfolio{
		PortfolioID:          "EQ-LAB-WAVE6-" + runID,
		ReportingCurrency:    ccy,
		LiquidFXPairs:        map[string]bool{"EURUSD": true, "USDJPY": true},
		LiquidGIRRCurrencies: map[string]bool{"USD": true, "EUR": true},
		Sensitivities: []ledger.FRTBSensitivity{
			{InstrumentID: "fx-spot-eurusd", RiskClass: ledger.FRTBRiskClassFX, RiskMeasure: ledger.FRTBMeasureDelta, Bucket: "EUR", RiskFactor: "EURUSD", SensitivityMinor: 42_000 * scaleFactor},
			{InstrumentID: "fx-opt-eurusd", RiskClass: ledger.FRTBRiskClassFX, RiskMeasure: ledger.FRTBMeasureVega, Bucket: "EUR", RiskFactor: "EURUSD", OptionMaturity: "1Y", SensitivityMinor: 11_500 * scaleFactor},
			{InstrumentID: "fx-curv-eurusd", RiskClass: ledger.FRTBRiskClassFX, RiskMeasure: ledger.FRTBMeasureCurvature, Bucket: "EUR", RiskFactor: "EURUSD", SensitivityMinor: 42_000 * scaleFactor, UpwardShockPnLMinor: 5_400 * scaleFactor, DownwardShockPnLMinor: -8_100 * scaleFactor},
			{InstrumentID: "irs-usd-5y", RiskClass: ledger.FRTBRiskClassGIRR, RiskMeasure: ledger.FRTBMeasureDelta, Bucket: "USD", RiskFactor: "USD_OIS", Curve: "OIS", Tenor: "5Y", SensitivityMinor: 95_000 * scaleFactor},
			{InstrumentID: "cds-ig-5y", RiskClass: ledger.FRTBRiskClassCSR, RiskMeasure: ledger.FRTBMeasureDelta, Bucket: "IG_CORP", RiskFactor: "ISSUER_ALPHA", Curve: "CDS", Tenor: "5Y", SensitivityMinor: 28_000 * scaleFactor},
		},
		DRCPositions: []ledger.FRTBDRCPosition{
			{PositionID: "drc-corp-alpha-sen", ObligorID: "CORP_ALPHA", Bucket: ledger.FRTBDRCBucketCorporate, CreditRating: ledger.FRTBRatingBBB, Seniority: ledger.FRTBDRCSenioritySenior, Direction: ledger.FRTBDRCLong, Currency: ccy, NotionalMinor: 600_000 * scaleFactor},
			{PositionID: "drc-corp-alpha-eq-hedge", ObligorID: "CORP_ALPHA", Bucket: ledger.FRTBDRCBucketCorporate, CreditRating: ledger.FRTBRatingBBB, Seniority: ledger.FRTBDRCSeniorityEquity, Direction: ledger.FRTBDRCShort, Currency: ccy, NotionalMinor: 160_000 * scaleFactor},
			{PositionID: "drc-corp-beta-sub", ObligorID: "CORP_BETA", Bucket: ledger.FRTBDRCBucketCorporate, CreditRating: ledger.FRTBRatingBB, Seniority: ledger.FRTBDRCSenioritySubordinated, Direction: ledger.FRTBDRCLong, Currency: ccy, NotionalMinor: 320_000 * scaleFactor},
			{PositionID: "drc-sov-core-sen", ObligorID: "SOV_CORE", Bucket: ledger.FRTBDRCBucketSovereign, CreditRating: ledger.FRTBRatingAA, Seniority: ledger.FRTBDRCSenioritySenior, Direction: ledger.FRTBDRCLong, Currency: ccy, NotionalMinor: 500_000 * scaleFactor},
		},
		RRAOPositions: []ledger.FRTBRRAOPosition{
			{PositionID: "rrao-exotic-varswap", Category: ledger.FRTBRRAOExoticUnderlying, Description: "Cross-currency corridor variance swap", Currency: ccy, NotionalMinor: 240_000 * scaleFactor},
			{PositionID: "rrao-other-barrier", Category: ledger.FRTBRRAOOtherResidual, Description: "Double-no-touch FX digital barrier", Currency: ccy, NotionalMinor: 400_000 * scaleFactor},
		},
	})
	if err != nil {
		return FrontierV160Report{}, err
	}

	// Combine exact Pillar-1 (SBM + DRC + RRAO) capital with exact big.Rat risk uplift from
	// Nodal DG Stoker shock wave speed and confidential SPDZ HHI concentration bps.
	dgShockSurchargeRat := new(big.Rat).Mul(
		big.NewRat(notional, 1),
		new(big.Rat).SetFloat64(0.012*math.Abs(shockRep.ExactStoker.ShockSpeedS)),
	)
	spdzHHISurchargeRat := new(big.Rat).Mul(
		big.NewRat(notional, 1),
		big.NewRat(spdzRep.HHIConcentrationBps, 1_000_000),
	)
	totalHoldRat := new(big.Rat).SetInt64(pillar1Rep.TotalPillar1CapitalMinor)
	totalHoldRat.Add(totalHoldRat, dgShockSurchargeRat)
	totalHoldRat.Add(totalHoldRat, spdzHHISurchargeRat)
	holdMinor, err := CeilingMinorFromBigRat(totalHoldRat)
	if err != nil {
		return FrontierV160Report{}, err
	}
	if holdMinor <= 0 {
		holdMinor = pillar1Rep.TotalPillar1CapitalMinor
	}

	const seedCashMinor int64 = 17_500_000 // $175,000.00 seed desk reserve in minor units
	acctMode := strings.TrimSpace(mode)
	if acctMode == "" {
		acctMode = "standalone"
	}
	cashAcct := fmt.Sprintf("lab:%s:v160:%s:cash", acctMode, runID)
	holdAcct := fmt.Sprintf("lab:%s:v160:%s:hold", acctMode, runID)
	if led.Balance(cashAcct)+led.Balance(holdAcct) == 0 {
		if _, err := led.Mint("mint-v160-"+acctMode+"-"+runID, cashAcct, seedCashMinor); err != nil {
			return FrontierV160Report{}, err
		}
	}
	if _, err := led.CommitTransaction(ledger.Transaction{
		TxID:           "tx-v160-hold-" + acctMode + "-" + runID,
		IdempotencyKey: "idem-v160-hold-" + acctMode + "-" + runID,
		Description:    "v160-frtb-pillar1-dg-spdz-margin-hold",
		Postings: []ledger.Posting{
			{AccountID: cashAcct, Type: ledger.EntryDebit, AmountCents: holdMinor, Currency: ccy},
			{AccountID: holdAcct, Type: ledger.EntryCredit, AmountCents: holdMinor, Currency: ccy},
		},
	}); err != nil {
		return FrontierV160Report{}, err
	}
	postCash := led.Balance(cashAcct)
	postHold := led.Balance(holdAcct)
	conserved := (postCash+postHold == seedCashMinor) &&
		(postHold == holdMinor) &&
		(postCash+holdMinor == seedCashMinor)

	allOK := dhRep.AllChecksPassed &&
		yonedaOK &&
		compSA.ID == "settle_and_archive" &&
		octRep.OctagonConservationCertified &&
		octRep.OctagonAccountBoundsCertified &&
		intervalLosesOK &&
		buchiRep.AllChecksPassed &&
		len(lassoPrefix) > 0 &&
		len(lassoCycle) > 0 &&
		specRep.OrderVerified &&
		shockRep.PositivityVerified &&
		shockRep.MassConservationVerified &&
		shockRep.Simulation.MassDriftAbs < 1e-12 &&
		shockRep.NonOscillatoryVerified &&
		shockRep.StokerAgreementVerified &&
		pintRep.FCFFewerIterationsThanParareal &&
		pintRep.FCFSmallerContractionFactor &&
		pintRep.AllTrajectoriesMatchSerialFine &&
		frostInitOK &&
		pubKeyPreserved &&
		frostRefreshedOK &&
		spdzMACOK &&
		spdzRep.HHIConcentrationBps > 0 &&
		bfvAllSlotsOK &&
		decryptedDotModT == expectedDotModT &&
		haloOK &&
		pillar1Rep.SBMCapitalMinor > 0 &&
		pillar1Rep.DRCCapitalMinor > 0 &&
		pillar1Rep.RRAOCapitalMinor > 0 &&
		pillar1Rep.TotalPillar1CapitalMinor == pillar1Rep.SBMCapitalMinor+pillar1Rep.DRCCapitalMinor+pillar1Rep.RRAOCapitalMinor &&
		conserved

	return FrontierV160Report{
		Mode:                             mode,
		RunID:                            runID,
		Currency:                         ccy,
		DirectedIntervalLatticeOK:        dhRep.DirectedIntervalLatticeVerified,
		DirectedPathReversalRejectedOK:   dhRep.PathReversalRejected,
		DirectedCosimplicialIdentitiesOK: dhRep.CosimplicialIdentitiesVerified,
		DirectedSegalInnerHornOK:         dhRep.SegalInnerHornBijectionVerified,
		DirectedSegalCompositeID:         compSA.ID,
		DirectedDelta3WitnessCount:       dhRep.Delta3AssociativityWitnessCount,
		DirectedNonInvertibilityOK:       dhRep.DirectedNonInvertibilityVerified,
		DirectedReversibleCoreMorphisms:  dhRep.ReversibleCoreMorphismCount,
		DirectedReversibleCoreGroupoidOK: dhRep.ReversibleCoreKanGroupoidVerified,
		DirectedYonedaBijectionOK:        yonedaOK,
		DirectedHoTTAllChecksPassed:      dhRep.AllChecksPassed,
		OctagonTotalSupply:               octRep.TotalSupply,
		OctagonExitSumLow:                octRep.OctagonExitSumAB.Low,
		OctagonExitSumHigh:               octRep.OctagonExitSumAB.High,
		OctagonConservationCertifiedOK:   octRep.OctagonConservationCertified,
		OctagonAccountBoundsCertifiedOK:  octRep.OctagonAccountBoundsCertified,
		IntervalLosesConservationOK:      intervalLosesOK,
		BuchiFairSettlementLiveOK:        buchiRep.FairLivenessHolds,
		BuchiUnfairStarvationDetectedOK:  buchiRep.UnfairLivenessViolated,
		BuchiStarvationLassoPrefix:       lassoPrefix,
		BuchiStarvationLassoCycle:        lassoCycle,
		BuchiStrongCompassionRestoresOK:  buchiRep.UnfairStrongCompassionHolds,
		BuchiAllChecksPassed:             buchiRep.AllChecksPassed,
		DGSpectralOrderP:                 specRep.OrderP,
		DGSpectralAverageOrderL2:         specRep.AverageOrderL2,
		DGSpectralOrderVerifiedOK:        specRep.OrderVerified,
		DGShockOrderP:                    shockRep.Simulation.OrderP,
		DGGridX:                          shockRep.Simulation.CellCenters,
		DGDepthH:                         shockRep.Simulation.CellAvgH,
		DGMomentumQ:                      shockRep.Simulation.CellAvgQ,
		DGExactStokerH:                   stokerH,
		DGMinNodalDepth:                  shockRep.Simulation.MinNodalDepth,
		DGMassDriftAbs:                   shockRep.Simulation.MassDriftAbs,
		DGStokerL1ErrorDepth:             shockRep.StokerL1ErrorDepth,
		DGShockSpeedS:                    shockRep.ExactStoker.ShockSpeedS,
		DGPositivityVerifiedOK:           shockRep.PositivityVerified,
		DGMassConservationOK:             shockRep.MassConservationVerified,
		DGNonOscillatoryOK:               shockRep.NonOscillatoryVerified,
		DGStokerAgreementOK:              shockRep.StokerAgreementVerified,
		PinTPararealIterations:           pintRep.PararealResult.Iterations,
		PinTMGRITFCF2LIterations:         pintRep.MGRITFCFResult.Iterations,
		PinTMGRITFCF3LIterations:         pintRep.MGRITMultiLevelFCFResult.Iterations,
		PinTPararealResiduals:            pintRep.PararealResult.ResidualHistoryLInf,
		PinTMGRITFCF2LResiduals:          pintRep.MGRITFCFResult.ResidualHistoryLInf,
		PinTMGRITFCF3LResiduals:          pintRep.MGRITMultiLevelFCFResult.ResidualHistoryLInf,
		PinTPararealMeanFactor:           parMeanFactor,
		PinTMGRITFCF2LMeanFactor:         pintRep.MGRITFCFResult.MeanContractionFactor,
		PinTMGRITFCF3LMeanFactor:         pintRep.MGRITMultiLevelFCFResult.MeanContractionFactor,
		PinTFCFFasterThanParareal:        pintRep.FCFFewerIterationsThanParareal,
		PinTAllMatchSerialFineOK:         pintRep.AllTrajectoriesMatchSerialFine,
		FROSTThreshold:                   frostKG.GroupPublic.Threshold,
		FROSTParticipants:                frostKG.GroupPublic.NumParticipants,
		FROSTInitialSignVerifiedOK:       frostInitOK,
		FROSTRefreshPreservedPubKeyOK:    pubKeyPreserved,
		FROSTRefreshedSignVerifiedOK:     frostRefreshedOK,
		SPDZNumInstitutions:              spdzRep.NumInstitutions,
		SPDZNumCounterparties:            spdzRep.NumCounterparties,
		SPDZNetExposures:                 spdzRep.NetPositions,
		SPDZGrossNetExposure:             spdzRep.GrossNetExposure,
		SPDZHHIConcentrationBps:          spdzRep.HHIConcentrationBps,
		SPDZMACCheckVerifiedOK:           spdzMACOK,
		BFVRingDegreeN:                   bfvParams.N,
		BFVPlaintextModulusT:             bfvParams.T,
		BFVExpectedInnerProductModT:      expectedDotModT,
		BFVDecryptedInnerProductModT:     decryptedDotModT,
		BFVAllSIMDSlotsExactOK:           bfvAllSlotsOK,
		HaloNumClaimsFolded:              haloAcc.NumClaims,
		HaloPolyDimension:                ipaParams.Dimension,
		HaloAlphaChallengeHex:            haloAcc.AlphaChallenge.Text(16),
		HaloAccumulatedVerifiedOK:        haloOK,
		SBMCapitalChargeMinor:            pillar1Rep.SBMCapitalMinor,
		DRCCapitalChargeMinor:            pillar1Rep.DRCCapitalMinor,
		RRAOCapitalChargeMinor:           pillar1Rep.RRAOCapitalMinor,
		TotalPillar1CapitalMinor:         pillar1Rep.TotalPillar1CapitalMinor,
		TotalPillar1RWAMinor:             pillar1Rep.TotalPillar1RWAMinor,
		FRTBBindingScenario:              string(pillar1Rep.BindingSBMScenario),
		FRTBPillar1AuditHashHex:          pillar1Rep.AuditHashHex,
		Wave6MarginRational:              totalHoldRat.RatString(),
		RequiredMarginMinor:              holdMinor,
		RequiredMarginMinorStr:           strconv.FormatInt(holdMinor, 10),
		SeedCashMinor:                    seedCashMinor,
		SeedCashMinorStr:                 strconv.FormatInt(seedCashMinor, 10),
		PostHoldCashMinor:                postCash,
		PostHoldCashMinorStr:             strconv.FormatInt(postCash, 10),
		LedgerConservationVerifiedOK:     conserved,
		AllTracksCertifiedOK:             allOK,
	}, nil
}
