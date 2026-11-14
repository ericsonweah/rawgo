package standalone

import (
	"fmt"
	"time"

	"github.com/ericsonweah/rawgo/primitives/ledger"
)

// InstantClearingShowcaseSummary captures the deterministic ISO 20022 FedNow ("FDW")
// real-time clearing workflow (pacs.008.001.08 -> pacs.002.001.10 ACSC finality + RJCT
// zero-leak hold release + inbound receipt + pacs.004.001.09 post-settlement return)
// served identically by standalone.Desk and CreditDeskMVCApp.
type InstantClearingShowcaseSummary struct {
	OutboundSettledUETR  string                        `json:"outbound_settled_uetr"`
	OutboundRejectedUETR string                        `json:"outbound_rejected_uetr"`
	InboundSettledUETR   string                        `json:"inbound_settled_uetr"`
	OutboundPacs008XML   string                        `json:"outbound_pacs008_xml"`
	FinalityPacs002XML   string                        `json:"finality_pacs002_xml"`
	ReturnPacs004XML     string                        `json:"return_pacs004_xml"`
	FinalitySummary      *ledger.InstantTransferSummary `json:"finality_summary"`
	RejectionSummary     *ledger.InstantTransferSummary `json:"rejection_summary"`
	InboundReport        *ledger.Pacs002StatusReport    `json:"inbound_report"`
	ReturnSummary        *ledger.InstantReturnSummary   `json:"return_summary"`
	RailSnapshot         ledger.InstantRailSnapshot     `json:"rail_snapshot"`
	TrialBalance         *ledger.TrialBalanceReport     `json:"trial_balance"`
}

// RunInstantClearingSuite executes a deterministic end-to-end FedNow instant-payment lifecycle
// using ONLY RawGo's standalone primitives/ledger package.
func RunInstantClearingSuite() (*InstantClearingShowcaseSummary, error) {
	gl := ledger.NewGeneralLedger()

	coa := []ledger.AccountSpec{
		{ID: "asset:operating_cash", Name: "Treasury Operating Cash", Type: ledger.AccountAsset, Currency: "USD"},
		{ID: "asset:fednow_reserve", Name: "FedNow Master Prefunded Reserve", Type: ledger.AccountAsset, Currency: "USD", EnforceNonNegative: true},
		{ID: "liab:fednow_inflight", Name: "FedNow Outbound In-Flight Hold", Type: ledger.AccountLiability, Currency: "USD", EnforceNonNegative: true},
		{ID: "liab:fednow_return_suspense", Name: "FedNow Return Suspense", Type: ledger.AccountLiability, Currency: "USD", EnforceNonNegative: true},
		{ID: "liab:customer_dda_alpha", Name: "Corporate DDA — Meridian Alpha", Type: ledger.AccountLiability, Currency: "USD", EnforceNonNegative: true},
		{ID: "liab:customer_dda_beta", Name: "Corporate DDA — Sovereign Beta", Type: ledger.AccountLiability, Currency: "USD", EnforceNonNegative: true},
		{ID: "equity:capital", Name: "Instant Clearing Treasury Equity", Type: ledger.AccountEquity, Currency: "USD"},
	}
	for _, spec := range coa {
		if err := gl.RegisterAccount(spec); err != nil {
			return nil, fmt.Errorf("register account %s: %w", spec.ID, err)
		}
	}

	baseTime := time.Date(2026, time.November, 14, 12, 0, 0, 0, time.UTC)

	// Capitalize operating cash ($3,000,000.00) and fund corporate DDAs ($500,000.00 + $200,000.00).
	if _, err := gl.CommitTransaction(ledger.Transaction{
		TxID:           "tx_inst_cap_001",
		IdempotencyKey: "idem_inst_cap_001",
		Description:    "Capitalize instant treasury & customer DDAs",
		Timestamp:      baseTime,
		Postings: []ledger.Posting{
			{AccountID: "asset:operating_cash", Type: ledger.EntryDebit, AmountCents: 370_000_000, Currency: "USD"},
			{AccountID: "equity:capital", Type: ledger.EntryCredit, AmountCents: 300_000_000, Currency: "USD"},
			{AccountID: "liab:customer_dda_alpha", Type: ledger.EntryCredit, AmountCents: 50_000_000, Currency: "USD"},
			{AccountID: "liab:customer_dda_beta", Type: ledger.EntryCredit, AmountCents: 20_000_000, Currency: "USD"},
		},
	}); err != nil {
		return nil, fmt.Errorf("capitalize instant ledger: %w", err)
	}

	rail, err := ledger.NewInstantPaymentRail(gl, ledger.InstantRailConfig{
		Network:                 ledger.ClearingFedNow,
		Currency:                "USD",
		InstitutionABA:          "021000021",
		InstitutionBIC:          "CHASUS33XXX",
		PrefundedReserveAccount: "asset:fednow_reserve",
		InFlightClearingAccount: "liab:fednow_inflight",
		ReturnSuspenseAccount:   "liab:fednow_return_suspense",
	})
	if err != nil {
		return nil, fmt.Errorf("NewInstantPaymentRail: %w", err)
	}

	// 1. Prefund FedNow reserve with $2,000,000.00 (200,000,000 cents).
	if err := rail.FundReserve("tx_inst_prefund_001", "asset:operating_cash", 200_000_000, baseTime.Unix()); err != nil {
		return nil, fmt.Errorf("FundReserve: %w", err)
	}

	// 2. Outbound #1 ($125,000.00) -> pacs.008.001.08 -> sub-second pacs.002.001.10 ACSC finality!
	uetrOutSettled := ledger.DeterministicUETR("rawgo-credit-desk-fednow-outbound-001")
	outTx1 := ledger.Pacs008TxInfo{
		InstructionID:        "INSTR-FDW-2026-001",
		EndToEndID:           "E2E-FDW-MERIDIAN-001",
		UETR:                 uetrOutSettled,
		Currency:             "USD",
		AmountMinor:          12_500_000, // $125,000.00
		AcceptanceDateTime:   baseTime.Add(50 * time.Millisecond),
		InstructingAgent:     ledger.PacsAgent{ABARouting: "021000021", BICFI: "CHASUS33XXX"},
		InstructedAgent:      ledger.PacsAgent{ABARouting: "026009593", BICFI: "BOFAUS3NXXX"},
		DebtorName:           "Meridian Alpha Holdings LLC",
		DebtorAccountOther:   "DDA-ALPHA-001",
		CreditorName:         "Apex Counterparty Escrow LP",
		CreditorAccountOther: "ESCROW-998877",
		RemittanceUstrd:      "Senior Tranche Instant Drawdown",
	}
	_, outXML1, err := rail.SubmitOutboundPacs008("liab:customer_dda_alpha", outTx1, "MSG-PACS008-OUT-001", baseTime.Add(50*time.Millisecond))
	if err != nil {
		return nil, fmt.Errorf("SubmitOutboundPacs008 #1: %w", err)
	}

	acscRep := ledger.Pacs002StatusReport{
		MessageID:         "MSG-PACS002-ACSC-001",
		CreationDateTime:  baseTime.Add(390 * time.Millisecond),
		InstructingAgent:  ledger.PacsAgent{ABARouting: "026009593", BICFI: "BOFAUS3NXXX"},
		InstructedAgent:   ledger.PacsAgent{ABARouting: "021000021", BICFI: "CHASUS33XXX"},
		OriginalMessageID: "MSG-PACS008-OUT-001",
		GroupStatus:       ledger.InstantStatusSettled,
		Transactions: []ledger.Pacs002TxStatus{
			{
				StatusID:           "STS-FDW-001",
				OriginalEndToEndID: outTx1.EndToEndID,
				OriginalUETR:       uetrOutSettled,
				TransactionStatus:  ledger.InstantStatusSettled,
				AcceptanceDateTime: baseTime.Add(380 * time.Millisecond),
			},
		},
	}
	acscXML, err := ledger.EncodeISO20022Pacs002(acscRep)
	if err != nil {
		return nil, fmt.Errorf("EncodeISO20022Pacs002 ACSC: %w", err)
	}
	finSum, err := rail.SettlePacs002XML(acscXML)
	if err != nil {
		return nil, fmt.Errorf("SettlePacs002XML ACSC: %w", err)
	}

	// 3. Outbound #2 ($45,000.00) -> pacs.002 RJCT (AC04 Closed Account) -> atomic zero-leak hold release!
	uetrOutRejected := ledger.DeterministicUETR("rawgo-credit-desk-fednow-outbound-002")
	outTx2 := ledger.Pacs008TxInfo{
		InstructionID:        "INSTR-FDW-2026-002",
		EndToEndID:           "E2E-FDW-MERIDIAN-002",
		UETR:                 uetrOutRejected,
		Currency:             "USD",
		AmountMinor:          4_500_000, // $45,000.00
		AcceptanceDateTime:   baseTime.Add(1 * time.Second),
		InstructingAgent:     ledger.PacsAgent{ABARouting: "021000021", BICFI: "CHASUS33XXX"},
		InstructedAgent:      ledger.PacsAgent{ABARouting: "026009593", BICFI: "BOFAUS3NXXX"},
		DebtorName:           "Meridian Alpha Holdings LLC",
		DebtorAccountOther:   "DDA-ALPHA-001",
		CreditorName:         "Closed Beneficiary Account",
		CreditorAccountOther: "CLOSED-000404",
	}
	if _, _, err := rail.SubmitOutboundPacs008("liab:customer_dda_alpha", outTx2, "MSG-PACS008-OUT-002", baseTime.Add(1*time.Second)); err != nil {
		return nil, fmt.Errorf("SubmitOutboundPacs008 #2: %w", err)
	}
	rjctSum, err := rail.SettlePacs002Status(&ledger.Pacs002StatusReport{
		MessageID:         "MSG-PACS002-RJCT-002",
		CreationDateTime:  baseTime.Add(1250 * time.Millisecond),
		InstructingAgent:  ledger.PacsAgent{ABARouting: "026009593", BICFI: "BOFAUS3NXXX"},
		InstructedAgent:   ledger.PacsAgent{ABARouting: "021000021", BICFI: "CHASUS33XXX"},
		OriginalMessageID: "MSG-PACS008-OUT-002",
		GroupStatus:       ledger.InstantStatusRejected,
		Transactions: []ledger.Pacs002TxStatus{
			{
				StatusID:           "STS-FDW-002",
				OriginalEndToEndID: outTx2.EndToEndID,
				OriginalUETR:       uetrOutRejected,
				TransactionStatus:  ledger.InstantStatusRejected,
				ReasonCode:         ledger.ReasonClosedAccount,
				AdditionalInfo:     "Creditor account closed",
			},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("SettlePacs002Status RJCT: %w", err)
	}

	// 4. Inbound pacs.008 ($80,000.00) credited to Sovereign Beta DDA -> emits pacs.002 ACSC!
	uetrInbound := ledger.DeterministicUETR("rawgo-credit-desk-fednow-inbound-003")
	inMsg := &ledger.Pacs008CreditTransfer{
		MessageID:               "MSG-PACS008-IN-003",
		CreationDateTime:        baseTime.Add(2 * time.Second),
		Currency:                "USD",
		InterbankSettlementDate: "2026-11-14",
		ClearingSystem:          ledger.ClearingFedNow,
		Transactions: []ledger.Pacs008TxInfo{
			{
				InstructionID:        "INSTR-FDW-IN-003",
				EndToEndID:           "E2E-FDW-INBOUND-003",
				UETR:                 uetrInbound,
				Currency:             "USD",
				AmountMinor:          8_000_000, // $80,000.00
				InstructingAgent:     ledger.PacsAgent{ABARouting: "121000248", BICFI: "WFBIUS6SXXX"},
				InstructedAgent:      ledger.PacsAgent{ABARouting: "021000021", BICFI: "CHASUS33XXX"},
				DebtorName:           "Pacific Institutional Fund",
				DebtorAccountOther:   "EXT-PAC-700",
				CreditorName:         "Sovereign Beta Corp",
				CreditorAccountOther: "DDA-BETA-002",
			},
		},
	}
	inRep, _, err := rail.ReceiveInboundPacs008(
		inMsg,
		map[string]string{"DDA-BETA-002": "liab:customer_dda_beta"},
		nil,
		baseTime.Add(2100*time.Millisecond),
	)
	if err != nil {
		return nil, fmt.Errorf("ReceiveInboundPacs008: %w", err)
	}

	// 5. Post-settlement pacs.004.001.09 partial return ($25,000.00 MD06) on Outbound #1!
	retMsg := ledger.Pacs004PaymentReturn{
		MessageID:               "MSG-PACS004-RET-001",
		CreationDateTime:        baseTime.Add(10 * time.Second),
		Currency:                "USD",
		InterbankSettlementDate: "2026-11-14",
		ClearingSystem:          ledger.ClearingFedNow,
		Transactions: []ledger.Pacs004ReturnTx{
			{
				ReturnID:                  "RTR-FDW-2026-001",
				OriginalMessageID:         "MSG-PACS008-OUT-001",
				OriginalEndToEndID:        outTx1.EndToEndID,
				OriginalUETR:              uetrOutSettled,
				Currency:                  "USD",
				OriginalInterbankAmtMinor: 12_500_000,
				ReturnedInterbankAmtMinor: 2_500_000, // $25,000.00 partial return
				ReturnReasonCode:          ledger.ReasonCustomerReturnRequest,
				InstructingAgent:          ledger.PacsAgent{ABARouting: "026009593", BICFI: "BOFAUS3NXXX"},
				InstructedAgent:           ledger.PacsAgent{ABARouting: "021000021", BICFI: "CHASUS33XXX"},
			},
		},
	}
	retXML, err := ledger.EncodeISO20022Pacs004(retMsg)
	if err != nil {
		return nil, fmt.Errorf("EncodeISO20022Pacs004: %w", err)
	}
	parsedRet, err := ledger.ParseISO20022Pacs004(retXML)
	if err != nil {
		return nil, fmt.Errorf("ParseISO20022Pacs004: %w", err)
	}
	retSum, err := rail.ProcessPacs004Return(parsedRet)
	if err != nil {
		return nil, fmt.Errorf("ProcessPacs004Return: %w", err)
	}

	tb, err := gl.TrialBalance("USD")
	if err != nil {
		return nil, fmt.Errorf("TrialBalance: %w", err)
	}

	return &InstantClearingShowcaseSummary{
		OutboundSettledUETR:  uetrOutSettled,
		OutboundRejectedUETR: uetrOutRejected,
		InboundSettledUETR:   uetrInbound,
		OutboundPacs008XML:   string(outXML1),
		FinalityPacs002XML:   string(acscXML),
		ReturnPacs004XML:     string(retXML),
		FinalitySummary:      finSum,
		RejectionSummary:     rjctSum,
		InboundReport:        inRep,
		ReturnSummary:        retSum,
		RailSnapshot:         rail.Snapshot(),
		TrialBalance:         tb,
	}, nil
}
