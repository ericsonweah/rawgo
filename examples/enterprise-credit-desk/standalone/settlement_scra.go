package standalone

import (
	"fmt"
	"time"

	"github.com/ericsonweah/rawgo/primitives/ledger"
)

// SettlementAndSCRASummary captures the deterministic NACHA ACH, ISO 20022 pain.001 / camt.053
// 3-way reconciliation, SCRA 50 U.S.C. § 3937 6.00% active-duty recast, and state usury /
// anti-pyramiding compliance results served identically by standalone.Desk and CreditDeskMVCApp.
type SettlementAndSCRASummary struct {
	CompliantCapReport  *ledger.RegulatoryComplianceReport    `json:"compliant_cap_report"`
	RejectedUsuryReport *ledger.RegulatoryComplianceReport    `json:"rejected_usury_report"`
	SCRAResult          *ledger.SCRAProtectionResult          `json:"scra_result"`
	NACHARaw            string                                `json:"nacha_raw"`
	NACHARecordCount    int                                   `json:"nacha_record_count"`
	Pain001XML          string                                `json:"pain001_xml"`
	Reconciliation      *ledger.SettlementReconciliationReport `json:"reconciliation"`
	TrialBalance        *ledger.TrialBalanceReport            `json:"trial_balance"`
}

// RunSettlementAndSCRASuite executes a deterministic end-to-end institutional settlement and
// consumer-protection workflow using ONLY RawGo's standalone primitives/ledger package.
func RunSettlementAndSCRASuite() (*SettlementAndSCRASummary, error) {
	gl := ledger.NewGeneralLedger()
	servicer := ledger.NewLoanServicer()

	coa := []ledger.AccountSpec{
		{ID: "asset:operating_cash", Name: "Settlement Operating Cash", Type: ledger.AccountAsset, Currency: "USD"},
		{ID: "asset:cash_in_transit", Name: "ACH & Wire Cash in Transit", Type: ledger.AccountAsset, Currency: "USD"},
		{ID: "asset:loans_receivable", Name: "Serviced Loans Principal Receivable", Type: ledger.AccountAsset, Currency: "USD"},
		{ID: "asset:accrued_interest", Name: "Serviced Accrued Interest Receivable", Type: ledger.AccountAsset, Currency: "USD"},
		{ID: "asset:fees_receivable", Name: "Serviced Fees & NSF Receivable", Type: ledger.AccountAsset, Currency: "USD"},
		{ID: "contra_asset:unamortized_fees", Name: "Unamortized Origination Points", Type: ledger.AccountContraAsset, Currency: "USD"},
		{ID: "liab:escrow_payable", Name: "Borrower Escrow & Refund Payable", Type: ledger.AccountLiability, Currency: "USD"},
		{ID: "liab:unapplied_cash", Name: "Unapplied Borrower Suspense", Type: ledger.AccountLiability, Currency: "USD"},
		{ID: "equity:capital", Name: "Settlement Treasury Capital", Type: ledger.AccountEquity, Currency: "USD"},
		{ID: "rev:interest_income", Name: "Loan Interest Income", Type: ledger.AccountRevenue, Currency: "USD"},
		{ID: "rev:fee_income", Name: "Servicing & NSF Fee Income", Type: ledger.AccountRevenue, Currency: "USD"},
	}
	for _, spec := range coa {
		if err := gl.RegisterAccount(spec); err != nil {
			return nil, fmt.Errorf("register account %s: %w", spec.ID, err)
		}
	}

	baseDate := time.Date(2025, time.June, 1, 0, 0, 0, 0, time.UTC)

	// Capitalize operating cash ($500,000.00 = 50,000,000 cents).
	if _, err := gl.CommitTransaction(ledger.Transaction{
		TxID:           "tx_settle_cap_001",
		IdempotencyKey: "idem_settle_cap_001",
		Description:    "Settlement operating account capitalization",
		Timestamp:      baseDate,
		Postings: []ledger.Posting{
			{AccountID: "asset:operating_cash", Type: ledger.EntryDebit, AmountCents: 50_000_000, Currency: "USD"},
			{AccountID: "equity:capital", Type: ledger.EntryCredit, AmountCents: 50_000_000, Currency: "USD"},
		},
	}); err != nil {
		return nil, fmt.Errorf("capitalize settlement ledger: %w", err)
	}

	// 1. Regulatory Usury & Anti-Pyramiding Late-Fee Guardrails.
	policy := ledger.RegulatoryCapPolicy{
		JurisdictionCode:        "US-NY-MIL",
		Description:             "NY Civil Usury + MLA 36% MAPR + CFPB Anti-Pyramiding Policy",
		Currency:                "USD",
		MaxNominalRateBps:       1600,  // 16.00% civil cap
		MaxEffectiveRegZAPRBps:  2400,  // 24.00% all-in effective APR cap
		MaxOriginationPointsBps: 300,   // 3.00% max origination points
		MaxLateFeeInstallmentBps: 500,  // 5.00% of installment
		MaxLateFeeFlatMinor:     3_500, // $35.00 max flat late fee
		MinGracePeriodDays:      15,
		ForbidPyramidalLateFees: true,
	}

	loanSpec := ledger.FixedLoanSpec{
		LoanID:          "SVC-2025-104",
		Profile:         ledger.LoanProfilePersonal,
		Currency:        "USD",
		PrincipalMinor:  2_400_000, // $24,000.00
		AnnualRateBps:   1200,      // 12.00% pre-service note rate
		TermPeriods:     36,
		PeriodsPerYear:  12,
		OriginationDate: baseDate,
		DayCount:        ledger.DayCount30_360US,
		Rounding:        ledger.RoundHalfEven,
	}

	compliantRep, err := ledger.ValidateLoanRegulatoryCaps(policy, ledger.LoanRegulatoryRequest{
		Spec:                    loanSpec,
		PeriodicServiceFeeMinor: 1_500, // $15.00/mo service fee
		LateFeeFlatMinor:        2_500, // $25.00 late fee
		GracePeriodDays:         15,
	})
	if err != nil {
		return nil, fmt.Errorf("ValidateLoanRegulatoryCaps compliant: %w", err)
	}

	predatorySpec := loanSpec
	predatorySpec.LoanID = "PRED-REJECT-999"
	predatorySpec.AnnualRateBps = 3900 // 39.00% > 16.00% & 24.00% caps
	rejectedRep, err := ledger.ValidateLoanRegulatoryCaps(policy, ledger.LoanRegulatoryRequest{
		Spec:                          predatorySpec,
		OriginationPointsFeesMinor:    150_000, // 6.25% > 3.00% cap
		LateFeeFlatMinor:              7_500,   // $75.00 > $35.00 cap
		GracePeriodDays:               5,       // 5 days < 15 days min grace
		AllowLateFeeOnUnpaidLateFee:   true,    // forbidden pyramiding
		IncludePriorFeesInLateFeeBase: true,
	})
	if err != nil {
		return nil, fmt.Errorf("ValidateLoanRegulatoryCaps rejected: %w", err)
	}

	// 2. Originate pre-service loan, collect 6 monthly periods (Jul..Dec 2025), then apply SCRA 50 U.S.C. § 3937
	// active-duty protection retroactive to 2025-10-01!
	loanAccts := ledger.LoanLedgerAccounts{
		CashAccountID:              "asset:operating_cash",
		LoanPrincipalAccountID:     "asset:loans_receivable",
		AccruedInterestAccountID:   "asset:accrued_interest",
		FeeReceivableAccountID:     "asset:fees_receivable",
		UnamortizedFeeAccountID:    "contra_asset:unamortized_fees",
		EscrowOverpaymentAccountID: "liab:escrow_payable",
		InterestIncomeAccountID:    "rev:interest_income",
		FeeIncomeAccountID:         "rev:fee_income",
	}

	if _, err := servicer.OriginateLoan(gl, loanSpec, loanAccts, ledger.LoanOriginationOptions{
		PeriodicServiceFeeMinor: 1_500,
		DisbursementTxID:        "tx_svc_disb_104",
		PostedAt:                baseDate.Add(2 * time.Hour),
		RegulatoryPolicy:        &policy,
		GracePeriodDays:         15,
		LateFeeFlatMinor:        2_500,
	}); err != nil {
		return nil, fmt.Errorf("OriginateLoan: %w", err)
	}

	if _, err := servicer.BillAndCollectThrough(
		gl,
		loanSpec.LoanID,
		time.Date(2025, time.December, 5, 0, 0, 0, 0, time.UTC),
		"tx_svc_p",
	); err != nil {
		return nil, fmt.Errorf("BillAndCollectThrough: %w", err)
	}

	scraRes, err := ledger.ApplySCRAProtection(gl, servicer, ledger.SCRAProtectionRequest{
		LoanID:                         loanSpec.LoanID,
		ActiveDutyStartDate:            time.Date(2025, time.October, 1, 0, 0, 0, 0, time.UTC),
		AsOfDate:                       time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC),
		InterestForgivenessAccountID:   "rev:interest_income",
		BorrowerRefundPayableAccountID: "liab:escrow_payable",
		ForgivenessTxID:                "tx_svc_scra_forgive_104",
	})
	if err != nil {
		return nil, fmt.Errorf("ApplySCRAProtection: %w", err)
	}

	// 3. NACHA ACH Batch Encoding & Round-Trip Parsing (PPD borrower collections + CCD corporate disbursement).
	settleDate := time.Date(2026, time.January, 15, 0, 0, 0, 0, time.UTC)
	achFile := &ledger.ACHFile{
		Header: ledger.ACHFileHeader{
			PriorityCode:             "01",
			ImmediateDestination:     "021000021",
			ImmediateOrigin:          "122105155",
			FileCreationDate:         "260115",
			FileCreationTime:         "0830",
			FileIDModifier:           "A",
			ImmediateDestinationName: "JPMORGAN CHASE FEDACH",
			ImmediateOriginName:      "MERIDIAN TREASURY DESK",
			ReferenceCode:            "SETTLE26",
		},
		Batches: []ledger.ACHBatch{
			{
				Header: ledger.ACHBatchHeader{
					ServiceClassCode:         225,
					CompanyName:              "MERIDIAN SERVICE",
					CompanyDiscretionaryData: "JAN2026",
					CompanyID:                "1943829104",
					StandardEntryClassCode:   ledger.ACHSECPPD,
					CompanyEntryDescription:  "LOAN PMT",
					CompanyDescriptiveDate:   "260115",
					EffectiveEntryDate:       "260115",
					ODFIRouting:              "122105155",
					BatchNumber:              1,
				},
				Entries: []ledger.ACHEntryDetail{
					{
						TransactionCode:  ledger.ACHCheckingDebit, // 27: $850.00 settled collection
						RDFIRouting:      "021000021",
						DFIAccountNumber: "8839201944",
						AmountMinor:      85_000,
						IndividualID:     "BRW-1001",
						IndividualName:   "ALEXANDER HAMILTON",
						TraceNumber:      "122105150000001",
					},
					{
						TransactionCode:  ledger.ACHCheckingDebit, // 27: $620.00 collection that will return R01 NSF
						RDFIRouting:      "021000021",
						DFIAccountNumber: "9940112233",
						AmountMinor:      62_000,
						IndividualID:     "BRW-1002",
						IndividualName:   "AARON BURR",
						TraceNumber:      "122105150000002",
					},
				},
			},
			{
				Header: ledger.ACHBatchHeader{
					ServiceClassCode:        220,
					CompanyName:             "MERIDIAN TREAS",
					CompanyID:               "1943829104",
					StandardEntryClassCode:  ledger.ACHSECCCD,
					CompanyEntryDescription: "CORP DRAW",
					EffectiveEntryDate:      "260115",
					ODFIRouting:             "122105155",
					BatchNumber:             2,
				},
				Entries: []ledger.ACHEntryDetail{
					{
						TransactionCode:  ledger.ACHCheckingCredit, // 22: $5,000.00 outbound draw disbursement
						RDFIRouting:      "021000021",
						DFIAccountNumber: "4400192837",
						AmountMinor:      500_000,
						IndividualID:     "CORP-77",
						IndividualName:   "APEX LOGISTICS LLC",
						TraceNumber:      "122105150000003",
						Addenda: []ledger.ACHAddenda{
							{
								TypeCode:    ledger.ACHAddendaPaymentInfo,
								PaymentInfo: "RMR*IV*DRAW-2026-01**5000.00\\",
							},
						},
					},
				},
			},
		},
	}

	nachaRaw, err := ledger.EncodeNACHA(achFile)
	if err != nil {
		return nil, fmt.Errorf("EncodeNACHA: %w", err)
	}
	parsedACH, err := ledger.ParseNACHA(nachaRaw)
	if err != nil {
		return nil, fmt.Errorf("ParseNACHA: %w", err)
	}
	recordLines := len(nachaRaw) / 95 // 94 ASCII chars + '\n' (last line may omit trailing '\n')
	if (len(nachaRaw)+1)%95 == 0 {
		recordLines = (len(nachaRaw) + 1) / 95
	}
	_ = parsedACH

	// 4. ISO 20022 pain.001.001.09 Credit Transfer Initiation XML.
	painXMLBytes, err := ledger.GenerateISO20022Pain001(ledger.Pain001CreditInitiation{
		MessageID:              "MSG-PAIN001-20260115-01",
		CreationDateTime:       settleDate,
		InitiatingPartyName:    "Meridian Sovereign Holdings LLC",
		PaymentInfoID:          "PMT-20260115-CORP",
		RequestedExecutionDate: settleDate,
		DebtorName:             "Meridian Treasury Operating",
		DebtorIBAN:             "DE89370400440532013000",
		DebtorBIC:              "COBADEFFXXX",
		Transactions: []ledger.Pain001CreditTransferTx{
			{
				InstructionID:   "INSTR-CORP-77",
				EndToEndID:      "E2E-DISB-5000",
				Currency:        "USD",
				AmountMinor:     500_000,
				CreditorBIC:     "CHASUS33XXX",
				CreditorName:    "Apex Logistics LLC",
				CreditorIBAN:    "GB29NWBK60161331926819",
				RemittanceUstrd: "Working capital facility draw DRAW-2026-01",
			},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("GenerateISO20022Pain001: %w", err)
	}

	// 5. Post pending Cash-in-Transit entries and run automated 3-way ISO 20022 camt.053.001.08 + ACH R01 Return reconciliation!
	// Record current Operating Cash before in-transit settlement run so our camt.053 OPBD matches exact GL Opening Cash.
	openingOperatingCash := gl.Balance("asset:operating_cash")

	// Pending Item 1: Inbound collection $850.00 (BRW-1001) -> Dr CashInTransit / Cr LoansReceivable
	if _, err := gl.CommitTransaction(ledger.Transaction{
		TxID:           "tx_cit_coll_1001",
		IdempotencyKey: "idem_cit_coll_1001",
		Description:    "ACH debit collection in transit BRW-1001",
		Timestamp:      settleDate,
		Postings: []ledger.Posting{
			{AccountID: "asset:cash_in_transit", Type: ledger.EntryDebit, AmountCents: 85_000, Currency: "USD"},
			{AccountID: "asset:loans_receivable", Type: ledger.EntryCredit, AmountCents: 85_000, Currency: "USD"},
		},
	}); err != nil {
		return nil, err
	}
	// Pending Item 2: Inbound collection $620.00 (BRW-1002, will return R01 NSF) -> Dr CashInTransit / Cr LoansReceivable
	if _, err := gl.CommitTransaction(ledger.Transaction{
		TxID:           "tx_cit_coll_1002",
		IdempotencyKey: "idem_cit_coll_1002",
		Description:    "ACH debit collection in transit BRW-1002",
		Timestamp:      settleDate,
		Postings: []ledger.Posting{
			{AccountID: "asset:cash_in_transit", Type: ledger.EntryDebit, AmountCents: 62_000, Currency: "USD"},
			{AccountID: "asset:loans_receivable", Type: ledger.EntryCredit, AmountCents: 62_000, Currency: "USD"},
		},
	}); err != nil {
		return nil, err
	}
	// Pending Item 3: Outbound disbursement $5,000.00 (CORP-77) -> Dr LoansReceivable / Cr CashInTransit
	if _, err := gl.CommitTransaction(ledger.Transaction{
		TxID:           "tx_cit_disb_corp77",
		IdempotencyKey: "idem_cit_disb_corp77",
		Description:    "Wire/CCD disbursement in transit CORP-77",
		Timestamp:      settleDate,
		Postings: []ledger.Posting{
			{AccountID: "asset:loans_receivable", Type: ledger.EntryDebit, AmountCents: 500_000, Currency: "USD"},
			{AccountID: "asset:cash_in_transit", Type: ledger.EntryCredit, AmountCents: 500_000, Currency: "USD"},
		},
	}); err != nil {
		return nil, err
	}

	// Bank statement settles +$850.00 (CRDT) and -$5,000.00 (DBIT); BRW-1002 returns R01 via NACHA '99' notice!
	closingOperatingCash := openingOperatingCash + 85_000 - 500_000
	camtXML := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<Document xmlns="urn:iso:std:iso:20022:tech:xsd:camt.053.001.08">
  <BkToCstmrStmt>
    <GrpHdr>
      <MsgId>CAMT053-20260115-01</MsgId>
      <CreDtTm>2026-01-15T23:59:00Z</CreDtTm>
    </GrpHdr>
    <Stmt>
      <Id>STMT-20260115-USD</Id>
      <CreDtTm>2026-01-15T23:59:00Z</CreDtTm>
      <Acct>
        <Id><IBAN>DE89370400440532013000</IBAN></Id>
        <Ccy>USD</Ccy>
      </Acct>
      <Bal>
        <Tp><CdOrPrtry><Cd>OPBD</Cd></CdOrPrtry></Tp>
        <Amt Ccy="USD">%d.%02d</Amt>
        <CdtDbtInd>CRDT</CdtDbtInd>
        <Dt><Dt>2026-01-15</Dt></Dt>
      </Bal>
      <Bal>
        <Tp><CdOrPrtry><Cd>CLBD</Cd></CdOrPrtry></Tp>
        <Amt Ccy="USD">%d.%02d</Amt>
        <CdtDbtInd>CRDT</CdtDbtInd>
        <Dt><Dt>2026-01-15</Dt></Dt>
      </Bal>
      <Ntry>
        <Amt Ccy="USD">850.00</Amt>
        <CdtDbtInd>CRDT</CdtDbtInd>
        <Sts><Cd>BOOK</Cd></Sts>
        <BookgDt><Dt>2026-01-15</Dt></BookgDt>
        <ValDt><Dt>2026-01-15</Dt></ValDt>
        <AcctSvcrRef>BANKREF-1001</AcctSvcrRef>
        <NtryDtls>
          <TxDtls>
            <Refs><EndToEndId>122105150000001</EndToEndId></Refs>
          </TxDtls>
        </NtryDtls>
      </Ntry>
      <Ntry>
        <Amt Ccy="USD">5000.00</Amt>
        <CdtDbtInd>DBIT</CdtDbtInd>
        <Sts><Cd>BOOK</Cd></Sts>
        <BookgDt><Dt>2026-01-15</Dt></BookgDt>
        <ValDt><Dt>2026-01-15</Dt></ValDt>
        <AcctSvcrRef>BANKREF-CORP77</AcctSvcrRef>
        <NtryDtls>
          <TxDtls>
            <Refs><EndToEndId>E2E-DISB-5000</EndToEndId></Refs>
          </TxDtls>
        </NtryDtls>
      </Ntry>
    </Stmt>
  </BkToCstmrStmt>
</Document>`,
		openingOperatingCash/100, openingOperatingCash%100,
		closingOperatingCash/100, closingOperatingCash%100,
	)

	camtStmt, err := ledger.ParseISO20022Camt053([]byte(camtXML))
	if err != nil {
		return nil, fmt.Errorf("ParseISO20022Camt053: %w", err)
	}

	reconRep, err := ledger.ReconcileSettlementRun(gl, ledger.SettlementReconciliationRequest{
		RunID:                "RECON-20260115-01",
		OperatingCashAccount: "asset:operating_cash",
		CashInTransitAccount: "asset:cash_in_transit",
		FeeReceivableAccount: "asset:fees_receivable",
		FeeIncomeAccount:     "rev:fee_income",
		NSFFeeMinor:          2_500, // $25.00 NSF return fee
		PendingItems: []ledger.PendingSettlementItem{
			{
				ItemID:          "ITEM-1001",
				OriginatingTxID: "tx_cit_coll_1001",
				TraceNumber:     "122105150000001",
				EndToEndID:      "122105150000001",
				Direction:       ledger.SettlementInboundCollection,
				Currency:        "USD",
				AmountMinor:     85_000,
			},
			{
				ItemID:          "ITEM-1002",
				OriginatingTxID: "tx_cit_coll_1002",
				TraceNumber:     "122105150000002",
				Direction:       ledger.SettlementInboundCollection,
				Currency:        "USD",
				AmountMinor:     62_000,
			},
			{
				ItemID:          "ITEM-CORP77",
				OriginatingTxID: "tx_cit_disb_corp77",
				EndToEndID:      "E2E-DISB-5000",
				TraceNumber:     "122105150000003",
				Direction:       ledger.SettlementOutboundDisbursement,
				Currency:        "USD",
				AmountMinor:     500_000,
			},
		},
		Statement: camtStmt,
		ACHReturns: []ledger.ACHReturnNotice{
			{
				OriginalTraceNumber: "122105150000002",
				ReturnReasonCode:    "R01",
				AmountMinor:         62_000,
				ReturnTraceNumber:   "021000020000901",
			},
		},
		Servicer: servicer,
		PostedAt: settleDate.Add(23 * time.Hour),
	})
	if err != nil {
		return nil, fmt.Errorf("ReconcileSettlementRun: %w", err)
	}

	tb, err := gl.TrialBalance("USD")
	if err != nil {
		return nil, fmt.Errorf("TrialBalance: %w", err)
	}

	return &SettlementAndSCRASummary{
		CompliantCapReport:  compliantRep,
		RejectedUsuryReport: rejectedRep,
		SCRAResult:          scraRes,
		NACHARaw:            nachaRaw,
		NACHARecordCount:    recordLines,
		Pain001XML:          string(painXMLBytes),
		Reconciliation:      reconRep,
		TrialBalance:        tb,
	}, nil
}
