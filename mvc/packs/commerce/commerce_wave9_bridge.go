package commerce

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/benders"
	"github.com/ericsonweah/rawgo/primitives/ledger"
)

// IRBLEVLEXDvPBendersRequest configures optional parameters for the Commerce Wave 9 treasury & quant endpoint.
type IRBLEVLEXDvPBendersRequest struct {
	PortfolioID string `json:"portfolio_id,omitempty"`
	ISIN        string `json:"isin,omitempty"`
}

// IRBLEVLEXDvPBendersReport summarizes end-to-end verification of Commerce Pack Wave 9:
//   - ledger v0.13.0 (Basel III CRE30-36 F-IRB/A-IRB Credit RWA, LEV30 Leverage Ratio & LEX10-40 Connected-Counterparty Large Exposures,
//     ISO 20022 sese.023.001.11 / sese.025.001.11 Atomic Securities DvP Settlement, and pacs.010.001.05 FI Direct Debit)
//   - benders v0.2.0 (Two-Stage Stochastic L-Shaped Benders Decomposition, Magnanti-Wong Pareto cuts, and Multi-Currency Collateral Pre-Positioning)
type IRBLEVLEXDvPBendersReport struct {
	LedgerVersion                      string  `json:"ledger_version"`
	BendersVersion                     string  `json:"benders_version"`
	IRBTotalEADMinor                   int64   `json:"irb_total_ead_minor"`
	IRBTotalCreditRWAMinor             int64   `json:"irb_total_credit_rwa_minor"`
	IRBTotalPillar1CapitalMinor        int64   `json:"irb_total_pillar1_capital_minor"`
	IRBCET1ShortfallDeductionMinor     int64   `json:"irb_cet1_shortfall_deduction_minor"`
	LeverageRatioBps                   int64   `json:"leverage_ratio_bps"`
	GSIBLeverageBufferBps              int64   `json:"gsib_leverage_buffer_bps"`
	LeverageBufferCompliant            bool    `json:"leverage_buffer_compliant"`
	LEXConnectedGroupCount             int     `json:"lex_connected_group_count"`
	AllLargeExposuresCompliant         bool    `json:"all_large_exposures_compliant"`
	DvPISIN                            string  `json:"dvp_isin"`
	DvPSettledQuantityUnits            int64   `json:"dvp_settled_quantity_units"`
	DvPSettledAmountMinor              int64   `json:"dvp_settled_amount_minor"`
	DvPHerstattRollbackVerified        bool    `json:"dvp_herstatt_rollback_verified"`
	DvPConfirmationXMLBytes            int     `json:"dvp_confirmation_xml_bytes"`
	Pacs010XMLBytes                    int     `json:"pacs010_xml_bytes"`
	BendersLShapedIterations           int     `json:"benders_lshaped_iterations"`
	BendersMagnantiWongStrengthened    bool    `json:"benders_magnanti_wong_strengthened"`
	BendersExtensiveFormVerified       bool    `json:"benders_extensive_form_verified"`
	CollateralTotalExpectedCost        float64 `json:"collateral_total_expected_cost"`
	CollateralPrimalDualOptimalityGap  float64 `json:"collateral_primal_dual_optimality_gap"`
	AllCertified                       bool    `json:"all_certified"`
}

// EvaluateIRBLEVLEXDvPAndBendersSuite runs the Commerce Pack Wave 9 Basel III IRB / LEV30 / LEX,
// ISO 20022 sese.023/sese.025 DvP + pacs.010 FI Direct Debit, and Stochastic Benders collateral allocation pipeline.
func EvaluateIRBLEVLEXDvPAndBendersSuite(ctx context.Context, req IRBLEVLEXDvPBendersRequest) (*IRBLEVLEXDvPBendersReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	portfolioID := strings.TrimSpace(req.PortfolioID)
	if portfolioID == "" {
		portfolioID = "PORT-WAVE9-IRB-TREASURY"
	}
	isin := strings.TrimSpace(req.ISIN)
	if isin == "" {
		isin = "US0378331005"
	}

	// 1. Ledger v0.13.0: Basel III CRE30-CRE36 IRB Credit Risk Capital & Expected-Loss Shortfall.
	irbRep, err := ledger.ComputeBaselIRBCreditRWA(ledger.IRBPortfolioInput{
		PortfolioID:       portfolioID,
		ReportingCurrency: "USD",
		Exposures: []ledger.IRBExposureInput{
			{
				ExposureID:             "EXP-CORP-FIRB-1",
				ObligorID:              "OBL-GLOBAL-IND",
				ExposureClass:          ledger.IRBClassCorporate,
				Approach:               ledger.IRBApproachFIRB,
				EADMinor:               120_000_000_00,
				PDBps:                  125, // 1.25%
				MaturityYears:          3.0,
				SpecificProvisionMinor: 400_000_00,
			},
			{
				ExposureID:             "EXP-SME-FIRB-2",
				ObligorID:              "OBL-MIDMARKET-SME",
				ExposureClass:          ledger.IRBClassCorporate,
				Approach:               ledger.IRBApproachFIRB,
				EADMinor:               45_000_000_00,
				PDBps:                  180, // 1.80%
				MaturityYears:          2.5,
				AnnualSalesMillions:    22.0,
				SpecificProvisionMinor: 150_000_00,
			},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("commerce/wave9: ComputeBaselIRBCreditRWA: %w", err)
	}
	if irbRep.TotalCreditRWAMinor <= 0 || irbRep.TotalPillar1CapitalMinor <= 0 || irbRep.AuditHashHex == "" {
		return nil, fmt.Errorf("commerce/wave9: unexpected IRB report: %+v", irbRep)
	}

	// 2. Ledger v0.13.0: Basel III LEV30 Leverage Ratio & LEX10-40 Connected-Counterparty Large Exposures.
	levLexRep, err := ledger.ComputeBaselLeverageAndLargeExposures(
		ledger.LeverageRatioInput{
			ReportingCurrency:              "USD",
			Tier1CapitalMinor:              600_000_000_00,   // $600M Tier 1
			IsGSIB:                         true,
			GSIBBucket:                     2,                // 1.5% HLA -> 75 bps leverage buffer -> 375 bps total
			OnBalanceSheetGrossAssetsMinor: 9_200_000_000_00, // $9.2B
			DerivativeRCMinor:              120_000_000_00,
			DerivativePFEMinor:             180_000_000_00,
			OBSCommitments40PctMinor:       300_000_000_00,
		},
		[]ledger.LargeExposureCounterparty{
			{
				CounterpartyID:      "CPTY-ALPHA-HOLDING",
				Name:                "Alpha Holding Corp",
				OnBalanceSheetMinor: 55_000_000_00,
				DerivativeEADMinor:  15_000_000_00,
			},
			{
				CounterpartyID:      "CPTY-ALPHA-SUPPLIER",
				Name:                "Alpha Captive Supplier",
				OnBalanceSheetMinor: 35_000_000_00,
			},
		},
		[]ledger.EconomicInterdependenceLink{
			{
				FromCounterpartyID: "CPTY-ALPHA-HOLDING",
				ToCounterpartyID:   "CPTY-ALPHA-SUPPLIER",
				DependencyTier1Bps: 650, // 6.50% >= 5.00% Tier 1 merges both into 1 connected group ($105M < 25% * $600M = $150M)
				LinkType:           "REVENUE",
			},
		},
	)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave9: ComputeBaselLeverageAndLargeExposures: %w", err)
	}
	if !levLexRep.MinimumLeverageCompliant || !levLexRep.LeverageBufferCompliant ||
		!levLexRep.AllLargeExposuresCompliant || len(levLexRep.ConnectedGroups) != 1 {
		return nil, fmt.Errorf("commerce/wave9: unexpected LEV30/LEX report: %+v", levLexRep)
	}

	// 3. Ledger v0.13.0: ISO 20022 sese.023.001.11 / sese.025.001.11 Atomic Securities DvP + pacs.010.001.05 FI Direct Debit.
	eng := ledger.NewEngine()
	for _, sp := range []ledger.AccountSpec{
		{ID: "dca:usd:buyer", Name: "Buyer USD DCA", Type: ledger.AccountLiability, Currency: "USD"},
		{ID: "dca:usd:seller", Name: "Seller USD DCA", Type: ledger.AccountLiability, Currency: "USD"},
		{ID: "dca:usd:cb_omnibus", Name: "Central Bank Omnibus", Type: ledger.AccountAsset, Currency: "USD"},
		{ID: "sfkpg:sec:seller", Name: "Seller Safekeeping", Type: ledger.AccountLiability, Currency: "JPY"},
		{ID: "sfkpg:sec:buyer", Name: "Buyer Safekeeping", Type: ledger.AccountLiability, Currency: "JPY"},
		{ID: "sfkpg:sec:csd_box", Name: "CSD Immobilized Vault", Type: ledger.AccountAsset, Currency: "JPY"},
	} {
		if err := eng.RegisterAccount(sp); err != nil {
			return nil, fmt.Errorf("commerce/wave9: RegisterAccount(%s): %w", sp.ID, err)
		}
	}
	if _, err := eng.CommitTransaction(ledger.Transaction{
		TxID:        "TX-WAVE9-SEED-CASH",
		Description: "Prefund buyer cash DCA",
		Postings: []ledger.Posting{
			{AccountID: "dca:usd:cb_omnibus", Type: ledger.EntryDebit, AmountMinor: 2_000_000_00, Currency: "USD"},
			{AccountID: "dca:usd:buyer", Type: ledger.EntryCredit, AmountMinor: 2_000_000_00, Currency: "USD"},
		},
	}); err != nil {
		return nil, fmt.Errorf("commerce/wave9: seed cash: %w", err)
	}
	if _, err := eng.CommitTransaction(ledger.Transaction{
		TxID:        "TX-WAVE9-SEED-SEC",
		Description: "Deposit custody shares",
		Postings: []ledger.Posting{
			{AccountID: "sfkpg:sec:csd_box", Type: ledger.EntryDebit, AmountMinor: 8_000, Currency: "JPY"},
			{AccountID: "sfkpg:sec:seller", Type: ledger.EntryCredit, AmountMinor: 8_000, Currency: "JPY"},
		},
	}); err != nil {
		return nil, fmt.Errorf("commerce/wave9: seed securities: %w", err)
	}

	seseDoc := ledger.Sese023Document{
		TransactionID:                "SESE023-WAVE9-001",
		CommonTradeID:                "TRD-WAVE9-8801",
		UETR:                         ledger.DeterministicUETR("commerce-wave9-sese023"),
		SecuritiesMovementType:       "DELI",
		PaymentType:                  "APMT",
		SecuritiesTxTypeCode:         "TRAD",
		TradeDate:                    "2026-11-16",
		SettlementDate:               "2026-11-17",
		ISIN:                         isin,
		SecurityDescription:          "SOVEREIGN TECH COMMON",
		QuantityType:                 "UNIT",
		QuantityUnits:                3_000,
		AccountOwnerBIC:              "CHASUS33XXX",
		SafekeepingAccountID:         "sfkpg:sec:seller",
		CashAccountOtherID:           "dca:usd:seller",
		DepositoryBIC:                "DTCYUS33XXX",
		DeliveringAgentBIC:           "CHASUS33XXX",
		DeliveringSafekeepingAccount: "sfkpg:sec:seller",
		ReceivingAgentBIC:            "CITIUS33XXX",
		ReceivingSafekeepingAccount:  "sfkpg:sec:buyer",
		SettlementCurrency:           "USD",
		SettlementAmountMinor:        750_000_00,
		CreditDebitInd:               "CRDT",
	}

	// Verify Herstatt principal-risk elimination: insufficient buyer cash leaves seller securities untouched.
	overCash := seseDoc
	overCash.TransactionID = "SESE023-WAVE9-FAIL-CASH"
	overCash.SettlementAmountMinor = 5_000_000_00
	_, failErr := ledger.SettleSecuritiesDvPSese023(eng, ledger.SecuritiesDvPSettlementRequest{
		SettlementID:        "DVP-WAVE9-FAIL-CASH",
		BuyerCashAccountID:  "dca:usd:buyer",
		SellerCashAccountID: "dca:usd:seller",
		Instruction:         &overCash,
	})
	herstattSafe := errors.Is(failErr, ledger.ErrInsufficientBalance) &&
		eng.Balance("sfkpg:sec:seller") == 8_000 &&
		eng.Balance("sfkpg:sec:buyer") == 0
	if !herstattSafe {
		return nil, fmt.Errorf("commerce/wave9: Herstatt rollback failed: err=%v seller=%d buyer=%d",
			failErr, eng.Balance("sfkpg:sec:seller"), eng.Balance("sfkpg:sec:buyer"))
	}

	rawSese023, err := ledger.EncodeISO20022Sese023(seseDoc)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave9: EncodeISO20022Sese023: %w", err)
	}
	dvpRes, err := ledger.SettleSecuritiesDvPSese023(eng, ledger.SecuritiesDvPSettlementRequest{
		SettlementID:        "DVP-WAVE9-OK-001",
		BuyerCashAccountID:  "dca:usd:buyer",
		SellerCashAccountID: "dca:usd:seller",
		RawXML:              rawSese023,
		SettledAt:           time.Date(2026, 11, 17, 15, 0, 0, 0, time.UTC),
	})
	if err != nil || !dvpRes.CashTrialBalanceOK || !dvpRes.AtomicDvPPrincipalSafeOK || len(dvpRes.ConfirmationXML) == 0 {
		return nil, fmt.Errorf("commerce/wave9: SettleSecuritiesDvPSese023 failed: res=%+v err=%v", dvpRes, err)
	}

	pacs010XML, err := ledger.EncodeISO20022Pacs010(ledger.Pacs010Document{
		MessageID:                        "MSG-PACS010-WAVE9-01",
		CreationDateTime:                 time.Date(2026, 11, 16, 14, 0, 0, 0, time.UTC),
		SettlementDate:                   "2026-11-16",
		SettlementMethod:                 "CLRG",
		ClearingSystem:                   "FDW",
		InstructingAgentBIC:              "CMEXUS33XXX",
		InstructedAgentBIC:               "CHASUS33XXX",
		TotalInterbankSettlementMinor:    125_000_00,
		TotalInterbankSettlementCurrency: "USD",
		CreditInstructions: []ledger.Pacs010CreditInstruction{
			{
				CreditID:               "CDT-CCP-VM-01",
				CreditorFIBIC:          "CMEXUS33XXX",
				CreditorFIName:         "CME Clearing House",
				CreditorAccountOtherID: "ccp:vm:usd",
				DirectDebitTxs: []ledger.Pacs010DirectDebitTx{
					{
						EndToEndID:           "E2E-PACS010-VM-001",
						UETR:                 ledger.DeterministicUETR("commerce-wave9-pacs010"),
						Currency:             "USD",
						AmountMinor:          125_000_00,
						DebtorFIBIC:          "CHASUS33XXX",
						DebtorFIName:         "Clearing Member Alpha",
						DebtorAccountOtherID: "dca:usd:buyer",
						DebtorAgentBIC:       "CHASUS33XXX",
						PurposeCode:          "MARG",
						RemittanceInfo:       "Intraday CCP Variation Margin Call",
					},
				},
			},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("commerce/wave9: EncodeISO20022Pacs010: %w", err)
	}
	parsedPacs010, err := ledger.ParseISO20022Pacs010(pacs010XML)
	if err != nil || parsedPacs010.TotalInterbankSettlementMinor != 125_000_00 {
		return nil, fmt.Errorf("commerce/wave9: ParseISO20022Pacs010 failed: parsed=%+v err=%v", parsedPacs010, err)
	}

	// 4. Benders v0.2.0: Two-Stage Stochastic L-Shaped Benders + Magnanti-Wong cut + Multi-Currency Collateral Allocation.
	stochProb := benders.StochasticBendersProblem{
		NumMaster:         2,
		MasterCost:        []float64{2.0, 3.0},
		MasterUpperBounds: []float64{10.0, 10.0},
		FixedRecourseW:    [][]float64{{1.0, -1.0}},
		Scenarios: []benders.StochasticScenario{
			{
				Name:        "calm_demand",
				Probability: 0.5,
				CostQ:       []float64{8.0, 0.0},
				W:           [][]float64{{1.0, -1.0}},
				H:           []float64{6.0},
				T:           [][]float64{{1.0, 1.0}},
			},
			{
				Name:        "surge_demand",
				Probability: 0.5,
				CostQ:       []float64{10.0, 0.0},
				W:           [][]float64{{1.0, -1.0}},
				H:           []float64{9.0},
				T:           [][]float64{{1.0, 2.0}},
			},
		},
	}
	lshapedRes, err := benders.SolveTwoStageStochasticBenders(stochProb, benders.BendersConfig{
		CutMode:             benders.CutModeMulti,
		UseMagnantiWong:     true,
		VerifyExtensiveForm: true,
	})
	if err != nil || !lshapedRes.AllCutsValidAtOptimumVerified || !lshapedRes.ExtensiveFormVerified || lshapedRes.OptimalityGap > 1e-6 {
		return nil, fmt.Errorf("commerce/wave9: SolveTwoStageStochasticBenders failed: res=%+v err=%v", lshapedRes, err)
	}

	mwCut, err := benders.GenerateMagnantiWongCut(stochProb.Scenarios[1], []float64{1.0, 2.0}, []float64{3.0, 3.0})
	if err != nil || !mwCut.ParetoStrengthened || mwCut.Kind != "optimality" {
		return nil, fmt.Errorf("commerce/wave9: GenerateMagnantiWongCut failed: cut=%+v err=%v", mwCut, err)
	}

	collRes, err := benders.OptimizeStochasticCollateralAllocation(benders.StochasticCollateralRequest{
		BaseCurrency:              "USD",
		TotalCollateralBudgetBase: 150.0,
		Currencies: []benders.CollateralCurrencySpec{
			{
				Currency:              "USD",
				SpotFXToBase:          1.0,
				CashCarryCostRate:     0.015,
				CreditLineFeeRate:     0.005,
				MaxCashCollateral:     120.0,
				MaxCreditLine:         80.0,
				MaxEmergencyLiquidity: 100.0,
				EmergencyPenaltyRate:  0.08,
			},
			{
				Currency:              "EUR",
				SpotFXToBase:          1.10,
				CashCarryCostRate:     0.012,
				CreditLineFeeRate:     0.004,
				MaxCashCollateral:     100.0,
				MaxCreditLine:         70.0,
				MaxEmergencyLiquidity: 100.0,
				EmergencyPenaltyRate:  0.08,
			},
		},
		Scenarios: []benders.CollateralStressScenario{
			{
				Name:                 "baseline_clearing",
				Probability:          0.6,
				MarginObligations:    map[string]float64{"USD": 60.0, "EUR": 45.0},
				OwnCollateralHaircut: map[string]float64{"USD": 0.01, "EUR": 0.02},
				CreditLineDrawRate:   map[string]float64{"USD": 0.03, "EUR": 0.03},
				CrossCurrencyHaircut: 0.08,
				CrossCurrencySwapCost: 0.01,
			},
			{
				Name:                 "eur_fx_squeeze",
				Probability:          0.4,
				MarginObligations:    map[string]float64{"USD": 85.0, "EUR": 80.0},
				StressedFXToBase:     map[string]float64{"USD": 1.0, "EUR": 1.18},
				OwnCollateralHaircut: map[string]float64{"USD": 0.02, "EUR": 0.05},
				CreditLineDrawRate:   map[string]float64{"USD": 0.045, "EUR": 0.05},
				CrossCurrencyHaircut: 0.08,
				CrossCurrencySwapCost: 0.015,
			},
		},
	})
	if err != nil || math.Abs(collRes.PrimalDualOptimalityGap) > 1e-6 || collRes.TotalExpectedCost <= 0 {
		return nil, fmt.Errorf("commerce/wave9: OptimizeStochasticCollateralAllocation failed: res=%+v err=%v", collRes, err)
	}

	allOK := irbRep.TotalCreditRWAMinor > 0 &&
		levLexRep.LeverageBufferCompliant &&
		levLexRep.AllLargeExposuresCompliant &&
		herstattSafe &&
		dvpRes.CashTrialBalanceOK &&
		dvpRes.AtomicDvPPrincipalSafeOK &&
		len(pacs010XML) > 0 &&
		lshapedRes.ExtensiveFormVerified &&
		mwCut.ParetoStrengthened &&
		math.Abs(collRes.PrimalDualOptimalityGap) <= 1e-6

	return &IRBLEVLEXDvPBendersReport{
		LedgerVersion:                     ledger.Version,
		BendersVersion:                    "v0.2.0",
		IRBTotalEADMinor:                  irbRep.TotalEADMinor,
		IRBTotalCreditRWAMinor:            irbRep.TotalCreditRWAMinor,
		IRBTotalPillar1CapitalMinor:       irbRep.TotalPillar1CapitalMinor,
		IRBCET1ShortfallDeductionMinor:    irbRep.CET1ShortfallDeductionMinor,
		LeverageRatioBps:                  levLexRep.LeverageRatioBps,
		GSIBLeverageBufferBps:             levLexRep.GSIBLeverageBufferBps,
		LeverageBufferCompliant:           levLexRep.LeverageBufferCompliant,
		LEXConnectedGroupCount:            len(levLexRep.ConnectedGroups),
		AllLargeExposuresCompliant:        levLexRep.AllLargeExposuresCompliant,
		DvPISIN:                           dvpRes.ISIN,
		DvPSettledQuantityUnits:           dvpRes.SettledQuantityUnits,
		DvPSettledAmountMinor:             dvpRes.SettledAmountMinor,
		DvPHerstattRollbackVerified:       herstattSafe,
		DvPConfirmationXMLBytes:           len(dvpRes.ConfirmationXML),
		Pacs010XMLBytes:                   len(pacs010XML),
		BendersLShapedIterations:          lshapedRes.Iterations,
		BendersMagnantiWongStrengthened:   mwCut.ParetoStrengthened,
		BendersExtensiveFormVerified:      lshapedRes.ExtensiveFormVerified,
		CollateralTotalExpectedCost:       collRes.TotalExpectedCost,
		CollateralPrimalDualOptimalityGap: collRes.PrimalDualOptimalityGap,
		AllCertified:                      allOK,
	}, nil
}
