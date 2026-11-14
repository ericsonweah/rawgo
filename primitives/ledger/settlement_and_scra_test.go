package ledger

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestABARoutingIBANAndBICValidation(t *testing.T) {
	validABAs := []string{
		"021000021", // JPMorgan Chase NY
		"011000015", // Federal Reserve Bank of Boston
		"121000358", // Bank of America CA
		"111000025", // Bank of America TX
		"031100209", // Citibank DE
	}
	for _, aba := range validABAs {
		if err := ValidateABARoutingNumber(aba); err != nil {
			t.Fatalf("ValidateABARoutingNumber(%q) unexpected error: %v", aba, err)
		}
		chk, err := ComputeABACheckDigit(aba[:8])
		if err != nil || chk != aba[8] {
			t.Fatalf("ComputeABACheckDigit(%q) = (%c, %v), want %c", aba[:8], chk, err, aba[8])
		}
	}

	invalidABAs := []string{
		"",
		"02100002",   // 8 digits
		"0210000210", // 10 digits
		"021000022",  // bad check digit
		"02100002A",  // non-digit
		"000000000",  // all zeros must fail despite mod 10 == 0
	}
	for _, bad := range invalidABAs {
		if err := ValidateABARoutingNumber(bad); !errors.Is(err, ErrInvalidABARouting) {
			t.Fatalf("ValidateABARoutingNumber(%q) = %v, want ErrInvalidABARouting", bad, err)
		}
	}

	validIBANs := []string{
		"DE89370400440532013000",
		"DE89 3704 0044 0532 0130 00",
		"GB29NWBK60161331926819",
		"FR7630006000011234567890189",
		"NL91ABNA0417164300",
		"CH9300762011623852957",
	}
	for _, iban := range validIBANs {
		if err := ValidateIBAN(iban); err != nil {
			t.Fatalf("ValidateIBAN(%q) unexpected error: %v", iban, err)
		}
	}

	invalidIBANs := []string{
		"",
		"DE88370400440532013000",      // tampered check digit
		"DE00370400440532013000",      // invalid 00 check digits
		"DE99370400440532013000",      // invalid 99 check digits
		"de89370400440532013000",      // lowercase rejected
		"1289370400440532013000",      // numeric country code
		"DE893704",                    // too short (< 15)
		"DE893704004405320130009999999999999", // > 34 chars
	}
	for _, bad := range invalidIBANs {
		if err := ValidateIBAN(bad); !errors.Is(err, ErrInvalidIBAN) {
			t.Fatalf("ValidateIBAN(%q) = %v, want ErrInvalidIBAN", bad, err)
		}
	}

	validBICs := []string{
		"CHASUS33",
		"CHASUS33XXX",
		"DEUTDEFF",
		"COBADEFF500",
		"NWBKGB2L",
		"BOFAUS3N",
	}
	for _, bic := range validBICs {
		if err := ValidateBIC(bic); err != nil {
			t.Fatalf("ValidateBIC(%q) unexpected error: %v", bic, err)
		}
	}

	invalidBICs := []string{
		"",
		"CHASUS3",      // 7 chars
		"CHASUS33X",    // 9 chars
		"CHASUS33XX",   // 10 chars
		"CHASUS33XXXX", // 12 chars
		"1234US33",     // digits in institution prefix
		"CHAS1233",     // digits in ISO country code
		"chasus33",     // lowercase
		"CHASUS3!",     // punctuation
	}
	for _, bad := range invalidBICs {
		if err := ValidateBIC(bad); !errors.Is(err, ErrInvalidBIC) {
			t.Fatalf("ValidateBIC(%q) = %v, want ErrInvalidBIC", bad, err)
		}
	}
}

func TestNACHA94ByteEncodeParseRoundTripReturnsAndTamperRejection(t *testing.T) {
	ach := &ACHFile{
		Header: ACHFileHeader{
			PriorityCode:             "01",
			ImmediateDestination:     "021000021",
			ImmediateOrigin:          "011000015",
			FileCreationDate:         "260315",
			FileCreationTime:         "1430",
			FileIDModifier:           "A",
			ImmediateDestinationName: "JPMORGAN CHASE",
			ImmediateOriginName:      "RAWGO LENDING CORP",
			ReferenceCode:            "SETTLE01",
		},
		Batches: []ACHBatch{
			{
				Header: ACHBatchHeader{
					ServiceClassCode:        ACHServiceCreditsOnly,
					CompanyName:             "RAWGO DISBURSE",
					CompanyID:               "1999999999",
					StandardEntryClassCode:  ACHSECPPD,
					CompanyEntryDescription: "LOAN DISB",
					EffectiveEntryDate:      "260316",
					ODFIRouting:             "011000015",
				},
				Entries: []ACHEntryDetail{
					{
						TransactionCode:  ACHCheckingCredit,
						RDFIRouting:      "121000358",
						DFIAccountNumber: "98765432101",
						AmountMinor:      2_500_000, // $25,000.00
						IndividualID:     "LN-1001",
						IndividualName:   "ALICE BORROWER",
						Addenda: []ACHAddenda{
							{
								TypeCode:    ACHAddendaPaymentInfo,
								PaymentInfo: "LOAN DISBURSEMENT LN-1001 PRINCIPAL",
							},
						},
					},
					{
						TransactionCode:  ACHSavingsCredit,
						RDFIRouting:      "11100002",
						CheckDigit:       "5",
						DFIAccountNumber: "4455667788",
						AmountMinor:      750_025, // $7,500.25
						IndividualID:     "LN-1002",
						IndividualName:   "BOB SAVER",
					},
				},
			},
			{
				Header: ACHBatchHeader{
					ServiceClassCode:        ACHServiceMixed,
					CompanyName:             "RAWGO COLLECT",
					CompanyID:               "1999999999",
					StandardEntryClassCode:  ACHSECWEB,
					CompanyEntryDescription: "AUTO DEBIT",
					EffectiveEntryDate:      "260316",
					ODFIRouting:             "011000015",
				},
				Entries: []ACHEntryDetail{
					{
						TransactionCode:   ACHCheckingDebit,
						RDFIRouting:       "031100209",
						DFIAccountNumber:  "1122334455",
						AmountMinor:       125_050, // $1,250.50
						IndividualID:      "PMT-5001",
						IndividualName:    "CAROL PAYER",
						DiscretionaryData: "R ",
						TraceNumber:       "011000010000003",
					},
					{
						TransactionCode:  ACHSavingsDebit,
						RDFIRouting:      "121000358",
						DFIAccountNumber: "7788990011",
						AmountMinor:      89_900, // $899.00
						IndividualID:     "PMT-5002",
						IndividualName:   "DAVE NSF",
						TraceNumber:      "011000010000004",
					},
					// Return entry with Addenda '99' (R01 Insufficient Funds)
					{
						TransactionCode:  ACHCheckingReturnDebit,
						RDFIRouting:      "011000015",
						DFIAccountNumber: "1122334455",
						AmountMinor:      89_900,
						IndividualID:     "PMT-5002",
						IndividualName:   "DAVE NSF",
						TraceNumber:      "121000350000099",
						Addenda: []ACHAddenda{
							{
								TypeCode:            ACHAddendaReturnNOC,
								ReturnReasonCode:    ACHReturnInsufficientFunds,
								OriginalTraceNumber: "011000010000004",
								OriginalRDFIRouting: "12100035",
								PaymentInfo:         "INSUFFICIENT FUNDS",
							},
						},
					},
					// Return entry with Addenda '99' (R02 Account Closed)
					{
						TransactionCode:  ACHCheckingReturnCredit,
						RDFIRouting:      "011000015",
						DFIAccountNumber: "999000111",
						AmountMinor:      50_000,
						IndividualID:     "LN-1099",
						IndividualName:   "EVE CLOSED",
						TraceNumber:      "031100200000100",
						Addenda: []ACHAddenda{
							{
								TypeCode:            ACHAddendaReturnNOC,
								ReturnReasonCode:    ACHReturnAccountClosed,
								OriginalTraceNumber: "011000010000088",
								OriginalRDFIRouting: "03110020",
								PaymentInfo:         "ACCOUNT CLOSED",
							},
						},
					},
				},
			},
		},
	}

	encoded, err := EncodeNACHA(ach)
	if err != nil {
		t.Fatalf("EncodeNACHA failed: %v", err)
	}

	rawLines := strings.Split(encoded, "\n")
	if len(rawLines)%10 != 0 {
		t.Fatalf("NACHA total lines = %d, expected exact multiple of 10", len(rawLines))
	}
	if len(rawLines) != ach.Control.BlockCount*10 {
		t.Fatalf("NACHA line count %d != BlockCount*10 (%d)", len(rawLines), ach.Control.BlockCount*10)
	}
	for i, line := range rawLines {
		if len(line) != 94 {
			t.Fatalf("line %d has %d bytes, expected strictly 94 bytes: %q", i+1, len(line), line)
		}
	}
	// Unpadded lines: 1 (FH) + [1 (BH1) + 2 (E) + 1 (A05) + 1 (BC1)] + [1 (BH2) + 4 (E) + 2 (A99) + 1 (BC2)] + 1 (FC) = 15 lines -> 2 blocks (5 pad lines of '9's)
	if ach.Control.BlockCount != 2 {
		t.Fatalf("BlockCount = %d, want 2", ach.Control.BlockCount)
	}
	for p := 15; p < 20; p++ {
		if rawLines[p] != strings.Repeat("9", 94) {
			t.Fatalf("expected 94-'9' padding at line %d, got %q", p+1, rawLines[p])
		}
	}

	// Verify exact minor-unit totals and EntryHash:
	// Batch 1 RDFI8s: 12100035 + 11100002 = 23200037; Credits = 2_500_000 + 750_025 = 3_250_025; Debits = 0
	// Batch 2 RDFI8s: 03110020 + 12100035 + 01100001 + 01100001 = 17410057; Debits = 125_050 + 89_900 + 89_900 = 304_850; Credits = 50_000
	// Total Hash = 23200037 + 17410057 = 40610094
	if ach.Control.EntryHash != 40610094 {
		t.Fatalf("EntryHash = %d, want 40610094", ach.Control.EntryHash)
	}
	if ach.Control.TotalCreditMinor != 3_300_025 || ach.Control.TotalDebitMinor != 304_850 {
		t.Fatalf("totals credit=%d debit=%d, want credit=3300025 debit=304850",
			ach.Control.TotalCreditMinor, ach.Control.TotalDebitMinor)
	}

	parsed, err := ParseNACHA(encoded)
	if err != nil {
		t.Fatalf("ParseNACHA round-trip failed: %v", err)
	}
	if parsed.Control != ach.Control {
		t.Fatalf("parsed FileControl %+v != %+v", parsed.Control, ach.Control)
	}
	returns := ExtractACHReturns(parsed)
	if len(returns) != 2 || returns[0].ReturnReasonCode != "R01" || returns[1].ReturnReasonCode != "R02" {
		t.Fatalf("ExtractACHReturns = %+v, expected R01 and R02", returns)
	}

	// Tamper 1: Corrupt EntryHash in File Control (line 15, cols 22..31 -> 0-indexed [21:31])
	tamperedHashLines := append([]string(nil), rawLines...)
	fc := []byte(tamperedHashLines[14])
	fc[30] = '9' // was '4'
	tamperedHashLines[14] = string(fc)
	if _, err := ParseNACHA(strings.Join(tamperedHashLines, "\n")); !errors.Is(err, ErrInvalidNACHA) {
		t.Fatalf("expected ErrInvalidNACHA on tampered EntryHash, got %v", err)
	}

	// Tamper 2: Corrupt Entry Detail AmountMinor (line 3, cols 30..39 -> 0-indexed [29:39])
	tamperedAmtLines := append([]string(nil), rawLines...)
	ed := []byte(tamperedAmtLines[2])
	ed[38] = '9' // +9 cents without updating batch/file controls
	tamperedAmtLines[2] = string(ed)
	if _, err := ParseNACHA(strings.Join(tamperedAmtLines, "\n")); !errors.Is(err, ErrInvalidNACHA) {
		t.Fatalf("expected ErrInvalidNACHA on tampered entry amount, got %v", err)
	}

	// Tamper 3: Line length != 94 bytes
	shortLines := append([]string(nil), rawLines...)
	shortLines[2] = shortLines[2][:93]
	if _, err := ParseNACHA(strings.Join(shortLines, "\n")); !errors.Is(err, ErrInvalidNACHA) {
		t.Fatalf("expected ErrInvalidNACHA on 93-byte line, got %v", err)
	}

	// ServiceClassCode mismatch: debit entry in 220 credits-only batch must fail EncodeNACHA
	badBatchFile := &ACHFile{
		Header: ach.Header,
		Batches: []ACHBatch{{
			Header: ACHBatchHeader{
				ServiceClassCode:        ACHServiceCreditsOnly,
				CompanyName:             "BAD BATCH",
				CompanyID:               "1999999999",
				StandardEntryClassCode:  ACHSECPPD,
				CompanyEntryDescription: "MISMATCH",
				ODFIRouting:             "011000015",
			},
			Entries: []ACHEntryDetail{{
				TransactionCode:  ACHCheckingDebit,
				RDFIRouting:      "121000358",
				DFIAccountNumber: "12345",
				AmountMinor:      1000,
				IndividualName:   "TEST",
			}},
		}},
	}
	if _, err := EncodeNACHA(badBatchFile); !errors.Is(err, ErrInvalidNACHA) {
		t.Fatalf("expected ErrInvalidNACHA for debit in 220 batch, got %v", err)
	}

	// Modulo 10_000_000_000 EntryHash wrap-around verification (> 10-digit RDFI sum)
	// "921000024": 3*9 + 7*2 + 1*1 + 0 + 0 + 0 + 0 + 7*2 + 1*4 = 27+14+1+14+4 = 60 (mod 10 == 0)
	wrapEntries := make([]ACHEntryDetail, 120)
	for i := range wrapEntries {
		wrapEntries[i] = ACHEntryDetail{
			TransactionCode:  ACHCheckingCredit,
			RDFIRouting:      "921000024",
			DFIAccountNumber: "5551234",
			AmountMinor:      1_000,
			IndividualName:   "HASH WRAP TEST",
		}
	}
	wrapFile := &ACHFile{
		Header: ach.Header,
		Batches: []ACHBatch{{
			Header: ACHBatchHeader{
				ServiceClassCode:        ACHServiceCreditsOnly,
				CompanyName:             "WRAP CORP",
				CompanyID:               "1999999999",
				StandardEntryClassCode:  ACHSECCCD,
				CompanyEntryDescription: "WRAP HASH",
				ODFIRouting:             "011000015",
			},
			Entries: wrapEntries,
		}},
	}
	wrapRaw, err := EncodeNACHA(wrapFile)
	if err != nil {
		t.Fatalf("EncodeNACHA wrapFile failed: %v", err)
	}
	wantWrapHash := (int64(120) * int64(92100002)) % 10_000_000_000 // 11_052_000_240 % 10^10 == 1_052_000_240
	if wrapFile.Control.EntryHash != wantWrapHash {
		t.Fatalf("wrapped EntryHash = %d, want %d", wrapFile.Control.EntryHash, wantWrapHash)
	}
	if _, err := ParseNACHA(wrapRaw); err != nil {
		t.Fatalf("ParseNACHA wrapFile failed: %v", err)
	}
}

func TestISO20022Pain001Camt053AndThreeWayBankLedgerReconciliation(t *testing.T) {
	// 1. Generate ISO 20022 pain.001.001.09 credit transfer initiation
	painBytes, err := GenerateISO20022Pain001(Pain001CreditInitiation{
		MessageID:              "MSG-PAIN-20260316-01",
		CreationDateTime:       time.Date(2026, 3, 16, 9, 30, 0, 0, time.UTC),
		InitiatingPartyName:    "RawGo Lending Treasury",
		PaymentInfoID:          "PMT-DISB-01",
		RequestedExecutionDate: time.Date(2026, 3, 16, 0, 0, 0, 0, time.UTC),
		DebtorName:             "RawGo Lending Treasury",
		DebtorIBAN:             "DE89 3704 0044 0532 0130 00",
		DebtorBIC:              "COBADEFFXXX",
		Transactions: []Pain001CreditTransferTx{
			{
				InstructionID:   "INSTR-001",
				EndToEndID:      "E2E-DISB-1001",
				Currency:        "EUR",
				AmountMinor:     2_500_000, // 25,000.00 EUR
				CreditorBIC:     "DEUTDEFF",
				CreditorName:    "Hans Mueller",
				CreditorIBAN:    "NL91ABNA0417164300",
				RemittanceUstrd: "Loan LN-EUR-1001 Disbursement",
			},
			{
				InstructionID:   "INSTR-002",
				EndToEndID:      "E2E-DISB-1002",
				Currency:        "EUR",
				AmountMinor:     1_250_075, // 12,500.75 EUR
				CreditorBIC:     "BNPAFRPP",
				CreditorName:    "Claire Bernard",
				CreditorIBAN:    "FR7630006000011234567890189",
				RemittanceUstrd: "Loan LN-EUR-1002 Disbursement",
			},
		},
	})
	if err != nil {
		t.Fatalf("GenerateISO20022Pain001 failed: %v", err)
	}
	painStr := string(painBytes)
	for _, token := range []string{
		`xmlns="urn:iso:std:iso:20022:tech:xsd:pain.001.001.09"`,
		`<NbOfTxs>2</NbOfTxs>`,
		`<CtrlSum>37500.75</CtrlSum>`,
		`<InstdAmt Ccy="EUR">25000.00</InstdAmt>`,
		`<InstdAmt Ccy="EUR">12500.75</InstdAmt>`,
		`<IBAN>DE89370400440532013000</IBAN>`,
	} {
		if !strings.Contains(painStr, token) {
			t.Fatalf("pain.001.001.09 XML missing %s:\n%s", token, painStr)
		}
	}

	// Reject non-positive amount on pain.001
	if _, err := GenerateISO20022Pain001(Pain001CreditInitiation{
		MessageID:           "BAD-AMT",
		InitiatingPartyName: "RawGo",
		DebtorName:          "RawGo",
		DebtorIBAN:          "DE89370400440532013000",
		DebtorBIC:           "DEUTDEFF",
		Transactions: []Pain001CreditTransferTx{{
			EndToEndID:   "E2E-ZERO",
			Currency:     "EUR",
			AmountMinor:  0,
			CreditorBIC:  "DEUTDEFF",
			CreditorName: "Zero",
			CreditorIBAN: "NL91ABNA0417164300",
		}},
	}); !errors.Is(err, ErrInvalidISO20022) {
		t.Fatalf("expected ErrInvalidISO20022 on zero amount, got %v", err)
	}

	// 2. Set up GeneralLedger + LoanServicer for 3-Way Bank-to-Ledger Reconciliation in USD
	gl := NewGeneralLedger()
	accounts := []AccountSpec{
		{ID: "usd:operating_cash", Name: "USD Operating Bank Cash", Type: AccountAsset, Currency: "USD"},
		{ID: "usd:cash_in_transit", Name: "USD Settlement Cash In Transit", Type: AccountAsset, Currency: "USD"},
		{ID: "usd:loan_principal", Name: "USD Loan Principal Receivable", Type: AccountAsset, Currency: "USD"},
		{ID: "usd:accrued_interest", Name: "USD Accrued Interest Receivable", Type: AccountAsset, Currency: "USD"},
		{ID: "usd:fee_receivable", Name: "USD Borrower Fee Receivable", Type: AccountAsset, Currency: "USD"},
		{ID: "usd:equity", Name: "USD Paid-In Capital", Type: AccountEquity, Currency: "USD"},
		{ID: "usd:interest_income", Name: "USD Loan Interest Income", Type: AccountRevenue, Currency: "USD"},
		{ID: "usd:fee_income", Name: "USD Servicing & NSF Fee Income", Type: AccountRevenue, Currency: "USD"},
		{ID: "usd:escrow", Name: "USD Borrower Overpayment Escrow", Type: AccountLiability, Currency: "USD"},
	}
	for _, sp := range accounts {
		if err := gl.RegisterAccount(sp); err != nil {
			t.Fatalf("RegisterAccount(%s) failed: %v", sp.ID, err)
		}
	}

	tSeed := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
	// Seed Operating Cash with $100,000.00 (10_000_000 minor), matching camt.053 OPBD!
	if _, err := gl.CommitTransaction(Transaction{
		TxID:        "tx-seed-capital",
		Description: "initial treasury funding",
		Timestamp:   tSeed,
		Postings: []Posting{
			{AccountID: "usd:operating_cash", Type: EntryDebit, AmountCents: 10_000_000, Currency: "USD"},
			{AccountID: "usd:equity", Type: EntryCredit, AmountCents: 10_000_000, Currency: "USD"},
		},
	}); err != nil {
		t.Fatalf("seed capital failed: %v", err)
	}

	servicer := NewLoanServicer()
	inTransitLoanAccts := LoanLedgerAccounts{
		Currency:                   "USD",
		CashAccountID:              "usd:cash_in_transit",
		LoanPrincipalAccountID:     "usd:loan_principal",
		AccruedInterestAccountID:   "usd:accrued_interest",
		FeeReceivableAccountID:     "usd:fee_receivable",
		InterestIncomeAccountID:    "usd:interest_income",
		FeeIncomeAccountID:         "usd:fee_income",
		EscrowOverpaymentAccountID: "usd:escrow",
	}

	// Originate Loan A ($20,000.00 outbound disbursement queued in CashInTransit)
	loanA, err := servicer.OriginateLoan(gl, FixedLoanSpec{
		LoanID:          "LN-A",
		Profile:         LoanProfilePersonal,
		Currency:        "USD",
		PrincipalMinor:  2_000_000,
		AnnualRateBps:   1200,
		TermPeriods:     12,
		OriginationDate: time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC),
	}, inTransitLoanAccts, LoanOriginationOptions{
		DisbursementTxID: "tx-disb-ln-a",
	})
	if err != nil {
		t.Fatalf("OriginateLoan LN-A failed: %v", err)
	}

	// Originate Loan B ($10,000.00 already funded earlier directly from Equity for existing portfolio, or via CashInTransit)
	loanB, err := servicer.OriginateLoan(gl, FixedLoanSpec{
		LoanID:          "LN-B",
		Profile:         LoanProfilePersonal,
		Currency:        "USD",
		PrincipalMinor:  1_000_000,
		AnnualRateBps:   1200,
		TermPeriods:     12,
		OriginationDate: time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC),
	}, inTransitLoanAccts, LoanOriginationOptions{
		DisbursementTxID: "tx-disb-ln-b",
	})
	if err != nil {
		t.Fatalf("OriginateLoan LN-B failed: %v", err)
	}

	// Bill & initiate ACH debit collections for Period 1 on both LN-A (settles!) and LN-B (returns R01 Insufficient Funds!)
	pA1, err := servicer.BillAndCollectInstallment(gl, "LN-A", 1, true, "ln-a-p1", "usd:cash_in_transit")
	if err != nil {
		t.Fatalf("BillAndCollectInstallment LN-A failed: %v", err)
	}
	pB1, err := servicer.BillAndCollectInstallment(gl, "LN-B", 1, true, "ln-b-p1", "usd:cash_in_transit")
	if err != nil {
		t.Fatalf("BillAndCollectInstallment LN-B failed: %v", err)
	}
	pmtAMinor := loanA.Schedule.Installments[0].TotalPaymentMinor // $1,776.98 = 177698
	pmtBMinor := loanB.Schedule.Installments[0].TotalPaymentMinor // $888.49 = 88849

	// Build ISO 20022 camt.053.001.08 Bank Statement:
	// Opening (OPBD): +$100,000.00 (10_000_000)
	// Entries:
	//  1. DBIT 20000.00 (E2E-DISB-LN-A) -> -2_000_000
	//  2. DBIT 10000.00 (E2E-DISB-LN-B) -> -1_000_000
	//  3. CRDT 1776.98  (011000010000101) -> +177_698 (LN-A payment settled)
	//  4. CRDT 888.49   (011000010000102) -> +88_849  (LN-B provisional credit)
	//  5. DBIT 888.49   (011000010000102, RtrInf=R01) -> -88_849 (LN-B ACH return!)
	// Net entries = -3_000_000 + 177_698 = -2_822_302
	// Closing (CLBD) = 10_000_000 - 2_822_302 = 7_177_698 ($71,776.98)
	closingMinor := int64(10_000_000 - 2_000_000 - 1_000_000) + pmtAMinor
	closingStr, _ := FormatMinorAmount(closingMinor, "USD")
	pmtAStr, _ := FormatMinorAmount(pmtAMinor, "USD")
	pmtBStr, _ := FormatMinorAmount(pmtBMinor, "USD")

	camtXML := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<Document xmlns="urn:iso:std:iso:20022:tech:xsd:camt.053.001.08">
  <BkToCstmrStmt>
    <GrpHdr>
      <MsgId>CAMT-20260302-01</MsgId>
      <CreDtTm>2026-03-02T23:59:00Z</CreDtTm>
    </GrpHdr>
    <Stmt>
      <Id>STMT-USD-20260302</Id>
      <CreDtTm>2026-03-02T23:59:00Z</CreDtTm>
      <Acct>
        <Id><IBAN>GB29NWBK60161331926819</IBAN></Id>
        <Ccy>USD</Ccy>
      </Acct>
      <Bal>
        <Tp><CdOrPrtry><Cd>OPBD</Cd></CdOrPrtry></Tp>
        <Amt Ccy="USD">100000.00</Amt>
        <CdtDbtInd>CRDT</CdtDbtInd>
        <Dt><Dt>2026-03-01</Dt></Dt>
      </Bal>
      <Bal>
        <Tp><CdOrPrtry><Cd>CLBD</Cd></CdOrPrtry></Tp>
        <Amt Ccy="USD">%s</Amt>
        <CdtDbtInd>CRDT</CdtDbtInd>
        <Dt><Dt>2026-03-02</Dt></Dt>
      </Bal>
      <Ntry>
        <NtryRef>NTRY-1</NtryRef>
        <Amt Ccy="USD">20000.00</Amt>
        <CdtDbtInd>DBIT</CdtDbtInd>
        <Sts><Cd>BOOK</Cd></Sts>
        <BookgDt><Dt>2026-03-02</Dt></BookgDt>
        <ValDt><Dt>2026-03-02</Dt></ValDt>
        <NtryDtls><TxDtls><Refs><EndToEndId>E2E-DISB-LN-A</EndToEndId></Refs></TxDtls></NtryDtls>
      </Ntry>
      <Ntry>
        <NtryRef>NTRY-2</NtryRef>
        <Amt Ccy="USD">10000.00</Amt>
        <CdtDbtInd>DBIT</CdtDbtInd>
        <Sts><Cd>BOOK</Cd></Sts>
        <BookgDt><Dt>2026-03-02</Dt></BookgDt>
        <ValDt><Dt>2026-03-02</Dt></ValDt>
        <NtryDtls><TxDtls><Refs><EndToEndId>E2E-DISB-LN-B</EndToEndId></Refs></TxDtls></NtryDtls>
      </Ntry>
      <Ntry>
        <NtryRef>NTRY-3</NtryRef>
        <Amt Ccy="USD">%s</Amt>
        <CdtDbtInd>CRDT</CdtDbtInd>
        <Sts><Cd>BOOK</Cd></Sts>
        <BookgDt><Dt>2026-03-02</Dt></BookgDt>
        <ValDt><Dt>2026-03-02</Dt></ValDt>
        <NtryDtls><TxDtls><Refs><EndToEndId>011000010000101</EndToEndId></Refs></TxDtls></NtryDtls>
      </Ntry>
      <Ntry>
        <NtryRef>NTRY-4</NtryRef>
        <Amt Ccy="USD">%s</Amt>
        <CdtDbtInd>CRDT</CdtDbtInd>
        <Sts><Cd>BOOK</Cd></Sts>
        <BookgDt><Dt>2026-03-02</Dt></BookgDt>
        <ValDt><Dt>2026-03-02</Dt></ValDt>
        <NtryDtls><TxDtls><Refs><EndToEndId>011000010000102</EndToEndId></Refs></TxDtls></NtryDtls>
      </Ntry>
      <Ntry>
        <NtryRef>NTRY-5</NtryRef>
        <Amt Ccy="USD">%s</Amt>
        <CdtDbtInd>DBIT</CdtDbtInd>
        <Sts><Cd>BOOK</Cd></Sts>
        <BookgDt><Dt>2026-03-02</Dt></BookgDt>
        <ValDt><Dt>2026-03-02</Dt></ValDt>
        <NtryDtls><TxDtls>
          <Refs><EndToEndId>011000010000102</EndToEndId></Refs>
          <RtrInf><Rsn><Cd>R01</Cd></Rsn></RtrInf>
        </TxDtls></NtryDtls>
      </Ntry>
    </Stmt>
  </BkToCstmrStmt>
</Document>`, closingStr, pmtAStr, pmtBStr, pmtBStr)

	stmt, err := ParseISO20022Camt053([]byte(camtXML))
	if err != nil {
		t.Fatalf("ParseISO20022Camt053 failed: %v", err)
	}
	if stmt.OpeningBalanceMinor != 10_000_000 || stmt.ClosingBalanceMinor != closingMinor {
		t.Fatalf("unexpected statement balances OPBD=%d CLBD=%d", stmt.OpeningBalanceMinor, stmt.ClosingBalanceMinor)
	}

	// Verify tampered CLBD fails ParseISO20022Camt053 conservation check
	badCamt := bytes.Replace([]byte(camtXML), []byte(closingStr), []byte("99999.99"), 1)
	if _, err := ParseISO20022Camt053(badCamt); !errors.Is(err, ErrInvalidISO20022) {
		t.Fatalf("expected ErrInvalidISO20022 on unbalanced camt.053 CLBD, got %v", err)
	}

	// 3. Execute Automated 3-Way Bank-to-Ledger & Loan Reconciliation
	reconRep, err := ReconcileSettlementRun(gl, SettlementReconciliationRequest{
		RunID:                "run-20260302",
		OperatingCashAccount: "usd:operating_cash",
		CashInTransitAccount: "usd:cash_in_transit",
		FeeReceivableAccount: "usd:fee_receivable",
		FeeIncomeAccount:     "usd:fee_income",
		NSFFeeMinor:          3_500, // $35.00 NSF fee
		Statement:            stmt,
		Servicer:             servicer,
		PostedAt:             time.Date(2026, 3, 2, 18, 0, 0, 0, time.UTC),
		PendingItems: []PendingSettlementItem{
			{
				ItemID:          "disb-a",
				LoanID:          "LN-A",
				OriginatingTxID: "tx-disb-ln-a",
				EndToEndID:      "E2E-DISB-LN-A",
				Direction:       SettlementOutboundDisbursement,
				Currency:        "USD",
				AmountMinor:     2_000_000,
			},
			{
				ItemID:          "disb-b",
				LoanID:          "LN-B",
				OriginatingTxID: "tx-disb-ln-b",
				EndToEndID:      "E2E-DISB-LN-B",
				Direction:       SettlementOutboundDisbursement,
				Currency:        "USD",
				AmountMinor:     1_000_000,
			},
			{
				ItemID:          "pmt-a1",
				LoanID:          "LN-A",
				OriginatingTxID: pA1.CollectionTxID,
				TraceNumber:     "011000010000101",
				Direction:       SettlementInboundCollection,
				Currency:        "USD",
				AmountMinor:     pmtAMinor,
			},
			{
				ItemID:          "pmt-b1",
				LoanID:          "LN-B",
				OriginatingTxID: pB1.CollectionTxID,
				TraceNumber:     "011000010000102",
				Direction:       SettlementInboundCollection,
				Currency:        "USD",
				AmountMinor:     pmtBMinor,
			},
		},
		ACHReturns: []ACHReturnNotice{
			{
				OriginalTraceNumber: "011000010000102",
				ReturnReasonCode:    ACHReturnInsufficientFunds,
				AmountMinor:         pmtBMinor,
			},
		},
	})
	if err != nil {
		t.Fatalf("ReconcileSettlementRun failed: %v", err)
	}

	if reconRep.MatchedCount != 3 || reconRep.ReturnedCount != 1 {
		t.Fatalf("MatchedCount=%d ReturnedCount=%d, want 3 and 1", reconRep.MatchedCount, reconRep.ReturnedCount)
	}
	if len(reconRep.UnmatchedBankEntries) != 0 || len(reconRep.UnsettledInTransit) != 0 {
		t.Fatalf("expected 0 unmatched/unsettled items, got bank=%d transit=%d",
			len(reconRep.UnmatchedBankEntries), len(reconRep.UnsettledInTransit))
	}
	if !reconRep.LedgerBalanced || !reconRep.ClosingCashMatchesStatement {
		t.Fatalf("expected LedgerBalanced=true and ClosingCashMatchesStatement=true, got %+v", reconRep)
	}
	if reconRep.CashInTransitBalanceMinor != 0 {
		t.Fatalf("CashInTransitBalanceMinor = %d, want 0", reconRep.CashInTransitBalanceMinor)
	}

	// Verify LN-B principal & unpaid interest were restored and $35.00 NSF fee was assessed
	updatedLoanB, _ := servicer.GetLoan("LN-B")
	if updatedLoanB.RemainingPrincipalMinor != 1_000_000 {
		t.Fatalf("LN-B RemainingPrincipalMinor after R01 reversal = %d, want 1000000", updatedLoanB.RemainingPrincipalMinor)
	}
	if updatedLoanB.UnpaidFeesMinor != 3_500 {
		t.Fatalf("LN-B UnpaidFeesMinor = %d, want 3500 ($35.00 NSF)", updatedLoanB.UnpaidFeesMinor)
	}

	tb, err := gl.TrialBalance("USD")
	if err != nil || !tb.Balanced || tb.TotalDebitMinor != tb.TotalCreditMinor {
		t.Fatalf("TrialBalance failed or unbalanced: %+v, err=%v", tb, err)
	}
	bs, err := gl.BalanceSheet("USD", time.Date(2026, 3, 3, 0, 0, 0, 0, time.UTC))
	if err != nil || !bs.Balanced {
		t.Fatalf("BalanceSheet failed or unbalanced: %+v, err=%v", bs, err)
	}

	// 4. Verify ReturnACHFile (R29 pre-settlement return), UnsettledInTransit, and UnmatchedBankEntries detection
	_, _ = gl.CommitTransaction(Transaction{
		TxID: "tx-pmt-r29",
		Postings: []Posting{
			{AccountID: "usd:cash_in_transit", Type: EntryDebit, AmountCents: 45_000, Currency: "USD"},
			{AccountID: "usd:loan_principal", Type: EntryCredit, AmountCents: 45_000, Currency: "USD"},
		},
	})
	_, _ = gl.CommitTransaction(Transaction{
		TxID: "tx-pmt-inflight",
		Postings: []Posting{
			{AccountID: "usd:cash_in_transit", Type: EntryDebit, AmountCents: 30_000, Currency: "USD"},
			{AccountID: "usd:loan_principal", Type: EntryCredit, AmountCents: 30_000, Currency: "USD"},
		},
	})
	r29ACH := &ACHFile{
		Header: ACHFileHeader{
			ImmediateDestination:     "011000015",
			ImmediateOrigin:          "021000021",
			FileCreationDate:         "260303",
			ImmediateDestinationName: "RAWGO",
			ImmediateOriginName:      "CHASE",
		},
		Batches: []ACHBatch{{
			Header: ACHBatchHeader{
				ServiceClassCode:        ACHServiceDebitsOnly,
				CompanyName:             "RAWGO",
				CompanyID:               "1999999999",
				StandardEntryClassCode:  ACHSECCCD,
				CompanyEntryDescription: "RETURN",
				ODFIRouting:             "021000021",
			},
			Entries: []ACHEntryDetail{{
				TransactionCode:  ACHCheckingReturnDebit,
				RDFIRouting:      "011000015",
				DFIAccountNumber: "555000",
				AmountMinor:      45_000,
				IndividualName:   "CORP PAYER",
				Addenda: []ACHAddenda{{
					TypeCode:            ACHAddendaReturnNOC,
					ReturnReasonCode:    ACHReturnCorporateNotAuthorized,
					OriginalTraceNumber: "011000010000201",
				}},
			}},
		}},
	}
	r29Encoded, err := EncodeNACHA(r29ACH)
	if err != nil {
		t.Fatalf("EncodeNACHA(r29ACH) failed: %v", err)
	}
	r29Parsed, err := ParseNACHA(r29Encoded)
	if err != nil {
		t.Fatalf("ParseNACHA(r29Encoded) failed: %v", err)
	}

	// Next-day statement has an unmatched $15.00 bank sweep interest credit
	nextCloseMinor := closingMinor + 1_500
	nextOpenStr, _ := FormatMinorAmount(closingMinor, "USD")
	nextCloseStr, _ := FormatMinorAmount(nextCloseMinor, "USD")
	day2Camt := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<Document xmlns="urn:iso:std:iso:20022:tech:xsd:camt.053.001.08">
  <BkToCstmrStmt>
    <Stmt>
      <Id>STMT-USD-20260303</Id>
      <Acct><Id><IBAN>GB29NWBK60161331926819</IBAN></Id><Ccy>USD</Ccy></Acct>
      <Bal><Tp><CdOrPrtry><Cd>OPBD</Cd></CdOrPrtry></Tp><Amt Ccy="USD">%s</Amt><CdtDbtInd>CRDT</CdtDbtInd><Dt><Dt>2026-03-03</Dt></Dt></Bal>
      <Bal><Tp><CdOrPrtry><Cd>CLBD</Cd></CdOrPrtry></Tp><Amt Ccy="USD">%s</Amt><CdtDbtInd>CRDT</CdtDbtInd><Dt><Dt>2026-03-03</Dt></Dt></Bal>
      <Ntry>
        <NtryRef>SWEEP-INT</NtryRef>
        <Amt Ccy="USD">15.00</Amt>
        <CdtDbtInd>CRDT</CdtDbtInd>
        <Sts>BOOK</Sts>
        <BookgDt><Dt>2026-03-03</Dt></BookgDt>
        <ValDt><Dt>2026-03-03</Dt></ValDt>
        <NtryDtls><TxDtls><Refs><AcctSvcrRef>BANK-SWEEP-99</AcctSvcrRef></Refs></TxDtls></NtryDtls>
      </Ntry>
    </Stmt>
  </BkToCstmrStmt>
</Document>`, nextOpenStr, nextCloseStr)
	stmtDay2, err := ParseISO20022Camt053([]byte(day2Camt))
	if err != nil {
		t.Fatalf("ParseISO20022Camt053(day2) failed: %v", err)
	}

	repDay2, err := ReconcileSettlementRun(gl, SettlementReconciliationRequest{
		RunID:                "run-20260303",
		OperatingCashAccount: "usd:operating_cash",
		CashInTransitAccount: "usd:cash_in_transit",
		FeeReceivableAccount: "usd:fee_receivable",
		FeeIncomeAccount:     "usd:fee_income",
		NSFFeeMinor:          2_500,
		Statement:            stmtDay2,
		ReturnACHFile:        r29Parsed,
		PendingItems: []PendingSettlementItem{
			{
				ItemID:          "pmt-r29",
				OriginatingTxID: "tx-pmt-r29",
				TraceNumber:     "011000010000201",
				Direction:       SettlementInboundCollection,
				Currency:        "USD",
				AmountMinor:     45_000,
			},
			{
				ItemID:          "pmt-inflight",
				OriginatingTxID: "tx-pmt-inflight",
				TraceNumber:     "011000010000202",
				Direction:       SettlementInboundCollection,
				Currency:        "USD",
				AmountMinor:     30_000,
			},
		},
	})
	if err != nil {
		t.Fatalf("ReconcileSettlementRun(day2) failed: %v", err)
	}
	if repDay2.ReturnedCount != 1 || len(repDay2.UnsettledInTransit) != 1 || len(repDay2.UnmatchedBankEntries) != 1 {
		t.Fatalf("unexpected day2 reconciliation counts: %+v", repDay2)
	}
	if !repDay2.LedgerBalanced || repDay2.ClosingCashMatchesStatement {
		t.Fatalf("expected LedgerBalanced=true and ClosingCashMatchesStatement=false (due to unbooked $15 bank sweep), got %+v", repDay2)
	}
}

func TestSCRAActiveDutyRetroactiveForgivenessMortgageTailAndReamortization(t *testing.T) {
	gl := NewGeneralLedger()
	for _, sp := range []AccountSpec{
		{ID: "usd:cash", Name: "Operating Cash", Type: AccountAsset, Currency: "USD"},
		{ID: "usd:loan_prin", Name: "Loan Principal Receivable", Type: AccountAsset, Currency: "USD"},
		{ID: "usd:accrued_int", Name: "Accrued Interest Receivable", Type: AccountAsset, Currency: "USD"},
		{ID: "usd:fee_rec", Name: "Fee Receivable", Type: AccountAsset, Currency: "USD"},
		{ID: "usd:equity", Name: "Paid-In Equity", Type: AccountEquity, Currency: "USD"},
		{ID: "usd:int_inc", Name: "Loan Interest Income", Type: AccountRevenue, Currency: "USD"},
		{ID: "usd:int_forgive", Name: "SCRA Interest Forgiveness Expense", Type: AccountExpense, Currency: "USD"},
		{ID: "usd:fee_inc", Name: "Loan Fee Income", Type: AccountRevenue, Currency: "USD"},
		{ID: "usd:refund_payable", Name: "Borrower Refund Payable", Type: AccountLiability, Currency: "USD"},
	} {
		if err := gl.RegisterAccount(sp); err != nil {
			t.Fatalf("RegisterAccount(%s) failed: %v", sp.ID, err)
		}
	}
	_, _ = gl.CommitTransaction(Transaction{
		TxID:        "seed-scra",
		Description: "fund cash",
		Timestamp:   time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
		Postings: []Posting{
			{AccountID: "usd:cash", Type: EntryDebit, AmountCents: 100_000_000, Currency: "USD"},
			{AccountID: "usd:equity", Type: EntryCredit, AmountCents: 100_000_000, Currency: "USD"},
		},
	})

	accts := LoanLedgerAccounts{
		Currency:                   "USD",
		CashAccountID:              "usd:cash",
		LoanPrincipalAccountID:     "usd:loan_prin",
		AccruedInterestAccountID:   "usd:accrued_int",
		FeeReceivableAccountID:     "usd:fee_rec",
		InterestIncomeAccountID:    "usd:int_inc",
		FeeIncomeAccountID:         "usd:fee_inc",
		EscrowOverpaymentAccountID: "usd:refund_payable",
	}

	servicer := NewLoanServicer()
	// 1. Pre-service Personal Loan at 18.00% (1800 bps) + $15.00/mo service fee (§ 3937(d)(1))
	// Originated 2025-10-01; Active duty starts 2026-01-01; Borrower pays through 2026-06-01 before submitting orders!
	origLoan, err := servicer.OriginateLoan(gl, FixedLoanSpec{
		LoanID:          "LN-SCRA-PERS",
		Profile:         LoanProfilePersonal,
		Currency:        "USD",
		PrincipalMinor:  2_400_000, // $24,000.00
		AnnualRateBps:   1800,      // 18.00% p.a.
		TermPeriods:     24,
		OriginationDate: time.Date(2025, 10, 1, 0, 0, 0, 0, time.UTC),
		DayCount:        DayCount30_360US,
	}, accts, LoanOriginationOptions{
		PeriodicServiceFeeMinor: 1_500, // $15.00/month service charge included in SCRA "interest" per § 3937(d)(1)
		DisbursementTxID:        "disb-scra-pers",
	})
	if err != nil {
		t.Fatalf("OriginateLoan LN-SCRA-PERS failed: %v", err)
	}

	// Collect 8 monthly installments: Nov 2025, Dec 2025, Jan 2026 (pre-service ends Jan 1), Feb..Jun 2026 (5 active-duty months!)
	collected, err := servicer.BillAndCollectThrough(gl, "LN-SCRA-PERS", time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC), "pers")
	if err != nil || collected != 8 {
		t.Fatalf("BillAndCollectThrough collected=%d err=%v, want 8", collected, err)
	}

	scraRes, err := ApplySCRAProtection(gl, servicer, SCRAProtectionRequest{
		LoanID:                         "LN-SCRA-PERS",
		ActiveDutyStartDate:            time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		AsOfDate:                       time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
		InterestForgivenessAccountID:   "usd:int_forgive",
		BorrowerRefundPayableAccountID: "usd:refund_payable",
	})
	if err != nil {
		t.Fatalf("ApplySCRAProtection personal loan failed: %v", err)
	}

	if scraRes.ActiveRateBps != 600 || scraRes.CappedRateBps != 600 {
		t.Fatalf("ActiveRateBps=%d CappedRateBps=%d, want 600", scraRes.ActiveRateBps, scraRes.CappedRateBps)
	}
	if scraRes.DeferredInterestMinor != 0 {
		t.Fatalf("SCRA excess interest must be forgiven, never deferred; got DeferredInterestMinor=%d", scraRes.DeferredInterestMinor)
	}
	// 5 protected monthly periods (Jan->Feb, Feb->Mar, Mar->Apr, Apr->May, May->Jun):
	// Each month had $15.00 (1_500) service fee -> RetroactiveExcessFeeMinor must equal 5 * 1_500 = 7_500!
	if scraRes.RetroactiveExcessFeeMinor != 7_500 {
		t.Fatalf("RetroactiveExcessFeeMinor = %d, want 7500 (5 months * $15.00)", scraRes.RetroactiveExcessFeeMinor)
	}
	if scraRes.RetroactiveExcessInterestMinor <= 0 || scraRes.TotalForgivenMinor <= 7_500 {
		t.Fatalf("expected positive retroactive excess interest forgiveness, got %+v", scraRes)
	}
	if scraRes.NewPeriodicPaymentMinor >= origLoan.CurrentScheduledPaymentMinor {
		t.Fatalf("expected periodic payment to strictly decrease: new=%d >= prior=%d",
			scraRes.NewPeriodicPaymentMinor, origLoan.CurrentScheduledPaymentMinor)
	}
	if !scraRes.ReamortizedSchedule.PrincipalExactConserved {
		t.Fatalf("expected re-amortized schedule PrincipalExactConserved=true")
	}

	// 2. Compare Mortgage (+1 year post-service tail per 50 U.S.C. § 3937(a)(1)(A)) vs Non-Mortgage (§ 3937(a)(1)(B))
	// Originated 2025-06-01; Active duty 2025-09-01 .. 2026-03-01; Evaluated at AsOfDate = 2026-09-01 (6 months post-service!)
	for _, tc := range []struct {
		id         string
		isMortgage bool
	}{
		{"LN-NON-MORT", false},
		{"LN-MORT-TAIL", true},
	} {
		_, err := servicer.OriginateLoan(gl, FixedLoanSpec{
			LoanID:          tc.id,
			Profile:         LoanProfilePersonal,
			Currency:        "USD",
			PrincipalMinor:  10_000_000, // $100,000.00
			AnnualRateBps:   900,        // 9.00% p.a.
			TermPeriods:     60,
			OriginationDate: time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC),
		}, accts, LoanOriginationOptions{
			IsMortgage:       tc.isMortgage,
			DisbursementTxID: "disb-" + tc.id,
		})
		if err != nil {
			t.Fatalf("OriginateLoan(%s) failed: %v", tc.id, err)
		}
		if _, err := servicer.BillAndCollectThrough(gl, tc.id, time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), tc.id); err != nil {
			t.Fatalf("BillAndCollectThrough(%s) failed: %v", tc.id, err)
		}
	}

	nonMortRes, err := ApplySCRAProtection(gl, servicer, SCRAProtectionRequest{
		LoanID:                       "LN-NON-MORT",
		ActiveDutyStartDate:          time.Date(2025, 9, 1, 0, 0, 0, 0, time.UTC),
		ActiveDutyEndDate:            time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
		NoticeReceivedDate:           time.Date(2026, 8, 15, 0, 0, 0, 0, time.UTC), // within 180 days of 2026-03-01
		AsOfDate:                     time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC),
		IsMortgage:                   false,
		InterestForgivenessAccountID: "usd:int_forgive",
	})
	if err != nil {
		t.Fatalf("ApplySCRAProtection non-mortgage failed: %v", err)
	}

	mortRes, err := ApplySCRAProtection(gl, servicer, SCRAProtectionRequest{
		LoanID:                       "LN-MORT-TAIL",
		ActiveDutyStartDate:          time.Date(2025, 9, 1, 0, 0, 0, 0, time.UTC),
		ActiveDutyEndDate:            time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
		NoticeReceivedDate:           time.Date(2026, 8, 15, 0, 0, 0, 0, time.UTC),
		AsOfDate:                     time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC),
		IsMortgage:                   true,
		InterestForgivenessAccountID: "usd:int_forgive",
	})
	if err != nil {
		t.Fatalf("ApplySCRAProtection mortgage failed: %v", err)
	}

	// Non-mortgage protection ended 2026-03-01; Mortgage protection extends +1 year to 2027-03-01!
	wantNonMortEnd := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	wantMortEnd := time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)
	if !nonMortRes.ProtectionEndDate.Equal(wantNonMortEnd) || nonMortRes.CurrentlyProtectedAsOf {
		t.Fatalf("non-mortgage ProtectionEndDate=%s CurrentlyProtected=%v, want %s / false",
			nonMortRes.ProtectionEndDate, nonMortRes.CurrentlyProtectedAsOf, wantNonMortEnd)
	}
	if !mortRes.ProtectionEndDate.Equal(wantMortEnd) || !mortRes.CurrentlyProtectedAsOf || mortRes.ActiveRateBps != 600 {
		t.Fatalf("mortgage ProtectionEndDate=%s CurrentlyProtected=%v ActiveRateBps=%d, want %s / true / 600",
			mortRes.ProtectionEndDate, mortRes.CurrentlyProtectedAsOf, mortRes.ActiveRateBps, wantMortEnd)
	}
	if mortRes.TotalForgivenMinor <= nonMortRes.TotalForgivenMinor {
		t.Fatalf("mortgage +1yr tail must forgive more excess interest (%d) than expired non-mortgage (%d)",
			mortRes.TotalForgivenMinor, nonMortRes.TotalForgivenMinor)
	}
	if mortRes.NewPeriodicPaymentMinor >= mortRes.PriorPeriodicPaymentMinor {
		t.Fatalf("mortgage periodic payment did not decrease: new=%d prior=%d",
			mortRes.NewPeriodicPaymentMinor, mortRes.PriorPeriodicPaymentMinor)
	}

	// 3. Reject post-service obligation (OriginatedDate >= ActiveDutyStartDate) and untimely >180d notice
	if _, err := ApplySCRAProtection(gl, servicer, SCRAProtectionRequest{
		LoanID:              "LN-SCRA-PERS",
		ActiveDutyStartDate: time.Date(2025, 9, 1, 0, 0, 0, 0, time.UTC), // BEFORE 2025-10-01 origination!
		AsOfDate:            time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
	}); !errors.Is(err, ErrSCRAIneligible) {
		t.Fatalf("expected ErrSCRAIneligible when OriginatedDate >= ActiveDutyStartDate, got %v", err)
	}

	if _, err := ApplySCRAProtection(gl, servicer, SCRAProtectionRequest{
		LoanID:              "LN-SCRA-PERS",
		ActiveDutyStartDate: time.Date(2025, 11, 1, 0, 0, 0, 0, time.UTC),
		ActiveDutyEndDate:   time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		NoticeReceivedDate:  time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC), // 212 days > 180 days!
		AsOfDate:            time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC),
	}); !errors.Is(err, ErrSCRAIneligible) {
		t.Fatalf("expected ErrSCRAIneligible when notice received > 180 days post-release, got %v", err)
	}

	// 4. Low-rate pre-service loan (4.50% = 450 bps, 0 fees) retains 450 bps (min(450, 600) == 450)
	_, err = servicer.OriginateLoan(gl, FixedLoanSpec{
		LoanID:          "LN-LOW-RATE",
		Currency:        "USD",
		PrincipalMinor:  500_000,
		AnnualRateBps:   450,
		TermPeriods:     12,
		OriginationDate: time.Date(2025, 10, 1, 0, 0, 0, 0, time.UTC),
	}, accts, LoanOriginationOptions{DisbursementTxID: "disb-low-rate"})
	if err != nil {
		t.Fatalf("OriginateLoan LN-LOW-RATE failed: %v", err)
	}
	_, _ = servicer.BillAndCollectThrough(gl, "LN-LOW-RATE", time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC), "low")
	lowRes, err := ApplySCRAProtection(gl, servicer, SCRAProtectionRequest{
		LoanID:              "LN-LOW-RATE",
		ActiveDutyStartDate: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		AsOfDate:            time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
	})
	if err != nil || lowRes.ActiveRateBps != 450 || lowRes.TotalForgivenMinor != 0 {
		t.Fatalf("expected low-rate loan to remain at 450 bps with 0 forgiveness, got %+v err=%v", lowRes, err)
	}

	// 5. Mid-month active-duty start (2026-01-16) with RefundExcessToBorrower=true credits BorrowerRefundPayable
	_, err = servicer.OriginateLoan(gl, FixedLoanSpec{
		LoanID:          "LN-REFUND-MID",
		Currency:        "USD",
		PrincipalMinor:  1_200_000,
		AnnualRateBps:   1500,
		TermPeriods:     12,
		OriginationDate: time.Date(2025, 12, 1, 0, 0, 0, 0, time.UTC),
	}, accts, LoanOriginationOptions{DisbursementTxID: "disb-refund-mid"})
	if err != nil {
		t.Fatalf("OriginateLoan LN-REFUND-MID failed: %v", err)
	}
	_, _ = servicer.BillAndCollectThrough(gl, "LN-REFUND-MID", time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC), "mid")
	refundBefore := gl.Balance("usd:refund_payable")
	midRes, err := ApplySCRAProtection(gl, servicer, SCRAProtectionRequest{
		LoanID:                         "LN-REFUND-MID",
		ActiveDutyStartDate:            time.Date(2026, 1, 16, 0, 0, 0, 0, time.UTC),
		AsOfDate:                       time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
		RefundExcessToBorrower:         true,
		InterestForgivenessAccountID:   "usd:int_forgive",
		BorrowerRefundPayableAccountID: "usd:refund_payable",
	})
	if err != nil || midRes.CreditedToBorrowerRefundMinor <= 0 {
		t.Fatalf("expected positive CreditedToBorrowerRefundMinor on mid-month SCRA refund, got %+v err=%v", midRes, err)
	}
	if gl.Balance("usd:refund_payable")-refundBefore != midRes.CreditedToBorrowerRefundMinor {
		t.Fatalf("usd:refund_payable delta != CreditedToBorrowerRefundMinor")
	}

	// 6. Verify GeneralLedger TrialBalance remains strictly balanced to 0 minor units after all SCRA postings
	tb, err := gl.TrialBalance("USD")
	if err != nil || !tb.Balanced || tb.TotalDebitMinor != tb.TotalCreditMinor {
		t.Fatalf("TrialBalance unbalanced after SCRA postings: %+v, err=%v", tb, err)
	}
}

func TestValidateLoanRegulatoryCapsUsuryPointsGraceAndPyramidalLateFees(t *testing.T) {
	policy := RegulatoryCapPolicy{
		JurisdictionCode:           "US-CONSUMER-36",
		Description:                "36% All-In APR Cap, 3% Points Cap, 5%/$25 Late Fee Cap, 15-Day Grace, Anti-Pyramiding",
		Currency:                   "USD",
		MaxNominalRateBps:          3600,
		MaxEffectiveRegZAPRBps:     3600,  // 36.00% Reg Z APR cap
		MaxOriginationPointsBps:    300,   // 3.00% max points
		MaxOriginationFeeFlatMinor: 50_000, // $500.00 max origination fee
		MaxLateFeeInstallmentBps:   500,   // 5.00% of installment
		MaxLateFeeFlatMinor:        2_500, // $25.00 flat cap
		MinGracePeriodDays:         15,
		ForbidPyramidalLateFees:    true,
	}

	// 1. Compliant loan passes cleanly
	goodSpec := FixedLoanSpec{
		LoanID:                     "LN-COMPLIANT",
		Currency:                   "USD",
		PrincipalMinor:             1_000_000, // $10,000.00
		AnnualRateBps:              1500,      // 15.00%
		TermPeriods:                24,
		OriginationDate:            time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		PrepaidFinanceChargesMinor: 20_000, // $200.00 (2.00% <= 3.00%)
	}
	goodRep, err := ValidateLoanRegulatoryCaps(policy, LoanRegulatoryRequest{
		Spec:                  goodSpec,
		LateFeeInstallmentBps: 400,   // 4.00%
		LateFeeFlatMinor:      1_500, // $15.00
		GracePeriodDays:       15,
	})
	if err != nil {
		t.Fatalf("ValidateLoanRegulatoryCaps(good) failed: %v", err)
	}
	if !goodRep.Compliant || goodRep.Err() != nil {
		t.Fatalf("expected compliant loan, got violations: %+v", goodRep.Violations)
	}

	// 2. Hidden-fee effective APR usury + excessive points + short grace + pyramidal late-fee violations
	predatorySpec := FixedLoanSpec{
		LoanID:          "LN-PREDATORY",
		Currency:        "USD",
		PrincipalMinor:  200_000, // $2,000.00
		AnnualRateBps:   3300,    // 33.00% nominal (< 36%), BUT fees push Reg Z APR > 36%!
		TermPeriods:     12,
		OriginationDate: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	badRep, err := ValidateLoanRegulatoryCaps(policy, LoanRegulatoryRequest{
		Spec:                       predatorySpec,
		OriginationPointsFeesMinor: 15_000, // $150.00 = 7.50% (> 3.00% cap!)
		PeriodicServiceFeeMinor:    1_000,  // $10.00/mo mandatory fee pushes effective APR > 49%!
		LateFeeFlatMinor:           3_500,  // $35.00 (> $25.00 flat cap & > 5% of installment!)
		GracePeriodDays:            5,      // < 15 days minimum grace
		AssessmentEvent: &LateFeeAssessmentCheck{
			InstallmentDueDate:        time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC),
			AssessmentDate:            time.Date(2026, 2, 6, 0, 0, 0, 0, time.UTC), // only 5 days after due date!
			ScheduledInstallmentMinor: 19_700,
			TimelyPaymentReceivedMinor: 19_700, // borrower paid FULL current installment on time!
			UnpaidPriorLateFeesMinor:  2_500,   // delinquency is solely an unpaid prior late fee -> PYRAMIDING!
			ProposedLateFeeMinor:      3_500,
		},
	})
	if err != nil {
		t.Fatalf("ValidateLoanRegulatoryCaps(predatory) failed: %v", err)
	}
	if badRep.Compliant || !errors.Is(badRep.Err(), ErrRegulatoryViolation) {
		t.Fatalf("expected non-compliant predatory report, got %+v", badRep)
	}

	gotCodes := make(map[RegulatoryViolationCode]bool)
	for _, v := range badRep.Violations {
		gotCodes[v.Code] = true
	}
	for _, expectedCode := range []RegulatoryViolationCode{
		ViolationEffectiveAPRUsury,
		ViolationOriginationPointsCap,
		ViolationLateFeeBpsCap,
		ViolationLateFeeFlatCap,
		ViolationGracePeriodTooShort,
		ViolationPyramidalLateFee,
	} {
		if !gotCodes[expectedCode] {
			t.Fatalf("missing expected violation code %s in %+v", expectedCode, badRep.Violations)
		}
	}

	// 3. Verify LoanServicer.OriginateLoan blocks non-compliant origination before touching the ledger
	servicer := NewLoanServicer()
	_, err = servicer.OriginateLoan(nil, predatorySpec, LoanLedgerAccounts{Currency: "USD"}, LoanOriginationOptions{
		OriginationFeeWithheldMinor: 15_000,
		PeriodicServiceFeeMinor:     1_000,
		RegulatoryPolicy:            &policy,
		GracePeriodDays:             15,
	})
	if !errors.Is(err, ErrRegulatoryViolation) {
		t.Fatalf("expected LoanServicer.OriginateLoan to reject predatory loan with ErrRegulatoryViolation, got %v", err)
	}
}

func BenchmarkEncodeParseNACHA100Entries(b *testing.B) {
	entries := make([]ACHEntryDetail, 100)
	for i := 0; i < 100; i++ {
		entries[i] = ACHEntryDetail{
			TransactionCode:  ACHCheckingDebit,
			RDFIRouting:      "121000358",
			DFIAccountNumber: fmt.Sprintf("1000000%04d", i),
			AmountMinor:      int64(25_000 + i*137),
			IndividualID:     fmt.Sprintf("BRW-%05d", i),
			IndividualName:   "BORROWER AUTOPAY",
			TraceNumber:      fmt.Sprintf("01100001%07d", i+1),
		}
	}
	file := &ACHFile{
		Header: ACHFileHeader{
			PriorityCode:             "01",
			ImmediateDestination:     "021000021",
			ImmediateOrigin:          "011000015",
			FileCreationDate:         "260316",
			FileCreationTime:         "0800",
			FileIDModifier:           "A",
			ImmediateDestinationName: "JPMORGAN CHASE",
			ImmediateOriginName:      "RAWGO SERVICING",
		},
		Batches: []ACHBatch{{
			Header: ACHBatchHeader{
				ServiceClassCode:        ACHServiceDebitsOnly,
				CompanyName:             "RAWGO SERVICING",
				CompanyID:               "1999999999",
				StandardEntryClassCode:  ACHSECPPD,
				CompanyEntryDescription: "LOAN PMT",
				EffectiveEntryDate:      "260316",
				ODFIRouting:             "011000015",
			},
			Entries: entries,
		}},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		raw, err := EncodeNACHA(file)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := ParseNACHA(raw); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkReconcileCamt053Statement100(b *testing.B) {
	const count = 100
	var xmlEntries strings.Builder
	var netMinor int64
	pendingTemplate := make([]PendingSettlementItem, count)

	for i := 0; i < count; i++ {
		amt := int64(50_000 + i*250)
		netMinor += amt
		amtStr, _ := FormatMinorAmount(amt, "USD")
		ref := fmt.Sprintf("01100001%07d", i+1)
		fmt.Fprintf(&xmlEntries, `<Ntry><NtryRef>N-%d</NtryRef><Amt Ccy="USD">%s</Amt><CdtDbtInd>CRDT</CdtDbtInd><Sts><Cd>BOOK</Cd></Sts><BookgDt><Dt>2026-03-16</Dt></BookgDt><ValDt><Dt>2026-03-16</Dt></ValDt><NtryDtls><TxDtls><Refs><EndToEndId>%s</EndToEndId></Refs></TxDtls></NtryDtls></Ntry>`,
			i+1, amtStr, ref)
		pendingTemplate[i] = PendingSettlementItem{
			ItemID:          fmt.Sprintf("item-%d", i+1),
			OriginatingTxID: fmt.Sprintf("orig-%d", i+1),
			TraceNumber:     ref,
			Direction:       SettlementInboundCollection,
			Currency:        "USD",
			AmountMinor:     amt,
		}
	}

	openingMinor := int64(10_000_000)
	closingMinor := openingMinor + netMinor
	closeStr, _ := FormatMinorAmount(closingMinor, "USD")
	camtBytes := []byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<Document xmlns="urn:iso:std:iso:20022:tech:xsd:camt.053.001.08">
  <BkToCstmrStmt>
    <Stmt>
      <Id>BENCH-STMT-100</Id>
      <Acct><Id><IBAN>GB29NWBK60161331926819</IBAN></Id><Ccy>USD</Ccy></Acct>
      <Bal><Tp><CdOrPrtry><Cd>OPBD</Cd></CdOrPrtry></Tp><Amt Ccy="USD">100000.00</Amt><CdtDbtInd>CRDT</CdtDbtInd><Dt><Dt>2026-03-16</Dt></Dt></Bal>
      <Bal><Tp><CdOrPrtry><Cd>CLBD</Cd></CdOrPrtry></Tp><Amt Ccy="USD">%s</Amt><CdtDbtInd>CRDT</CdtDbtInd><Dt><Dt>2026-03-16</Dt></Dt></Bal>
      %s
    </Stmt>
  </BkToCstmrStmt>
</Document>`, closeStr, xmlEntries.String()))

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		gl := NewGeneralLedger()
		_ = gl.RegisterAccount(AccountSpec{ID: "usd:op_cash", Type: AccountAsset, Currency: "USD"})
		_ = gl.RegisterAccount(AccountSpec{ID: "usd:transit", Type: AccountAsset, Currency: "USD"})
		_ = gl.RegisterAccount(AccountSpec{ID: "usd:loans", Type: AccountAsset, Currency: "USD"})
		_ = gl.RegisterAccount(AccountSpec{ID: "usd:equity", Type: AccountEquity, Currency: "USD"})
		_, _ = gl.CommitTransaction(Transaction{
			TxID: "seed",
			Postings: []Posting{
				{AccountID: "usd:op_cash", Type: EntryDebit, AmountCents: openingMinor, Currency: "USD"},
				{AccountID: "usd:loans", Type: EntryDebit, AmountCents: netMinor, Currency: "USD"},
				{AccountID: "usd:equity", Type: EntryCredit, AmountCents: openingMinor + netMinor, Currency: "USD"},
			},
		})
		for k := 0; k < count; k++ {
			it := pendingTemplate[k]
			_, _ = gl.CommitTransaction(Transaction{
				TxID: it.OriginatingTxID,
				Postings: []Posting{
					{AccountID: "usd:transit", Type: EntryDebit, AmountCents: it.AmountMinor, Currency: "USD"},
					{AccountID: "usd:loans", Type: EntryCredit, AmountCents: it.AmountMinor, Currency: "USD"},
				},
			})
		}

		stmt, err := ParseISO20022Camt053(camtBytes)
		if err != nil {
			b.Fatal(err)
		}
		rep, err := ReconcileSettlementRun(gl, SettlementReconciliationRequest{
			RunID:                "bench-run",
			OperatingCashAccount: "usd:op_cash",
			CashInTransitAccount: "usd:transit",
			PendingItems:         pendingTemplate,
			Statement:            stmt,
		})
		if err != nil || !rep.ClosingCashMatchesStatement || !rep.LedgerBalanced {
			b.Fatalf("reconcile failed: rep=%+v err=%v", rep, err)
		}
	}
}
