package commerce

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/ericsonweah/rawgo/primitives/dkg"
	"github.com/ericsonweah/rawgo/primitives/fhe"
	"github.com/ericsonweah/rawgo/primitives/ipa"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/mpc"
)

// FRTBPillar1FROSTSPDZBFVRiskReport summarizes the Wave 6 institutional capital, threshold custody,
// multiparty confidential netting, homomorphic risk dot-product, and Halo IPA folding certification:
//   - ledger v0.10.0 Basel III FRTB Pillar-1 (MAR21 SBM + MAR22 DRC + MAR23 RRAO) + camt.054.001.08 BCBS 248 intraday ladder
//   - dkg v0.2.0 RFC 9591 (3,5) FROST threshold Schnorr keygen, 2-round sign/verify, & proactive zero-secret refresh
//   - mpc v0.2.0 active SPDZ MACCheck confidential net exposure + NIST P-256 ECDH Private Set Intersection
//   - fhe v0.2.0 Ring-LWE BFV NTT SIMD batching, relinearization, & Galois encrypted inner product
//   - ipa v0.2.0 Halo-style succinct polynomial commitment folding (FoldIPA + VerifyAccumulatedIPA)
type FRTBPillar1FROSTSPDZBFVRiskReport struct {
	Pillar1                        *ledger.FRTBPillar1Report             `json:"pillar1"`
	Camt054XMLBytes                int                                   `json:"camt054_xml_bytes"`
	IntradayLadder                 *ledger.BCBS248IntradayLadderReport   `json:"intraday_ladder"`
	FROSTThreshold                 int                                   `json:"frost_threshold"`
	FROSTParticipants              int                                   `json:"frost_participants"`
	FROSTInitialSignatureVerified  bool                                  `json:"frost_initial_signature_verified"`
	FROSTRefreshPreservedGroupKey  bool                                  `json:"frost_refresh_preserved_group_key"`
	FROSTPostRefreshVerified       bool                                  `json:"frost_post_refresh_verified"`
	SPDZNetExposure                *mpc.ConfidentialNetExposureReport    `json:"spdz_net_exposure"`
	ECDHPSIIntersection            []string                              `json:"ecdh_psi_intersection"`
	BFVExpectedInnerProductModT    int64                                 `json:"bfv_expected_inner_product_mod_t"`
	BFVDecryptedInnerProductSlot0  int64                                 `json:"bfv_decrypted_inner_product_slot0"`
	BFVInnerProductExactMatch      bool                                  `json:"bfv_inner_product_exact_match"`
	IPAFoldedClaimsCount           int                                   `json:"ipa_folded_claims_count"`
	IPAAccumulatedVerified         bool                                  `json:"ipa_accumulated_verified"`
	AllCertified                   bool                                  `json:"all_certified"`
}

func signWithFROSTSubset(out *dkg.FROSTKeyGenOutput, subsetIdx []int, msg []byte) (bool, error) {
	nonces := make([]*dkg.FROSTSigningNonces, len(subsetIdx))
	comms := make([]dkg.FROSTCommitment, len(subsetIdx))
	for i, idx := range subsetIdx {
		n, c, err := dkg.FROSTRound1Commit(out.SignerShares[idx])
		if err != nil {
			return false, err
		}
		nonces[i] = n
		comms[i] = c
	}
	sigShares := make([]dkg.FROSTSignatureShare, len(subsetIdx))
	for i, idx := range subsetIdx {
		sh, err := dkg.FROSTRound2SignShare(
			out.SignerShares[idx],
			nonces[i],
			msg,
			comms,
			out.GroupPublic.GroupPublicKey,
			out.GroupPublic.Threshold,
		)
		if err != nil {
			return false, err
		}
		sigShares[i] = sh
	}
	sig, cheaters, err := dkg.FROSTAggregate(out.GroupPublic, msg, comms, sigShares)
	if err != nil || len(cheaters) > 0 {
		return false, fmt.Errorf("FROSTAggregate failed (cheaters=%v): %w", cheaters, err)
	}
	return dkg.FROSTVerify(out.GroupPublic.GroupPublicKey, msg, sig), nil
}

// DefaultWave6FRTBPillar1Portfolio constructs a representative Basel III MAR21 SBM + MAR22 DRC + MAR23 RRAO trading book.
func DefaultWave6FRTBPillar1Portfolio() ledger.FRTBPillar1Portfolio {
	return ledger.FRTBPillar1Portfolio{
		PortfolioID:          "WAVE6-PILLAR1-BOOK-01",
		ReportingCurrency:    "USD",
		LiquidFXPairs:        map[string]bool{"EURUSD": true, "USDJPY": true},
		LiquidGIRRCurrencies: map[string]bool{"USD": true, "EUR": true},
		Sensitivities: []ledger.FRTBSensitivity{
			{
				InstrumentID:     "FX-FWD-EURUSD",
				RiskClass:        "FX",
				RiskMeasure:      "DELTA",
				Bucket:           "EUR",
				RiskFactor:       "EURUSD",
				SensitivityMinor: 250_000_00,
			},
			{
				InstrumentID:     "IRS-USD-5Y",
				RiskClass:        "GIRR",
				RiskMeasure:      "DELTA",
				Bucket:           "USD",
				RiskFactor:       "USD_OIS",
				Curve:            "OIS",
				Tenor:            "5Y",
				SensitivityMinor: 120_000_00,
			},
			{
				InstrumentID:     "CDS-ACME-5Y",
				RiskClass:        "CSR",
				RiskMeasure:      "DELTA",
				Bucket:           "3",
				RiskFactor:       "ACME_CORP",
				Curve:            "CDS",
				Tenor:            "5Y",
				SensitivityMinor: 85_000_00,
			},
		},
		DRCPositions: []ledger.FRTBDRCPosition{
			{
				PositionID:    "BOND-CORP-LONG-1",
				ObligorID:     "OBLIGOR-ACME",
				Bucket:        ledger.FRTBDRCBucketCorporate,
				CreditRating:  ledger.FRTBRatingA,
				Seniority:     ledger.FRTBDRCSenioritySenior,
				Direction:     ledger.FRTBDRCLong,
				Currency:      "USD",
				NotionalMinor: 500_000_00,
				MaturityYears: 3.0,
			},
			{
				PositionID:    "CDS-CORP-SHORT-1",
				ObligorID:     "OBLIGOR-ACME",
				Bucket:        ledger.FRTBDRCBucketCorporate,
				CreditRating:  ledger.FRTBRatingA,
				Seniority:     ledger.FRTBDRCSenioritySenior,
				Direction:     ledger.FRTBDRCShort,
				Currency:      "USD",
				NotionalMinor: 200_000_00,
				IsDerivative:  true,
				MaturityYears: 3.0,
			},
			{
				PositionID:    "SOV-AA-LONG-1",
				ObligorID:     "OBLIGOR-SOV-EU",
				Bucket:        ledger.FRTBDRCBucketSovereign,
				CreditRating:  ledger.FRTBRatingAA,
				Seniority:     ledger.FRTBDRCSenioritySenior,
				Direction:     ledger.FRTBDRCLong,
				Currency:      "USD",
				NotionalMinor: 1_000_000_00,
				MaturityYears: 5.0,
			},
		},
		RRAOPositions: []ledger.FRTBRRAOPosition{
			{
				PositionID:    "VAR-SWAP-EXOTIC-01",
				Category:      ledger.FRTBRRAOExoticUnderlying,
				Description:   "Dispersion / correlation swap",
				Currency:      "USD",
				NotionalMinor: 300_000_00, // 1.0% = 3,000.00
			},
			{
				PositionID:    "BARRIER-FX-OPT-01",
				Category:      ledger.FRTBRRAOOtherResidual,
				Description:   "Double knock-out FX barrier option",
				Currency:      "USD",
				NotionalMinor: 400_000_00, // 0.1% = 400.00
			},
		},
	}
}

// DefaultWave6Camt054Document constructs a canonical ISO 20022 camt.054.001.08 intraday notification schedule.
func DefaultWave6Camt054Document() *ledger.BankToCustomerDebitCreditNotificationV08 {
	day := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	return &ledger.BankToCustomerDebitCreditNotificationV08{
		MessageID:        "CAMT054-WAVE6-MSG-001",
		CreationDateTime: day.Add(17*time.Hour + 30*time.Minute),
		Notifications: []ledger.Camt054V08NotificationBlock{
			{
				NotificationID:   "NTF-WAVE6-USD-01",
				CreationDateTime: day.Add(17*time.Hour + 30*time.Minute),
				AccountOtherID:   "FEDWIRE-CUST-009182",
				Currency:         "USD",
				ServicerBIC:      "CHASUS33XXX",
				Entries: []ledger.Camt054IntradayEntry{
					{
						EntryRef:               "NTRY-0900-CLS-OUT",
						Currency:               "USD",
						AmountMinor:            400_000_00,
						CreditDebitInd:         "DBIT",
						Status:                 "BOOK",
						BookingDate:            day.Add(9*time.Hour + 15*time.Minute),
						ValueDate:              day.Add(9*time.Hour + 15*time.Minute),
						EndToEndID:             "E2E-CLS-PAYIN-01",
						UETR:                   "97ed4827-7b6f-4491-a06f-b548d5a7512d",
						TimeSpecificObligation: true,
					},
					{
						EntryRef:       "NTRY-1100-RTGS-IN",
						Currency:       "USD",
						AmountMinor:    650_000_00,
						CreditDebitInd: "CRDT",
						Status:         "BOOK",
						BookingDate:    day.Add(11*time.Hour + 30*time.Minute),
						ValueDate:      day.Add(11*time.Hour + 30*time.Minute),
						EndToEndID:     "E2E-RTGS-RECV-02",
						UETR:           "46ed4827-7b6f-4491-a06f-b548d5a7512e",
					},
					{
						EntryRef:       "NTRY-1430-RTGS-OUT",
						Currency:       "USD",
						AmountMinor:    200_000_00,
						CreditDebitInd: "DBIT",
						Status:         "BOOK",
						BookingDate:    day.Add(14*time.Hour + 30*time.Minute),
						ValueDate:      day.Add(14*time.Hour + 30*time.Minute),
						EndToEndID:     "E2E-MARGIN-CALL-03",
						UETR:           "58ed4827-7b6f-4491-a06f-b548d5a7512f",
					},
				},
			},
		},
	}
}

// EvaluateFRTBPillar1FROSTSPDZAndBFVRisk executes the full Wave 6 institutional quant & cryptographic risk suite.
func EvaluateFRTBPillar1FROSTSPDZAndBFVRisk(ctx context.Context) (*FRTBPillar1FROSTSPDZBFVRiskReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// 1. Ledger v0.10.0: Unified FRTB Pillar-1 (SBM + DRC + RRAO) + ISO 20022 camt.054.001.08 BCBS 248 Intraday Ladder.
	pillar1, err := ledger.ComputeFRTBPillar1Capital(DefaultWave6FRTBPillar1Portfolio())
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: ComputeFRTBPillar1Capital: %w", err)
	}
	if pillar1.SBMCapitalMinor <= 0 || pillar1.DRCCapitalMinor <= 0 || pillar1.RRAOCapitalMinor <= 0 ||
		pillar1.TotalPillar1CapitalMinor != pillar1.SBMCapitalMinor+pillar1.DRCCapitalMinor+pillar1.RRAOCapitalMinor {
		return nil, fmt.Errorf("commerce/wave6: invalid Pillar-1 breakdown: %+v", pillar1)
	}

	camtDoc := DefaultWave6Camt054Document()
	xmlBytes, err := ledger.MarshalCamt054V08XML(camtDoc)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: MarshalCamt054V08XML: %w", err)
	}
	parsedDoc, err := ledger.ParseCamt054V08XML(xmlBytes)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: ParseCamt054V08XML: %w", err)
	}
	ladder, err := ledger.ComputeBCBS248IntradayLadder(1_000_000_00, parsedDoc.FlattenIntradayEntries())
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: ComputeBCBS248IntradayLadder: %w", err)
	}
	if ladder.MaxIntradayLiquidityUsageMinor != 400_000_00 || ladder.TimeSpecificObligationsMinor != 400_000_00 || len(ladder.HourlyWindows) != 10 {
		return nil, fmt.Errorf("commerce/wave6: unexpected BCBS 248 intraday ladder metrics: %+v", ladder)
	}

	// 2. DKG v0.2.0: (3,5) FROST threshold Schnorr keygen, 2-round sign/verify, & proactive refresh.
	frostOut, err := dkg.RunFROSTKeyGen(3, 5)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: RunFROSTKeyGen(3,5): %w", err)
	}
	custodyMsg := []byte("FRTB-PILLAR1-APPROVAL:" + pillar1.AuditHashHex)
	initOK, err := signWithFROSTSubset(frostOut, []int{0, 1, 2}, custodyMsg)
	if err != nil || !initOK {
		return nil, fmt.Errorf("commerce/wave6: initial FROST (3,5) sign/verify failed: ok=%v err=%v", initOK, err)
	}
	refreshedOut, err := dkg.FROSTRefreshShares(frostOut)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: FROSTRefreshShares: %w", err)
	}
	groupKeyPreserved := refreshedOut.GroupPublic.GroupPublicKey.Equal(frostOut.GroupPublic.GroupPublicKey)
	postRefreshOK, err := signWithFROSTSubset(refreshedOut, []int{1, 3, 4}, custodyMsg)
	if err != nil || !postRefreshOK {
		return nil, fmt.Errorf("commerce/wave6: post-refresh FROST (3,5) sign/verify failed: ok=%v err=%v", postRefreshOK, err)
	}

	// 3. MPC v0.2.0: Active SPDZ MACCheck Confidential Net Exposure + NIST P-256 ECDH-PSI.
	spdzRep, err := mpc.ComputeConfidentialNetExposureSPDZ([][]int64{
		{150, -80, 40, 25},
		{-50, 120, -15, 35},
		{20, -10, 30, -60},
	})
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: ComputeConfidentialNetExposureSPDZ: %w", err)
	}
	if spdzRep.MACTranscript == nil || !spdzRep.MACTranscript.TotalSigma.IsZero() {
		return nil, errors.New("commerce/wave6: SPDZ MACCheck transcript did not verify")
	}
	psiRes, err := mpc.RunECDHPrivateSetIntersection(
		[]string{"LEI-BANK-ALPHA", "LEI-CLEARING-CCP1", "LEI-FUND-OMEGA", "LEI-SOV-TREASURY"},
		[]string{"LEI-DEALER-BETA", "LEI-CLEARING-CCP1", "LEI-SOV-TREASURY", "LEI-HEDGE-ZETA"},
	)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: RunECDHPrivateSetIntersection: %w", err)
	}
	if psiRes.Cardinality != 2 {
		return nil, fmt.Errorf("commerce/wave6: expected ECDH-PSI cardinality 2, got %+v", psiRes)
	}

	// 4. FHE v0.2.0: Ring-LWE BFV NTT SIMD batching + relinearization + Galois encrypted inner product.
	bfvParams := fhe.DefaultBFVParams()
	bfvEnc, err := fhe.NewBFVEncoder(bfvParams)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: NewBFVEncoder: %w", err)
	}
	bfvKeys, err := fhe.BFVKeyGen(bfvParams)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: BFVKeyGen: %w", err)
	}
	weights := []int64{12, 7, 19, 5, 11, 3, 8, 14}
	exposures := []int64{10, 20, 5, 16, 4, 25, 9, 6}
	var expectedDot int64
	for i := range weights {
		expectedDot += weights[i] * exposures[i]
	}
	expectedDotModT := expectedDot % int64(bfvParams.T)

	ctW, err := fhe.BFVEncryptSIMD(bfvParams, bfvEnc, bfvKeys.PublicKey, weights)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: BFVEncryptSIMD(weights): %w", err)
	}
	ctX, err := fhe.BFVEncryptSIMD(bfvParams, bfvEnc, bfvKeys.PublicKey, exposures)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: BFVEncryptSIMD(exposures): %w", err)
	}
	ctInner, err := fhe.BFVEncryptedInnerProduct(bfvParams, ctW, ctX, bfvKeys.RelinKey, bfvKeys.RotationKeys)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: BFVEncryptedInnerProduct: %w", err)
	}
	decSlots, err := fhe.BFVDecryptSIMD(bfvParams, bfvEnc, bfvKeys.SecretKey, ctInner)
	if err != nil || len(decSlots) == 0 {
		return nil, fmt.Errorf("commerce/wave6: BFVDecryptSIMD: %w", err)
	}
	bfvExact := decSlots[0] == expectedDotModT && decSlots[bfvParams.N/2] == expectedDotModT
	if !bfvExact {
		return nil, fmt.Errorf("commerce/wave6: BFV inner product mismatch got=%d want=%d", decSlots[0], expectedDotModT)
	}

	// 5. IPA v0.2.0: Halo-style succinct polynomial commitment folding (FoldIPA + VerifyAccumulatedIPA).
	ipaParams, err := ipa.DefaultIPAParams(8)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: DefaultIPAParams(8): %w", err)
	}
	_, poly1, err := ipa.CommitPolynomialInt64(ipaParams, []int64{3, 1, 4, 1, 5, 9, 2, 6})
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: CommitPolynomialInt64(poly1): %w", err)
	}
	_, poly2, err := ipa.CommitPolynomialInt64(ipaParams, []int64{2, 7, 1, 8, 2, 8, 1, 8})
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: CommitPolynomialInt64(poly2): %w", err)
	}
	claim1, _, err := ipa.ProveOpeningWithSuccinctChallengePoly(ipaParams, poly1, big.NewInt(13))
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: ProveOpening(claim1): %w", err)
	}
	claim2, _, err := ipa.ProveOpeningWithSuccinctChallengePoly(ipaParams, poly2, big.NewInt(29))
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: ProveOpening(claim2): %w", err)
	}
	claims := []*ipa.IPAOpeningClaim{claim1, claim2}
	accInst, err := ipa.FoldIPA(ipaParams, claims)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave6: FoldIPA: %w", err)
	}
	ipaVerified := ipa.VerifyAccumulatedIPA(ipaParams, claims, accInst)
	if !ipaVerified {
		return nil, errors.New("commerce/wave6: VerifyAccumulatedIPA returned false")
	}

	return &FRTBPillar1FROSTSPDZBFVRiskReport{
		Pillar1:                       pillar1,
		Camt054XMLBytes:               len(xmlBytes),
		IntradayLadder:                ladder,
		FROSTThreshold:                3,
		FROSTParticipants:             5,
		FROSTInitialSignatureVerified: initOK,
		FROSTRefreshPreservedGroupKey: groupKeyPreserved,
		FROSTPostRefreshVerified:      postRefreshOK,
		SPDZNetExposure:               spdzRep,
		ECDHPSIIntersection:           psiRes.Intersection,
		BFVExpectedInnerProductModT:   expectedDotModT,
		BFVDecryptedInnerProductSlot0: decSlots[0],
		BFVInnerProductExactMatch:     bfvExact,
		IPAFoldedClaimsCount:          len(claims),
		IPAAccumulatedVerified:        ipaVerified,
		AllCertified: initOK && groupKeyPreserved && postRefreshOK &&
			spdzRep.MACTranscript.TotalSigma.IsZero() && psiRes.Cardinality == 2 &&
			bfvExact && ipaVerified,
	}, nil
}
