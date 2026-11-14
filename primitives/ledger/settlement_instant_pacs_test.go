package ledger

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestUETRValidationGenerationAndDeterminism(t *testing.T) {
	seen := make(map[string]struct{}, 64)
	for i := 0; i < 64; i++ {
		u, err := GenerateUETR()
		if err != nil {
			t.Fatalf("GenerateUETR() unexpected error: %v", err)
		}
		if err := ValidateUETR(u); err != nil {
			t.Fatalf("ValidateUETR(GenerateUETR()=%q) failed: %v", u, err)
		}
		if _, dup := seen[u]; dup {
			t.Fatalf("duplicate random UETR generated: %s", u)
		}
		seen[u] = struct{}{}
	}

	d1 := DeterministicUETR("fednow-showcase-tx-001")
	d2 := DeterministicUETR("fednow-showcase-tx-001")
	d3 := DeterministicUETR("fednow-showcase-tx-002")
	if d1 != d2 {
		t.Fatalf("DeterministicUETR not deterministic: %q != %q", d1, d2)
	}
	if d1 == d3 {
		t.Fatalf("DeterministicUETR collision across distinct seeds: %q", d1)
	}
	if err := ValidateUETR(d1); err != nil {
		t.Fatalf("ValidateUETR(DeterministicUETR) failed: %v", err)
	}

	invalidUETRs := []string{
		"",
		"f47ac10b-58cc-4372-a567-0e02b2c3d47",   // 35 chars
		"f47ac10b-58cc-4372-a567-0e02b2c3d4790", // 37 chars
		"F47AC10B-58CC-4372-A567-0E02B2C3D479",  // uppercase hex rejected by canonical ISO 20022 pattern
		"f47ac10b-58cc-1372-a567-0e02b2c3d479",  // UUIDv1 instead of v4
		"f47ac10b-58cc-5372-a567-0e02b2c3d479",  // UUIDv5 instead of v4
		"f47ac10b-58cc-4372-7567-0e02b2c3d479",  // invalid variant '7' (must be 8,9,a,b)
		"f47ac10b-58cc-4372-c567-0e02b2c3d479",  // invalid variant 'c'
		"f47ac10b_58cc-4372-a567-0e02b2c3d479",  // wrong separator
		"f47ac10b-58cc-4372-a567-0e02b2c3d47g",  // non-hex 'g'
	}
	for _, bad := range invalidUETRs {
		if err := ValidateUETR(bad); !errors.Is(err, ErrInvalidUETR) {
			t.Fatalf("ValidateUETR(%q) = %v, want ErrInvalidUETR", bad, err)
		}
	}
}

func TestISO20022Pacs008Pacs002Pacs004CodecsLimitsAndTamperRejection(t *testing.T) {
	t0 := time.Date(2026, 4, 10, 14, 22, 5, 0, time.UTC)
	uetr1 := DeterministicUETR("codec-pacs008-1")
	uetr2 := DeterministicUETR("codec-pacs008-2")

	// 1. pacs.008.001.08 round-trip with both ABA + BICFI and both Othr/Id + IBAN
	pacs008 := Pacs008CreditTransfer{
		MessageID:               "FDW-20260410-MSG01",
		CreationDateTime:        t0,
		InterbankSettlementDate: "2026-04-10",
		ClearingSystem:          ClearingFedNow,
		Currency:                "USD",
		Transactions: []Pacs008TxInfo{
			{
				InstructionID:      "INSTR-FDW-01",
				EndToEndID:         "E2E-FDW-01",
				UETR:               uetr1,
				Currency:           "USD",
				AmountMinor:        250_000_50, // $250,000.50
				AcceptanceDateTime: t0,
				InstructingAgent:   PacsAgent{ABARouting: "021000021", BICFI: "CHASUS33"},
				InstructedAgent:    PacsAgent{ABARouting: "121000358"},
				DebtorName:         "Apex Manufacturing LLC",
				DebtorAccountOther: "DDA-99001122",
				CreditorName:       "Pacific Turbine Supply Inc",
				CreditorIBAN:       "GB29 NWBK 6016 1331 9268 19",
				PurposeCode:        "SUPP",
				RemittanceUstrd:    "INV-2026-8841 Instant Settlement",
			},
			{
				InstructionID:        "INSTR-FDW-02",
				EndToEndID:           "E2E-FDW-02",
				UETR:                 uetr2,
				Currency:             "USD",
				AmountMinor:          749_999_50, // $749,999.50 (at $1M FedNow ceiling)
				InstructingAgent:     PacsAgent{ABARouting: "021000021"},
				InstructedAgent:      PacsAgent{BICFI: "BOFAUS3N"},
				DebtorName:           "Apex Manufacturing LLC",
				DebtorIBAN:           "DE89370400440532013000",
				CreditorName:         "Midwest Steel Corp",
				CreditorAccountOther: "CORP-77441100",
			},
		},
	}

	raw008, err := EncodeISO20022Pacs008(pacs008)
	if err != nil {
		t.Fatalf("EncodeISO20022Pacs008 failed: %v", err)
	}
	str008 := string(raw008)
	for _, wantToken := range []string{
		`xmlns="urn:iso:std:iso:20022:tech:xsd:pacs.008.001.08"`,
		`<NbOfTxs>2</NbOfTxs>`,
		`<TtlIntrBkSttlmAmt Ccy="USD">1000000.00</TtlIntrBkSttlmAmt>`,
		`<SttlmMtd>CLRG</SttlmMtd>`,
		`<Cd>FDW</Cd>`,
		`<Cd>SDVA</Cd>`,
		`<Prtry>INST</Prtry>`,
		`<ChrgBr>SLEV</ChrgBr>`,
		`<UETR>` + uetr1 + `</UETR>`,
		`<MmbId>021000021</MmbId>`,
		`<IBAN>GB29NWBK60161331926819</IBAN>`,
	} {
		if !strings.Contains(str008, wantToken) {
			t.Fatalf("pacs.008 XML missing expected token %s:\n%s", wantToken, str008)
		}
	}

	parsed008, err := ParseISO20022Pacs008(raw008)
	if err != nil {
		t.Fatalf("ParseISO20022Pacs008 round-trip failed: %v", err)
	}
	if parsed008.NumberOfTransactions != 2 || parsed008.TotalInterbankSettleMinor != 1_000_000_00 {
		t.Fatalf("unexpected parsed008 header totals: %+v", parsed008)
	}
	if parsed008.Transactions[0].CreditorIBAN != "GB29NWBK60161331926819" ||
		parsed008.Transactions[0].DebtorAccountOther != "DDA-99001122" {
		t.Fatalf("unexpected parsed008 account choice: %+v", parsed008.Transactions[0])
	}

	// Tamper 1: Header control sum mismatch (+1 cent)
	tamperedSum := bytes.Replace(raw008, []byte("1000000.00"), []byte("1000000.01"), 1)
	if _, err := ParseISO20022Pacs008(tamperedSum); !errors.Is(err, ErrInvalidISO20022) {
		t.Fatalf("expected ErrInvalidISO20022 on tampered TtlIntrBkSttlmAmt, got %v", err)
	}

	// Tamper 2: Header NbOfTxs count mismatch
	tamperedCnt := bytes.Replace(raw008, []byte("<NbOfTxs>2</NbOfTxs>"), []byte("<NbOfTxs>3</NbOfTxs>"), 1)
	if _, err := ParseISO20022Pacs008(tamperedCnt); !errors.Is(err, ErrInvalidISO20022) {
		t.Fatalf("expected ErrInvalidISO20022 on tampered NbOfTxs, got %v", err)
	}

	// Tamper 3: Fractional precision > 2dp, negative, NaN
	for _, badAmt := range []string{"250000.505", "-250000.50", "+250000.50", "NaN", "0.00"} {
		badXML := bytes.Replace(raw008, []byte("250000.50"), []byte(badAmt), 1)
		if _, err := ParseISO20022Pacs008(badXML); !errors.Is(err, ErrInvalidISO20022) {
			t.Fatalf("expected ErrInvalidISO20022 for malformed amount %q, got %v", badAmt, err)
		}
	}

	// 2. Network Value Limits: FedNow $1M default, FedNow $10M corporate override, RTP $10M default
	overFedNow := pacs008
	overFedNow.Transactions = []Pacs008TxInfo{pacs008.Transactions[0]}
	overFedNow.Transactions[0].AmountMinor = FedNowDefaultLimitMinor + 1 // $1,000,000.01
	if _, err := EncodeISO20022Pacs008(overFedNow); !errors.Is(err, ErrInstantAmountLimitExceeded) {
		t.Fatalf("expected ErrInstantAmountLimitExceeded for $1,000,000.01 on default FedNow, got %v", err)
	}

	// Corporate $10M FedNow profile override ($5,000,000.00)
	corpFedNow := overFedNow
	corpFedNow.MaxTxAmountMinor = RTPDefaultLimitMinor
	corpFedNow.Transactions[0].AmountMinor = 5_000_000_00
	corpXML, err := EncodeISO20022Pacs008(corpFedNow)
	if err != nil {
		t.Fatalf("EncodeISO20022Pacs008 corporate $10M FedNow override failed: %v", err)
	}
	if _, err := ParseISO20022Pacs008(corpXML); !errors.Is(err, ErrInstantAmountLimitExceeded) {
		t.Fatalf("default ParseISO20022Pacs008 should enforce $1M FDW limit, got %v", err)
	}
	if _, err := ParseISO20022Pacs008WithLimit(corpXML, RTPDefaultLimitMinor); err != nil {
		t.Fatalf("ParseISO20022Pacs008WithLimit($10M) failed: %v", err)
	}

	// RTP allows $10,000,000.00 by default and rejects $10,000,000.01
	rtpOK := overFedNow
	rtpOK.ClearingSystem = ClearingRTP
	rtpOK.Transactions[0].AmountMinor = RTPDefaultLimitMinor
	rtpXML, err := EncodeISO20022Pacs008(rtpOK)
	if err != nil {
		t.Fatalf("EncodeISO20022Pacs008 RTP $10M failed: %v", err)
	}
	if _, err := ParseISO20022Pacs008(rtpXML); err != nil {
		t.Fatalf("ParseISO20022Pacs008 RTP $10M failed: %v", err)
	}
	rtpOver := rtpOK
	rtpOver.Transactions = []Pacs008TxInfo{rtpOK.Transactions[0]}
	rtpOver.Transactions[0].AmountMinor = RTPDefaultLimitMinor + 1
	if _, err := EncodeISO20022Pacs008(rtpOver); !errors.Is(err, ErrInstantAmountLimitExceeded) {
		t.Fatalf("expected ErrInstantAmountLimitExceeded for $10,000,000.01 on RTP, got %v", err)
	}

	// Identifier validation checks: missing agent IDs, bad ABA, bad BIC, bad IBAN, bad UETR
	noAgent := rtpOK
	noAgent.Transactions = []Pacs008TxInfo{rtpOK.Transactions[0]}
	noAgent.Transactions[0].InstructedAgent = PacsAgent{}
	if _, err := EncodeISO20022Pacs008(noAgent); !errors.Is(err, ErrInvalidISO20022) {
		t.Fatalf("expected ErrInvalidISO20022 when agent lacks both ABA and BICFI, got %v", err)
	}
	badAgentABA := rtpOK
	badAgentABA.Transactions = []Pacs008TxInfo{rtpOK.Transactions[0]}
	badAgentABA.Transactions[0].InstructingAgent = PacsAgent{ABARouting: "021000029"}
	if _, err := EncodeISO20022Pacs008(badAgentABA); !errors.Is(err, ErrInvalidABARouting) {
		t.Fatalf("expected ErrInvalidABARouting on bad ABA, got %v", err)
	}
	badAgentBIC := rtpOK
	badAgentBIC.Transactions = []Pacs008TxInfo{rtpOK.Transactions[0]}
	badAgentBIC.Transactions[0].InstructedAgent = PacsAgent{BICFI: "badbic"}
	if _, err := EncodeISO20022Pacs008(badAgentBIC); !errors.Is(err, ErrInvalidBIC) {
		t.Fatalf("expected ErrInvalidBIC on bad BIC, got %v", err)
	}
	badAcctIBAN := rtpOK
	badAcctIBAN.Transactions = []Pacs008TxInfo{rtpOK.Transactions[0]}
	badAcctIBAN.Transactions[0].CreditorIBAN = "GB99NWBK60161331926819"
	if _, err := EncodeISO20022Pacs008(badAcctIBAN); !errors.Is(err, ErrInvalidIBAN) {
		t.Fatalf("expected ErrInvalidIBAN on bad CreditorIBAN, got %v", err)
	}

	// 3. pacs.002.001.10 round-trip (ACSC + RJCT) and missing RJCT reason check
	pacs002 := Pacs002StatusReport{
		MessageID:         "PACS002-FDW-20260410-01",
		CreationDateTime:  t0.Add(285 * time.Millisecond),
		InstructingAgent:  PacsAgent{ABARouting: "121000358", BICFI: "BOFAUS3N"},
		InstructedAgent:   PacsAgent{ABARouting: "021000021", BICFI: "CHASUS33"},
		OriginalMessageID: "FDW-20260410-MSG01",
		GroupStatus:       InstantStatusPartiallyAccept,
		Transactions: []Pacs002TxStatus{
			{
				StatusID:                "STS-1",
				OriginalInstructionID:   "INSTR-FDW-01",
				OriginalEndToEndID:      "E2E-FDW-01",
				OriginalUETR:            uetr1,
				TransactionStatus:       InstantStatusSettled,
				AcceptanceDateTime:      t0.Add(250 * time.Millisecond),
				EffectiveSettlementDate: "2026-04-10",
			},
			{
				StatusID:              "STS-2",
				OriginalInstructionID: "INSTR-FDW-02",
				OriginalEndToEndID:    "E2E-FDW-02",
				OriginalUETR:          uetr2,
				TransactionStatus:     InstantStatusRejected,
				ReasonCode:            ReasonClosedAccount,
				AdditionalInfo:        "Creditor account closed",
				AcceptanceDateTime:    t0.Add(260 * time.Millisecond),
			},
		},
	}
	raw002, err := EncodeISO20022Pacs002(pacs002)
	if err != nil {
		t.Fatalf("EncodeISO20022Pacs002 failed: %v", err)
	}
	if !strings.Contains(string(raw002), `xmlns="urn:iso:std:iso:20022:tech:xsd:pacs.002.001.10"`) {
		t.Fatalf("pacs.002 missing canonical namespace:\n%s", string(raw002))
	}
	parsed002, err := ParseISO20022Pacs002(raw002)
	if err != nil {
		t.Fatalf("ParseISO20022Pacs002 round-trip failed: %v", err)
	}
	if len(parsed002.Transactions) != 2 ||
		parsed002.Transactions[0].TransactionStatus != InstantStatusSettled ||
		parsed002.Transactions[0].EffectiveSettlementDate != "2026-04-10" ||
		parsed002.Transactions[1].ReasonCode != ReasonClosedAccount {
		t.Fatalf("unexpected parsed002: %+v", parsed002)
	}

	// RJCT without reason code must fail
	bad002 := pacs002
	bad002.Transactions = []Pacs002TxStatus{{
		OriginalEndToEndID: "E2E-FDW-02",
		OriginalUETR:       uetr2,
		TransactionStatus:  InstantStatusRejected,
	}}
	if _, err := EncodeISO20022Pacs002(bad002); !errors.Is(err, ErrInvalidISO20022) {
		t.Fatalf("expected ErrInvalidISO20022 on RJCT without ReasonCode, got %v", err)
	}

	// 4. pacs.004.001.09 round-trip, Rtrd <= Orgnl check, and header control sum tamper check
	pacs004 := Pacs004PaymentReturn{
		MessageID:               "PACS004-FDW-20260411-01",
		CreationDateTime:        t0.Add(24 * time.Hour),
		InterbankSettlementDate: "2026-04-11",
		ClearingSystem:          ClearingFedNow,
		Currency:                "USD",
		Transactions: []Pacs004ReturnTx{
			{
				ReturnID:                  "RTR-FDW-001",
				OriginalMessageID:         "FDW-20260410-MSG01",
				OriginalInstructionID:     "INSTR-FDW-01",
				OriginalEndToEndID:        "E2E-FDW-01",
				OriginalUETR:              uetr1,
				Currency:                  "USD",
				OriginalInterbankAmtMinor: 250_000_50,
				ReturnedInterbankAmtMinor: 100_000_00, // partial return <= original
				ReturnReasonCode:          ReasonCustomerReturnRequest,
				AdditionalInfo:            "Authorized partial refund MD06",
				InstructingAgent:          PacsAgent{ABARouting: "121000358"},
				InstructedAgent:           PacsAgent{ABARouting: "021000021"},
			},
		},
	}
	raw004, err := EncodeISO20022Pacs004(pacs004)
	if err != nil {
		t.Fatalf("EncodeISO20022Pacs004 failed: %v", err)
	}
	if !strings.Contains(string(raw004), `xmlns="urn:iso:std:iso:20022:tech:xsd:pacs.004.001.09"`) {
		t.Fatalf("pacs.004 missing canonical namespace:\n%s", string(raw004))
	}
	parsed004, err := ParseISO20022Pacs004(raw004)
	if err != nil {
		t.Fatalf("ParseISO20022Pacs004 round-trip failed: %v", err)
	}
	if parsed004.TotalReturnedInterbankMinor != 100_000_00 ||
		parsed004.Transactions[0].ReturnReasonCode != ReasonCustomerReturnRequest {
		t.Fatalf("unexpected parsed004: %+v", parsed004)
	}

	// RtrdIntrBkSttlmAmt > OrgnlIntrBkSttlmAmt must fail
	overReturn := pacs004
	overReturn.Transactions = []Pacs004ReturnTx{pacs004.Transactions[0]}
	overReturn.Transactions[0].ReturnedInterbankAmtMinor = 250_000_51
	if _, err := EncodeISO20022Pacs004(overReturn); !errors.Is(err, ErrInvalidISO20022) {
		t.Fatalf("expected ErrInvalidISO20022 when Rtrd > Orgnl, got %v", err)
	}

	// Tampered TtlRtrdIntrBkSttlmAmt must fail ParseISO20022Pacs004
	tampered004 := bytes.Replace(raw004, []byte(`<TtlRtrdIntrBkSttlmAmt Ccy="USD">100000.00</TtlRtrdIntrBkSttlmAmt>`),
		[]byte(`<TtlRtrdIntrBkSttlmAmt Ccy="USD">100000.01</TtlRtrdIntrBkSttlmAmt>`), 1)
	if _, err := ParseISO20022Pacs004(tampered004); !errors.Is(err, ErrInvalidISO20022) {
		t.Fatalf("expected ErrInvalidISO20022 on tampered pacs.004 control sum, got %v", err)
	}
}

func assertRailInvariants(t *testing.T, gl *GeneralLedger, rail *InstantPaymentRail, step string) {
	t.Helper()
	tb, err := gl.TrialBalance("USD")
	if err != nil {
		t.Fatalf("[%s] TrialBalance error: %v", step, err)
	}
	if !tb.Balanced || tb.TotalDebitMinor != tb.TotalCreditMinor || tb.TotalGrossDebitMinor != tb.TotalGrossCreditMinor {
		t.Fatalf("[%s] TrialBalance unbalanced: %+v", step, tb)
	}
	bs, err := gl.BalanceSheet("USD", time.Time{})
	if err != nil {
		t.Fatalf("[%s] BalanceSheet error: %v", step, err)
	}
	if !bs.Balanced {
		t.Fatalf("[%s] BalanceSheet unbalanced: %+v", step, bs)
	}
	snap := rail.Snapshot()
	if !snap.TrialBalanceOK {
		t.Fatalf("[%s] rail.Snapshot().TrialBalanceOK == false: %+v", step, snap)
	}
	if gl.Balance("usd:return_suspense") != 0 {
		t.Fatalf("[%s] leaked return_suspense balance = %d, want 0", step, gl.Balance("usd:return_suspense"))
	}
	if gl.Balance("usd:inflight_hold") != snap.InFlightHoldMinor {
		t.Fatalf("[%s] inflight_hold GL balance (%d) != InFlightHoldMinor (%d)",
			step, gl.Balance("usd:inflight_hold"), snap.InFlightHoldMinor)
	}
}

func TestInstantPaymentRailLifecycleIdempotencyLiquidityAndLoanPayoff(t *testing.T) {
	gl := NewGeneralLedger()
	coa := []AccountSpec{
		{ID: "usd:operating_cash", Name: "USD Operating Bank Cash", Type: AccountAsset, Currency: "USD", EnforceNonNegative: true},
		{ID: "usd:fednow_reserve", Name: "USD FedNow Master Prefunded Reserve", Type: AccountAsset, Currency: "USD", EnforceNonNegative: true},
		{ID: "usd:inflight_hold", Name: "USD FedNow Outbound In-Flight Hold", Type: AccountLiability, Currency: "USD", EnforceNonNegative: true},
		{ID: "usd:return_suspense", Name: "USD FedNow Return Clearing Suspense", Type: AccountLiability, Currency: "USD", EnforceNonNegative: true},
		{ID: "usd:dda:alice", Name: "Alice Commercial Checking DDA", Type: AccountLiability, Currency: "USD", EnforceNonNegative: true},
		{ID: "usd:dda:bob", Name: "Bob Treasury Checking DDA", Type: AccountLiability, Currency: "USD", EnforceNonNegative: true},
		{ID: "usd:loan_principal", Name: "USD Loan Principal Receivable", Type: AccountAsset, Currency: "USD", EnforceNonNegative: true},
		{ID: "usd:accrued_interest", Name: "USD Accrued Interest Receivable", Type: AccountAsset, Currency: "USD", EnforceNonNegative: true},
		{ID: "usd:fee_receivable", Name: "USD Borrower Fee Receivable", Type: AccountAsset, Currency: "USD", EnforceNonNegative: true},
		{ID: "usd:interest_income", Name: "USD Loan Interest Income", Type: AccountRevenue, Currency: "USD"},
		{ID: "usd:fee_income", Name: "USD Loan Fee Income", Type: AccountRevenue, Currency: "USD"},
		{ID: "usd:escrow", Name: "USD Borrower Overpayment Escrow", Type: AccountLiability, Currency: "USD"},
		{ID: "usd:equity", Name: "USD Paid-In Capital", Type: AccountEquity, Currency: "USD"},
	}
	for _, sp := range coa {
		if err := gl.RegisterAccount(sp); err != nil {
			t.Fatalf("RegisterAccount(%s) failed: %v", sp.ID, err)
		}
	}

	tBase := time.Date(2026, 4, 15, 10, 0, 0, 0, time.UTC)

	// Seed institution equity ($1,000,000.00) and Alice's customer deposit ($600,000.00) -> $1,600,000.00 in Operating Cash
	if _, err := gl.CommitTransaction(Transaction{
		TxID:        "tx-seed-bank-and-alice",
		Description: "initial capital and customer deposit",
		Timestamp:   tBase,
		Postings: []Posting{
			{AccountID: "usd:operating_cash", Type: EntryDebit, AmountCents: 1_600_000_00, Currency: "USD"},
			{AccountID: "usd:equity", Type: EntryCredit, AmountCents: 1_000_000_00, Currency: "USD"},
			{AccountID: "usd:dda:alice", Type: EntryCredit, AmountCents: 600_000_00, Currency: "USD"},
		},
	}); err != nil {
		t.Fatalf("seed transaction failed: %v", err)
	}

	// Originate a $20,000.00 personal loan on LoanServicer to test instant inbound payoff via ReceiveInboundPacs008
	servicer := NewLoanServicer()
	loanOrigDate := time.Date(2026, 3, 15, 0, 0, 0, 0, time.UTC)
	loanSpec := FixedLoanSpec{
		LoanID:          "LN-INST-9001",
		Profile:         LoanProfilePersonal,
		Currency:        "USD",
		PrincipalMinor:  20_000_00,
		AnnualRateBps:   1200, // 12.00% APR (30/360: 1 month stub = $200.00 interest)
		TermPeriods:     12,
		OriginationDate: loanOrigDate,
	}
	_, err := servicer.OriginateLoan(gl, loanSpec, LoanLedgerAccounts{
		Currency:                   "USD",
		CashAccountID:              "usd:operating_cash",
		LoanPrincipalAccountID:     "usd:loan_principal",
		AccruedInterestAccountID:   "usd:accrued_interest",
		FeeReceivableAccountID:     "usd:fee_receivable",
		InterestIncomeAccountID:    "usd:interest_income",
		FeeIncomeAccountID:         "usd:fee_income",
		EscrowOverpaymentAccountID: "usd:escrow",
	}, LoanOriginationOptions{
		DisbursementTxID: "tx-orig-ln-inst-9001",
		PostedAt:         loanOrigDate,
	})
	if err != nil {
		t.Fatalf("OriginateLoan failed: %v", err)
	}

	rail, err := NewInstantPaymentRail(gl, InstantRailConfig{
		Network:                 ClearingFedNow,
		Currency:                "USD",
		InstitutionABA:          "021000021",
		InstitutionBIC:          "CHASUS33",
		PrefundedReserveAccount: "usd:fednow_reserve",
		InFlightClearingAccount: "usd:inflight_hold",
		ReturnSuspenseAccount:   "usd:return_suspense",
		Servicer:                servicer,
	})
	if err != nil {
		t.Fatalf("NewInstantPaymentRail failed: %v", err)
	}
	assertRailInvariants(t, gl, rail, "init")

	// Step 1: Prefund FedNow reserve with $500,000.00
	if err := rail.FundReserve("tx-prefund-01", "usd:operating_cash", 500_000_00, tBase.Unix()); err != nil {
		t.Fatalf("FundReserve failed: %v", err)
	}
	assertRailInvariants(t, gl, rail, "after-prefund")
	if rail.AvailableLiquidityMinor() != 500_000_00 || gl.Balance("usd:fednow_reserve") != 500_000_00 {
		t.Fatalf("unexpected reserve liquidity after prefund: avail=%d", rail.AvailableLiquidityMinor())
	}

	// Step 2: Submit outbound pacs.008 #1 ($150,000.00 from Alice DDA) + verify UETR idempotency & hold
	uetrOut1 := DeterministicUETR("outbound-alice-1")
	outTx1 := Pacs008TxInfo{
		InstructionID:   "INSTR-OUT-1",
		EndToEndID:      "E2E-OUT-1",
		UETR:            uetrOut1,
		AmountMinor:     150_000_00,
		InstructedAgent: PacsAgent{ABARouting: "121000358", BICFI: "BOFAUS3N"},
		DebtorName:      "Alice Commercial LLC",
		DebtorAccountOther: "ALICE-DDA-001",
		CreditorName:    "West Coast Vendor Inc",
		CreditorAccountOther: "VENDOR-8899",
		RemittanceUstrd: "Invoice #4401",
	}
	rec1, xml1, err := rail.SubmitOutboundPacs008("usd:dda:alice", outTx1, "MSG-OUT-01", tBase.Add(time.Second))
	if err != nil {
		t.Fatalf("SubmitOutboundPacs008 #1 failed: %v", err)
	}
	assertRailInvariants(t, gl, rail, "after-submit-1")

	if rec1.State != InstantStatePending || gl.Balance("usd:dda:alice") != 450_000_00 {
		t.Fatalf("expected Alice balance 45000000 and state PENDING, got bal=%d state=%s",
			gl.Balance("usd:dda:alice"), rec1.State)
	}
	if rail.InFlightHoldMinor() != 150_000_00 || rail.AvailableLiquidityMinor() != 350_000_00 {
		t.Fatalf("expected hold=15000000 and avail=35000000, got hold=%d avail=%d",
			rail.InFlightHoldMinor(), rail.AvailableLiquidityMinor())
	}

	// Idempotent replay of exact same UETR must not double-debit or double-hold!
	rec1Replay, xml1Replay, err := rail.SubmitOutboundPacs008("usd:dda:alice", outTx1, "MSG-OUT-01", tBase.Add(2*time.Second))
	if err != nil {
		t.Fatalf("idempotent SubmitOutboundPacs008 replay failed: %v", err)
	}
	if rec1Replay.HoldTxID != rec1.HoldTxID || !bytes.Equal(xml1, xml1Replay) || gl.Balance("usd:dda:alice") != 450_000_00 {
		t.Fatalf("idempotent replay mutated state: alice=%d", gl.Balance("usd:dda:alice"))
	}

	// Conflicting replay with same UETR but different amount must fail with ErrInstantConflict!
	conflictTx := outTx1
	conflictTx.AmountMinor = 150_000_01
	if _, _, err := rail.SubmitOutboundPacs008("usd:dda:alice", conflictTx, "MSG-CONFLICT", tBase); !errors.Is(err, ErrInstantConflict) {
		t.Fatalf("expected ErrInstantConflict on conflicting UETR reuse, got %v", err)
	}

	// Step 3: AM04 Insufficient Prefunded Liquidity Guard while $150k hold is uncommitted in flight!
	// Raw reserve is still $500k, but AvailableLiquidityMinor() is $350k. Requesting $400k must fail with AM04!
	overLiqTx := outTx1
	overLiqTx.UETR = DeterministicUETR("outbound-over-liquidity")
	overLiqTx.EndToEndID = "E2E-OVER-LIQ"
	overLiqTx.AmountMinor = 400_000_00
	if _, _, err := rail.SubmitOutboundPacs008("usd:dda:alice", overLiqTx, "MSG-AM04", tBase); !errors.Is(err, ErrInsufficientPrefundedLiquidity) {
		t.Fatalf("expected ErrInsufficientPrefundedLiquidity (AM04), got %v", err)
	}
	assertRailInvariants(t, gl, rail, "after-am04-guard")

	// Step 4: Settle outbound #1 via pacs.002 ACSC (sub-second 420ms finality)
	settleRep1 := &Pacs002StatusReport{
		MessageID:         "PACS002-CALLBACK-01",
		CreationDateTime:  tBase.Add(1420 * time.Millisecond),
		InstructingAgent:  PacsAgent{ABARouting: "121000358"},
		InstructedAgent:   PacsAgent{ABARouting: "021000021"},
		OriginalMessageID: "MSG-OUT-01",
		GroupStatus:       InstantStatusSettled,
		Transactions: []Pacs002TxStatus{{
			StatusID:                "STS-OUT-1",
			OriginalEndToEndID:      "E2E-OUT-1",
			OriginalUETR:            uetrOut1,
			TransactionStatus:       InstantStatusSettled,
			AcceptanceDateTime:      tBase.Add(1420 * time.Millisecond),
			EffectiveSettlementDate: "2026-04-15",
		}},
	}
	sum1, err := rail.SettlePacs002Status(settleRep1)
	if err != nil {
		t.Fatalf("SettlePacs002Status ACSC failed: %v", err)
	}
	assertRailInvariants(t, gl, rail, "after-acsc-1")
	if sum1.SettledCount != 1 || sum1.Records[0].FinalityMillis != 420 {
		t.Fatalf("expected SettledCount=1 and FinalityMillis=420, got %+v", sum1)
	}
	if rail.InFlightHoldMinor() != 0 || gl.Balance("usd:fednow_reserve") != 350_000_00 || rail.AvailableLiquidityMinor() != 350_000_00 {
		t.Fatalf("unexpected balances after ACSC: hold=%d reserve=%d avail=%d",
			rail.InFlightHoldMinor(), gl.Balance("usd:fednow_reserve"), rail.AvailableLiquidityMinor())
	}

	// Duplicate ACSC callback must be idempotent!
	sum1Dup, err := rail.SettlePacs002Status(settleRep1)
	if err != nil || sum1Dup.SettledCount != 0 || gl.Balance("usd:fednow_reserve") != 350_000_00 {
		t.Fatalf("duplicate ACSC was not idempotent: sum=%+v err=%v", sum1Dup, err)
	}

	// Step 5: Outbound RJCT (AC04 Closed Account & AB05 Timeout) atomic hold release with ZERO leaked balance
	uetrRjctAC04 := DeterministicUETR("outbound-rjct-ac04")
	uetrRjctAB05 := DeterministicUETR("outbound-rjct-ab05")

	txAC04 := outTx1
	txAC04.UETR = uetrRjctAC04
	txAC04.EndToEndID = "E2E-RJCT-AC04"
	txAC04.AmountMinor = 60_000_00
	if _, _, err := rail.SubmitOutboundPacs008("usd:dda:alice", txAC04, "MSG-OUT-AC04", tBase.Add(5*time.Second)); err != nil {
		t.Fatalf("SubmitOutboundPacs008 AC04 candidate failed: %v", err)
	}

	txAB05 := outTx1
	txAB05.UETR = uetrRjctAB05
	txAB05.EndToEndID = "E2E-RJCT-AB05"
	txAB05.AmountMinor = 40_000_00
	if _, _, err := rail.SubmitOutboundPacs008("usd:dda:alice", txAB05, "MSG-OUT-AB05", tBase.Add(5*time.Second)); err != nil {
		t.Fatalf("SubmitOutboundPacs008 AB05 candidate failed: %v", err)
	}
	assertRailInvariants(t, gl, rail, "after-rjct-holds")

	// Alice balance dropped from $450k -> $350k; InFlightHold is $100k; AvailableLiquidity is $250k
	if gl.Balance("usd:dda:alice") != 350_000_00 || rail.InFlightHoldMinor() != 100_000_00 || rail.AvailableLiquidityMinor() != 250_000_00 {
		t.Fatalf("unexpected mid-flight state: alice=%d hold=%d avail=%d",
			gl.Balance("usd:dda:alice"), rail.InFlightHoldMinor(), rail.AvailableLiquidityMinor())
	}

	rjctXML, err := EncodeISO20022Pacs002(Pacs002StatusReport{
		MessageID:         "PACS002-RJCT-BATCH",
		CreationDateTime:  tBase.Add(6 * time.Second),
		InstructingAgent:  PacsAgent{ABARouting: "121000358"},
		InstructedAgent:   PacsAgent{ABARouting: "021000021"},
		OriginalMessageID: "MSG-OUT-AC04",
		GroupStatus:       InstantStatusRejected,
		Transactions: []Pacs002TxStatus{
			{
				StatusID:           "STS-RJCT-1",
				OriginalEndToEndID: "E2E-RJCT-AC04",
				OriginalUETR:       uetrRjctAC04,
				TransactionStatus:  InstantStatusRejected,
				ReasonCode:         ReasonClosedAccount,
				AdditionalInfo:     "Account closed at receiving FI",
			},
			{
				StatusID:           "STS-RJCT-2",
				OriginalEndToEndID: "E2E-RJCT-AB05",
				OriginalUETR:       uetrRjctAB05,
				TransactionStatus:  InstantStatusRejected,
				ReasonCode:         ReasonTimeout,
				AdditionalInfo:     "Creditor FI SLA timeout",
			},
		},
	})
	if err != nil {
		t.Fatalf("EncodeISO20022Pacs002 RJCT failed: %v", err)
	}
	rjctSum, err := rail.SettlePacs002XML(rjctXML)
	if err != nil {
		t.Fatalf("SettlePacs002XML RJCT failed: %v", err)
	}
	assertRailInvariants(t, gl, rail, "after-rjct-release")

	if rjctSum.RejectedCount != 2 || rjctSum.ReleasedHoldAmountMinor != 100_000_00 {
		t.Fatalf("expected 2 rejections releasing 10000000, got %+v", rjctSum)
	}
	if rail.InFlightHoldMinor() != 0 || gl.Balance("usd:dda:alice") != 450_000_00 || rail.AvailableLiquidityMinor() != 350_000_00 {
		t.Fatalf("expected zero leaked hold and restored Alice/liquidity balances, got hold=%d alice=%d avail=%d",
			rail.InFlightHoldMinor(), gl.Balance("usd:dda:alice"), rail.AvailableLiquidityMinor())
	}

	// Step 6: Post-settlement pacs.004 Return on settled UETR #1 ($50k partial MD06 + $100k remainder DUPL)
	partialRet := &Pacs004PaymentReturn{
		MessageID:               "PACS004-RET-01",
		CreationDateTime:        tBase.Add(2 * time.Hour),
		InterbankSettlementDate: "2026-04-15",
		ClearingSystem:          ClearingFedNow,
		Currency:                "USD",
		Transactions: []Pacs004ReturnTx{{
			ReturnID:                  "RTR-OUT1-PART1",
			OriginalMessageID:         "MSG-OUT-01",
			OriginalEndToEndID:        "E2E-OUT-1",
			OriginalUETR:              uetrOut1,
			Currency:                  "USD",
			OriginalInterbankAmtMinor: 150_000_00,
			ReturnedInterbankAmtMinor: 50_000_00,
			ReturnReasonCode:          ReasonCustomerReturnRequest,
			InstructingAgent:          PacsAgent{ABARouting: "121000358"},
			InstructedAgent:           PacsAgent{ABARouting: "021000021"},
		}},
	}
	retSum1, err := rail.ProcessPacs004Return(partialRet)
	if err != nil {
		t.Fatalf("ProcessPacs004Return partial failed: %v", err)
	}
	assertRailInvariants(t, gl, rail, "after-partial-pacs004")
	if retSum1.Records[0].State != InstantStatePartiallyReturned ||
		gl.Balance("usd:dda:alice") != 500_000_00 ||
		gl.Balance("usd:fednow_reserve") != 400_000_00 {
		t.Fatalf("unexpected state after partial return: rec=%+v alice=%d reserve=%d",
			retSum1.Records[0], gl.Balance("usd:dda:alice"), gl.Balance("usd:fednow_reserve"))
	}

	// Idempotent RtrId replay check
	if _, err := rail.ProcessPacs004Return(partialRet); err != nil || gl.Balance("usd:dda:alice") != 500_000_00 {
		t.Fatalf("RtrId replay was not idempotent: err=%v alice=%d", err, gl.Balance("usd:dda:alice"))
	}

	// Over-return (> remaining $100k) must fail with ErrInvalidInstantReturn
	overCumRet := &Pacs004PaymentReturn{
		MessageID:               "PACS004-RET-OVER",
		CreationDateTime:        tBase.Add(3 * time.Hour),
		InterbankSettlementDate: "2026-04-15",
		ClearingSystem:          ClearingFedNow,
		Currency:                "USD",
		Transactions: []Pacs004ReturnTx{{
			ReturnID:                  "RTR-OUT1-OVER",
			OriginalEndToEndID:        "E2E-OUT-1",
			OriginalUETR:              uetrOut1,
			Currency:                  "USD",
			OriginalInterbankAmtMinor: 150_000_00,
			ReturnedInterbankAmtMinor: 100_000_01,
			ReturnReasonCode:          ReasonDuplicatePayment,
			InstructingAgent:          PacsAgent{ABARouting: "121000358"},
			InstructedAgent:           PacsAgent{ABARouting: "021000021"},
		}},
	}
	if _, err := rail.ProcessPacs004Return(overCumRet); !errors.Is(err, ErrInvalidInstantReturn) {
		t.Fatalf("expected ErrInvalidInstantReturn on cumulative over-return, got %v", err)
	}

	// Remainder $100k return transitions UETR #1 to InstantStateReturned
	remRet := overCumRet
	remRet.MessageID = "PACS004-RET-02"
	remRet.Transactions[0].ReturnID = "RTR-OUT1-PART2"
	remRet.Transactions[0].ReturnedInterbankAmtMinor = 100_000_00
	retSum2, err := rail.ProcessPacs004Return(remRet)
	if err != nil {
		t.Fatalf("ProcessPacs004Return remainder failed: %v", err)
	}
	assertRailInvariants(t, gl, rail, "after-full-pacs004")
	if retSum2.Records[0].State != InstantStateReturned ||
		gl.Balance("usd:dda:alice") != 600_000_00 ||
		gl.Balance("usd:fednow_reserve") != 500_000_00 {
		t.Fatalf("expected full restoration after full return, got rec=%+v alice=%d reserve=%d",
			retSum2.Records[0], gl.Balance("usd:dda:alice"), gl.Balance("usd:fednow_reserve"))
	}

	// Step 7: Inbound ReceiveInboundPacs008 — ACSC deposit credit, RJCT AC04 closed, RJCT AC01 unknown, and Servicer Loan Payoff!
	beneficiaryMap := map[string]string{
		"BOB-ACCT-777":   "usd:dda:bob",
		"CLOSED-ACCT-00": "usd:dda:closed",
		"LOAN-PAYOFF-99": "usd:loan_principal",
	}
	closedMap := map[string]bool{
		"CLOSED-ACCT-00": true,
	}

	// 7a. Valid inbound credit to Bob ($75,000.00) -> ACSC
	uetrInBob := DeterministicUETR("inbound-bob-1")
	inBobMsg := &Pacs008CreditTransfer{
		MessageID:               "IN-PACS008-BOB",
		CreationDateTime:        tBase.Add(4 * time.Hour),
		InterbankSettlementDate: "2026-04-15",
		ClearingSystem:          ClearingFedNow,
		Currency:                "USD",
		Transactions: []Pacs008TxInfo{{
			EndToEndID:           "E2E-IN-BOB-1",
			UETR:                 uetrInBob,
			Currency:             "USD",
			AmountMinor:          75_000_00,
			InstructingAgent:     PacsAgent{ABARouting: "111000025"},
			InstructedAgent:      PacsAgent{ABARouting: "021000021"},
			DebtorName:           "External Payer Corp",
			DebtorAccountOther:   "EXT-12345",
			CreditorName:         "Bob Treasury",
			CreditorAccountOther: "BOB-ACCT-777",
		}},
	}
	inRepBob, inRepBobXML, err := rail.ReceiveInboundPacs008(inBobMsg, beneficiaryMap, closedMap, tBase.Add(4*time.Hour+180*time.Millisecond))
	if err != nil {
		t.Fatalf("ReceiveInboundPacs008(Bob) failed: %v", err)
	}
	assertRailInvariants(t, gl, rail, "after-inbound-bob")
	if inRepBob.GroupStatus != InstantStatusSettled || gl.Balance("usd:dda:bob") != 75_000_00 || gl.Balance("usd:fednow_reserve") != 575_000_00 {
		t.Fatalf("unexpected Bob inbound settlement: rep=%+v bob=%d reserve=%d",
			inRepBob, gl.Balance("usd:dda:bob"), gl.Balance("usd:fednow_reserve"))
	}
	if _, err := ParseISO20022Pacs002(inRepBobXML); err != nil {
		t.Fatalf("generated inbound pacs.002 XML failed ParseISO20022Pacs002: %v", err)
	}
	// Idempotent replay of inbound Bob UETR
	if _, _, err := rail.ReceiveInboundPacs008(inBobMsg, beneficiaryMap, closedMap, tBase.Add(4*time.Hour+200*time.Millisecond)); err != nil || gl.Balance("usd:dda:bob") != 75_000_00 {
		t.Fatalf("inbound UETR replay not idempotent: err=%v bob=%d", err, gl.Balance("usd:dda:bob"))
	}

	// 7b. Inbound to closed account -> RJCT AC04
	inClosedMsg := *inBobMsg
	inClosedMsg.MessageID = "IN-PACS008-CLOSED"
	inClosedMsg.Transactions = []Pacs008TxInfo{inBobMsg.Transactions[0]}
	inClosedMsg.Transactions[0].UETR = DeterministicUETR("inbound-closed-ac04")
	inClosedMsg.Transactions[0].CreditorAccountOther = "CLOSED-ACCT-00"
	repClosed, repClosedXML, err := rail.ReceiveInboundPacs008(&inClosedMsg, beneficiaryMap, closedMap, tBase.Add(5*time.Hour))
	if err != nil {
		t.Fatalf("ReceiveInboundPacs008(closed) unexpected error: %v", err)
	}
	assertRailInvariants(t, gl, rail, "after-inbound-ac04")
	if repClosed.GroupStatus != InstantStatusRejected || repClosed.Transactions[0].ReasonCode != ReasonClosedAccount {
		t.Fatalf("expected RJCT AC04, got %+v", repClosed)
	}
	if _, err := ParseISO20022Pacs002(repClosedXML); err != nil {
		t.Fatalf("ParseISO20022Pacs002(AC04) failed: %v", err)
	}

	// 7c. Inbound to unmapped account -> RJCT AC01
	inUnknownMsg := inClosedMsg
	inUnknownMsg.MessageID = "IN-PACS008-UNKNOWN"
	inUnknownMsg.Transactions = []Pacs008TxInfo{inClosedMsg.Transactions[0]}
	inUnknownMsg.Transactions[0].UETR = DeterministicUETR("inbound-unknown-ac01")
	inUnknownMsg.Transactions[0].CreditorAccountOther = "NO-SUCH-ACCT"
	repUnknown, _, err := rail.ReceiveInboundPacs008(&inUnknownMsg, beneficiaryMap, closedMap, tBase.Add(5*time.Hour))
	if err != nil {
		t.Fatalf("ReceiveInboundPacs008(unknown) unexpected error: %v", err)
	}
	assertRailInvariants(t, gl, rail, "after-inbound-ac01")
	if repUnknown.GroupStatus != InstantStatusRejected || repUnknown.Transactions[0].ReasonCode != ReasonIncorrectAccount {
		t.Fatalf("expected RJCT AC01, got %+v", repUnknown)
	}

	// 7d. Inbound Instant Loan Payoff ($20,000 principal + $200 1-month stub interest = $20,200.00)
	loanSnapBefore, _ := servicer.GetLoan("LN-INST-9001")
	quote, err := QuotePayoff(loanSnapBefore.Spec, loanSnapBefore.Schedule, 0, tBase, 0)
	if err != nil {
		t.Fatalf("QuotePayoff failed: %v", err)
	}
	inPayoffMsg := inBobMsg
	inPayoffMsg.MessageID = "IN-PACS008-PAYOFF"
	inPayoffMsg.Transactions = []Pacs008TxInfo{inBobMsg.Transactions[0]}
	inPayoffMsg.Transactions[0].UETR = DeterministicUETR("inbound-loan-payoff-9001")
	inPayoffMsg.Transactions[0].EndToEndID = "PAYOFF:LN-INST-9001"
	inPayoffMsg.Transactions[0].CreditorAccountOther = "LOAN-PAYOFF-99"
	inPayoffMsg.Transactions[0].AmountMinor = quote.GrossPayoffMinor
	inPayoffMsg.Transactions[0].RemittanceUstrd = "Full instant payoff LN-INST-9001"

	repPayoff, _, err := rail.ReceiveInboundPacs008(inPayoffMsg, beneficiaryMap, closedMap, tBase)
	if err != nil {
		t.Fatalf("ReceiveInboundPacs008(loan payoff) failed: %v", err)
	}
	assertRailInvariants(t, gl, rail, "after-inbound-loan-payoff")
	if repPayoff.GroupStatus != InstantStatusSettled {
		t.Fatalf("expected ACSC on loan payoff, got %+v", repPayoff)
	}
	loanAfter, _ := servicer.GetLoan("LN-INST-9001")
	if loanAfter.RemainingPrincipalMinor != 0 || loanAfter.AccruedUnpaidInterestMinor != 0 || gl.Balance("usd:loan_principal") != 0 {
		t.Fatalf("expected loan LN-INST-9001 paid off to 0, got loan=%+v glPrin=%d",
			loanAfter, gl.Balance("usd:loan_principal"))
	}

	snap := rail.Snapshot()
	if snap.PendingCount != 0 || snap.SettledCount != 2 || snap.RejectedCount != 4 || snap.ReturnedCount != 1 {
		t.Fatalf("unexpected final Snapshot counts: %+v", snap)
	}
	wantNetVol := int64(75_000_00) + quote.GrossPayoffMinor // Outbound $150k settled then $150k returned -> net = inbound $75k + payoff
	if snap.NetSettledVolumeMinor != wantNetVol {
		t.Fatalf("NetSettledVolumeMinor = %d, want %d", snap.NetSettledVolumeMinor, wantNetVol)
	}
}

func TestInstantPaymentRailConcurrentFinalityAndLiquiditySafety(t *testing.T) {
	gl := NewGeneralLedger()
	for _, sp := range []AccountSpec{
		{ID: "usd:op_cash", Type: AccountAsset, Currency: "USD", EnforceNonNegative: true},
		{ID: "usd:rtp_reserve", Type: AccountAsset, Currency: "USD", EnforceNonNegative: true},
		{ID: "usd:rtp_inflight", Type: AccountLiability, Currency: "USD", EnforceNonNegative: true},
		{ID: "usd:rtp_retsusp", Type: AccountLiability, Currency: "USD", EnforceNonNegative: true},
		{ID: "usd:dda:pool", Type: AccountLiability, Currency: "USD", EnforceNonNegative: true},
		{ID: "usd:equity", Type: AccountEquity, Currency: "USD"},
	} {
		if err := gl.RegisterAccount(sp); err != nil {
			t.Fatalf("RegisterAccount failed: %v", err)
		}
	}
	t0 := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	_, err := gl.CommitTransaction(Transaction{
		TxID:      "seed",
		Timestamp: t0,
		Postings: []Posting{
			{AccountID: "usd:op_cash", Type: EntryDebit, AmountCents: 2_000_000_00, Currency: "USD"},
			{AccountID: "usd:dda:pool", Type: EntryCredit, AmountCents: 1_500_000_00, Currency: "USD"},
			{AccountID: "usd:equity", Type: EntryCredit, AmountCents: 500_000_00, Currency: "USD"},
		},
	})
	if err != nil {
		t.Fatalf("seed failed: %v", err)
	}

	rail, err := NewInstantPaymentRail(gl, InstantRailConfig{
		Network:                 ClearingRTP,
		Currency:                "USD",
		InstitutionABA:          "021000021",
		PrefundedReserveAccount: "usd:rtp_reserve",
		InFlightClearingAccount: "usd:rtp_inflight",
		ReturnSuspenseAccount:   "usd:rtp_retsusp",
	})
	if err != nil {
		t.Fatalf("NewInstantPaymentRail failed: %v", err)
	}
	// Prefund exactly $200,000.00 while 32 workers attempt $10,000.00 transfers ($320,000.00 demand > $200,000.00 reserve)
	if err := rail.FundReserve("prefund-rtp", "usd:op_cash", 200_000_00, t0.Unix()); err != nil {
		t.Fatalf("FundReserve failed: %v", err)
	}

	const workers = 32
	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func(idx int) {
			defer wg.Done()
			uetr := DeterministicUETR(fmt.Sprintf("concurrent-rtp-%d", idx))
			msgID := fmt.Sprintf("MSG-CONC-%d", idx)
			e2e := fmt.Sprintf("E2E-CONC-%d", idx)
			_, _, subErr := rail.SubmitOutboundPacs008("usd:dda:pool", Pacs008TxInfo{
				EndToEndID:           e2e,
				UETR:                 uetr,
				AmountMinor:          10_000_00,
				InstructedAgent:      PacsAgent{ABARouting: "121000358"},
				DebtorName:           "Pool Sender",
				DebtorAccountOther:   "POOL-01",
				CreditorName:         "Receiver",
				CreditorAccountOther: "RECV-01",
			}, msgID, t0)
			if subErr != nil {
				return
			}
			sts := InstantStatusSettled
			rsn := ""
			if idx%3 == 0 {
				sts = InstantStatusRejected
				rsn = ReasonTimeout
			}
			_, _ = rail.SettlePacs002Status(&Pacs002StatusReport{
				MessageID:         "CB-" + msgID,
				CreationDateTime:  t0.Add(250 * time.Millisecond),
				InstructingAgent:  PacsAgent{ABARouting: "121000358"},
				InstructedAgent:   PacsAgent{ABARouting: "021000021"},
				OriginalMessageID: msgID,
				Transactions: []Pacs002TxStatus{{
					OriginalEndToEndID: e2e,
					OriginalUETR:       uetr,
					TransactionStatus:  sts,
					ReasonCode:         rsn,
					AcceptanceDateTime: t0.Add(250 * time.Millisecond),
				}},
			})
		}(w)
	}
	wg.Wait()

	snap := rail.Snapshot()
	if !snap.TrialBalanceOK || snap.InFlightHoldMinor != 0 || snap.PendingCount != 0 || snap.PrefundedReserveMinor < 0 {
		t.Fatalf("concurrent safety invariant failed: %+v", snap)
	}
}

func BenchmarkEncodeParsePacs008(b *testing.B) {
	t0 := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)
	msg := Pacs008CreditTransfer{
		MessageID:               "BENCH-PACS008-01",
		CreationDateTime:        t0,
		InterbankSettlementDate: "2026-04-15",
		ClearingSystem:          ClearingFedNow,
		Currency:                "USD",
		Transactions: []Pacs008TxInfo{{
			InstructionID:        "INSTR-BENCH-1",
			EndToEndID:           "E2E-BENCH-1",
			UETR:                 DeterministicUETR("bench-pacs008-uetr"),
			Currency:             "USD",
			AmountMinor:          125_000,
			AcceptanceDateTime:   t0,
			InstructingAgent:     PacsAgent{ABARouting: "021000021", BICFI: "CHASUS33"},
			InstructedAgent:      PacsAgent{ABARouting: "121000358", BICFI: "BOFAUS3N"},
			DebtorName:           "Benchmark Sender Corp",
			DebtorAccountOther:   "DDA-100200300",
			CreditorName:         "Benchmark Receiver LLC",
			CreditorAccountOther: "DDA-900800700",
			RemittanceUstrd:      "Instant settlement benchmark",
		}},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		raw, err := EncodeISO20022Pacs008(msg)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := ParseISO20022Pacs008(raw); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkInstantPaymentRailFinalityLifecycle(b *testing.B) {
	gl := NewGeneralLedger()
	_ = gl.RegisterAccount(AccountSpec{ID: "usd:op", Type: AccountAsset, Currency: "USD"})
	_ = gl.RegisterAccount(AccountSpec{ID: "usd:resv", Type: AccountAsset, Currency: "USD"})
	_ = gl.RegisterAccount(AccountSpec{ID: "usd:hold", Type: AccountLiability, Currency: "USD"})
	_ = gl.RegisterAccount(AccountSpec{ID: "usd:susp", Type: AccountLiability, Currency: "USD"})
	_ = gl.RegisterAccount(AccountSpec{ID: "usd:cust", Type: AccountLiability, Currency: "USD"})
	_ = gl.RegisterAccount(AccountSpec{ID: "usd:eq", Type: AccountEquity, Currency: "USD"})

	t0 := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)
	seedAmt := int64(b.N+10) * 10_000
	_, _ = gl.CommitTransaction(Transaction{
		TxID:      "bench-seed",
		Timestamp: t0,
		Postings: []Posting{
			{AccountID: "usd:op", Type: EntryDebit, AmountCents: seedAmt * 2, Currency: "USD"},
			{AccountID: "usd:cust", Type: EntryCredit, AmountCents: seedAmt, Currency: "USD"},
			{AccountID: "usd:eq", Type: EntryCredit, AmountCents: seedAmt, Currency: "USD"},
		},
	})
	rail, err := NewInstantPaymentRail(gl, InstantRailConfig{
		Network:                 ClearingFedNow,
		Currency:                "USD",
		InstitutionABA:          "021000021",
		PrefundedReserveAccount: "usd:resv",
		InFlightClearingAccount: "usd:hold",
		ReturnSuspenseAccount:   "usd:susp",
	})
	if err != nil {
		b.Fatal(err)
	}
	if err := rail.FundReserve("bench-prefund", "usd:op", seedAmt, t0.Unix()); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		uetr := DeterministicUETR(fmt.Sprintf("bench-rail-%d", i))
		msgID := fmt.Sprintf("BM-%d", i)
		e2e := fmt.Sprintf("BE2E-%d", i)
		_, _, err := rail.SubmitOutboundPacs008("usd:cust", Pacs008TxInfo{
			EndToEndID:           e2e,
			UETR:                 uetr,
			AmountMinor:          10_000,
			InstructedAgent:      PacsAgent{ABARouting: "121000358"},
			DebtorName:           "Sender",
			DebtorAccountOther:   "S-1",
			CreditorName:         "Receiver",
			CreditorAccountOther: "R-1",
		}, msgID, t0)
		if err != nil {
			b.Fatal(err)
		}
		_, err = rail.SettlePacs002Status(&Pacs002StatusReport{
			MessageID:         "CB-" + msgID,
			CreationDateTime:  t0.Add(150 * time.Millisecond),
			InstructingAgent:  PacsAgent{ABARouting: "121000358"},
			InstructedAgent:   PacsAgent{ABARouting: "021000021"},
			OriginalMessageID: msgID,
			Transactions: []Pacs002TxStatus{{
				OriginalEndToEndID: e2e,
				OriginalUETR:       uetr,
				TransactionStatus:  InstantStatusSettled,
				AcceptanceDateTime: t0.Add(150 * time.Millisecond),
			}},
		})
		if err != nil {
			b.Fatal(err)
		}
	}
}
