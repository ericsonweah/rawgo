package ledger

import (
	"bytes"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestCamt053AndCamt054MultiCurrencyCodecs(t *testing.T) {
	creDt := time.Date(2026, 11, 14, 18, 0, 0, 0, time.UTC)
	valDay := time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC)

	uetr1 := DeterministicUETR("camt-codec-usd-1")
	uetr2 := DeterministicUETR("camt-codec-usd-2")
	uetrJpy := DeterministicUETR("camt-codec-jpy-1")
	uetrKwd := DeterministicUETR("camt-codec-kwd-1")

	// 1. Multi-statement camt.053.001.08 covering USD (2 dec, Nostro Othr/Id + Svcr BIC),
	//    JPY (0 dec, negative DBIT OPBD -> CRDT CLBD), and KWD (3 dec, IBAN).
	msg := &Camt053Message{
		MessageID:        "MSG-CAMT053-20261114-01",
		CreationDateTime: creDt,
		Statements: []Camt053Statement{
			{
				StatementID:         "STMT-USD-001",
				AccountOtherID:      "NOSTRO-USD-JPM-001",
				ServicerBIC:         "CHASUS33XXX",
				Currency:            "USD",
				CreationDateTime:    creDt,
				OpeningBalanceMinor: 1_000_000_00, // $1,000,000.00 CRDT
				ClosingBalanceMinor: 1_249_955_00, // $1,249,955.00 CRDT (+250,000.00 - 45.00 booked; PDNG ignored)
				OpeningBalanceDate:  valDay,
				ClosingBalanceDate:  creDt,
				Entries: []Camt053Entry{
					{
						EntryRef:         "NTRY-USD-1",
						Currency:         "USD",
						AmountMinor:      250_000_00,
						CreditDebitInd:   "CRDT",
						Status:           "BOOK",
						BookingDate:      creDt,
						ValueDate:        valDay,
						AcctSvcrRef:      "SVCR-USD-1001",
						InstructionID:    "INSTR-USD-1",
						EndToEndID:       "E2E-USD-1",
						TxID:             "TX-USD-1",
						UETR:             uetr1,
						DebtorAgentBIC:   "DEUTDEFFXXX",
						CreditorAgentBIC: "CHASUS33XXX",
						UnstructuredInfo: "FX PvP USD inbound settlement",
					},
					{
						EntryRef:         "NTRY-USD-2",
						Currency:         "USD",
						AmountMinor:      45_00,
						CreditDebitInd:   "DBIT",
						Status:           "BOOK",
						BookingDate:      creDt,
						ValueDate:        valDay,
						AcctSvcrRef:      "SVCR-USD-FEE",
						UnstructuredInfo: "CORRESPONDENT WIRE FEE",
					},
					{
						EntryRef:         "NTRY-USD-PDNG",
						Currency:         "USD",
						AmountMinor:      80_000_00,
						CreditDebitInd:   "CRDT",
						Status:           "PDNG",
						BookingDate:      creDt,
						ValueDate:        valDay,
						EndToEndID:       "E2E-USD-PDNG",
						UETR:             uetr2,
						UnstructuredInfo: "Pending intraday wire",
					},
				},
			},
			{
				StatementID:         "STMT-JPY-001",
				AccountOtherID:      "NOSTRO-JPY-MUFG-88",
				ServicerBIC:         "BOTKJPJTXXX",
				Currency:            "JPY",
				CreationDateTime:    creDt,
				OpeningBalanceMinor: -50_000_000, // -¥50,000,000 DBIT intraday overdraft
				ClosingBalanceMinor: 104_325_000, // +¥104,325,000 CRDT (-50,000,000 + 154,325,000)
				OpeningBalanceDate:  valDay,
				ClosingBalanceDate:  creDt,
				Entries: []Camt053Entry{
					{
						EntryRef:         "NTRY-JPY-1",
						Currency:         "JPY",
						AmountMinor:      154_325_000,
						CreditDebitInd:   "CRDT",
						Status:           "BOOK",
						BookingDate:      creDt,
						ValueDate:        valDay,
						EndToEndID:       "E2E-JPY-1",
						TxID:             "TX-JPY-1",
						UETR:             uetrJpy,
						DebtorAgentBIC:   "CHASUS33",
						CreditorAgentBIC: "BOTKJPJT",
						UnstructuredInfo: "JPY PvP inbound leg",
					},
				},
			},
			{
				StatementID:         "STMT-KWD-001",
				AccountIBAN:         "DE89370400440532013000",
				ServicerBIC:         "DEUTDEFF",
				Currency:            "KWD",
				CreationDateTime:    creDt,
				OpeningBalanceMinor: 500_000_000, // 500,000.000 KWD
				ClosingBalanceMinor: 807_455_000, // 807,455.000 KWD (+307,455.000 KWD)
				OpeningBalanceDate:  valDay,
				ClosingBalanceDate:  creDt,
				Entries: []Camt053Entry{
					{
						EntryRef:       "NTRY-KWD-1",
						Currency:       "KWD",
						AmountMinor:    307_455_000, // 307,455.000 KWD (exact 3 decimals)
						CreditDebitInd: "CRDT",
						Status:         "BOOK",
						BookingDate:    valDay,
						ValueDate:      valDay,
						EndToEndID:     "E2E-KWD-1",
						TxID:           "TX-KWD-1",
						UETR:           uetrKwd,
					},
				},
			},
		},
	}

	camt053XML, err := EncodeISO20022Camt053(msg)
	if err != nil {
		t.Fatalf("EncodeISO20022Camt053 failed: %v", err)
	}
	if !bytes.Contains(camt053XML, []byte(ISO20022Camt053Namespace)) {
		t.Fatalf("missing camt.053 namespace in output XML")
	}
	if !bytes.Contains(camt053XML, []byte(">154325000<")) {
		t.Fatalf("expected 0-decimal JPY formatting >154325000< in XML:\n%s", camt053XML)
	}
	if !bytes.Contains(camt053XML, []byte(">307455.000<")) {
		t.Fatalf("expected 3-decimal KWD formatting >307455.000< in XML:\n%s", camt053XML)
	}

	parsedMsg, err := ParseISO20022Camt053Message(camt053XML)
	if err != nil {
		t.Fatalf("ParseISO20022Camt053Message failed: %v", err)
	}
	if parsedMsg.MessageID != msg.MessageID || len(parsedMsg.Statements) != 3 {
		t.Fatalf("unexpected parsed Camt053Message header/count: %+v", parsedMsg)
	}
	sUSD := parsedMsg.Statements[0]
	if sUSD.AccountOtherID != "NOSTRO-USD-JPM-001" ||
		sUSD.ServicerBIC != "CHASUS33XXX" ||
		sUSD.OpeningBalanceMinor != 1_000_000_00 ||
		sUSD.ClosingBalanceMinor != 1_249_955_00 ||
		sUSD.NetEntriesMinor != 249_955_00 ||
		len(sUSD.Entries) != 3 ||
		sUSD.Entries[0].UETR != uetr1 ||
		sUSD.Entries[0].TxID != "TX-USD-1" ||
		sUSD.Entries[0].InstructionID != "INSTR-USD-1" ||
		sUSD.Entries[0].DebtorAgentBIC != "DEUTDEFFXXX" ||
		sUSD.Entries[0].CreditorAgentBIC != "CHASUS33XXX" {
		t.Fatalf("USD camt.053 round-trip mismatch: %+v", sUSD)
	}
	sJPY := parsedMsg.Statements[1]
	if sJPY.OpeningBalanceMinor != -50_000_000 || sJPY.ClosingBalanceMinor != 104_325_000 || sJPY.Entries[0].UETR != uetrJpy {
		t.Fatalf("JPY camt.053 round-trip mismatch: %+v", sJPY)
	}
	sKWD := parsedMsg.Statements[2]
	if sKWD.AccountIBAN != "DE89370400440532013000" || sKWD.ClosingBalanceMinor != 807_455_000 || sKWD.Entries[0].AmountMinor != 307_455_000 {
		t.Fatalf("KWD camt.053 round-trip mismatch: %+v", sKWD)
	}

	// Verify legacy ParseISO20022Camt053 also parses Nostro Othr/Id, ServicerBIC, TxID, and UETR seamlessly
	legacyStmt, err := ParseISO20022Camt053(camt053XML)
	if err != nil {
		t.Fatalf("backward-compatible ParseISO20022Camt053 failed on Nostro statement: %v", err)
	}
	if legacyStmt.AccountOtherID != "NOSTRO-USD-JPM-001" ||
		legacyStmt.ServicerBIC != "CHASUS33XXX" ||
		legacyStmt.Entries[0].UETR != uetr1 ||
		legacyStmt.Entries[0].TxID != "TX-USD-1" {
		t.Fatalf("ParseISO20022Camt053 failed to surface new Nostro fields: %+v", legacyStmt)
	}

	// camt.053 validation rejections: conservation break, wrong scale, invalid UETR, invalid BICFI
	badConservation := *msg
	badConservation.Statements = append([]Camt053Statement(nil), msg.Statements[:1]...)
	badConservation.Statements[0].ClosingBalanceMinor += 1 // 1 cent drift
	if _, err := EncodeISO20022Camt053(&badConservation); !errors.Is(err, ErrInvalidISO20022) {
		t.Fatalf("expected ErrInvalidISO20022 on camt.053 closing balance drift, got %v", err)
	}
	tamperedCLBD := bytes.Replace(camt053XML, []byte(">1249955.00<"), []byte(">1249955.01<"), 1)
	if _, err := ParseISO20022Camt053Message(tamperedCLBD); !errors.Is(err, ErrInvalidISO20022) {
		t.Fatalf("expected ErrInvalidISO20022 on tampered camt.053 CLBD XML, got %v", err)
	}
	tamperedJPYDecimals := bytes.Replace(camt053XML, []byte(">154325000<"), []byte(">154325000.00<"), 1)
	if _, err := ParseISO20022Camt053Message(tamperedJPYDecimals); !errors.Is(err, ErrInvalidISO20022) {
		t.Fatalf("expected ErrInvalidISO20022 on JPY fractional digits in camt.053, got %v", err)
	}
	tamperedUETR := bytes.Replace(camt053XML, []byte(uetr1), []byte("not-a-valid-uetr-v4"), 1)
	if _, err := ParseISO20022Camt053Message(tamperedUETR); !errors.Is(err, ErrInvalidISO20022) {
		t.Fatalf("expected ErrInvalidISO20022 on invalid UETR in camt.053, got %v", err)
	}
	tamperedBIC := bytes.Replace(camt053XML, []byte("CHASUS33XXX"), []byte("BADBIC!"), 1)
	if _, err := ParseISO20022Camt053Message(tamperedBIC); !errors.Is(err, ErrInvalidISO20022) {
		t.Fatalf("expected ErrInvalidISO20022 on invalid Svcr BICFI in camt.053, got %v", err)
	}

	// 2. camt.054.001.08 round-trips across USD (2 dec), JPY (0 dec), and KWD (3 dec)
	camt054Cases := []*Camt054Notification{
		{
			MessageID:        "MSG-054-USD-01",
			CreationDateTime: creDt,
			NotificationID:   "NTF-USD-01",
			AccountOtherID:   "NOSTRO-USD-JPM-001",
			Currency:         "USD",
			ServicerBIC:      "CHASUS33XXX",
			Entries: []Camt054Entry{
				{
					EntryRef:         "N54-USD-1",
					Currency:         "USD",
					AmountMinor:      500_000_25,
					CreditDebitInd:   "CRDT",
					Status:           "BOOK",
					BookingDate:      creDt,
					ValueDate:        valDay,
					AcctSvcrRef:      "SVCR-54-1",
					InstructionID:    "INSTR-54-1",
					EndToEndID:       "E2E-54-1",
					TxID:             "TX-54-1",
					UETR:             uetr1,
					DebtorAgentBIC:   "DEUTDEFFXXX",
					CreditorAgentBIC: "CHASUS33XXX",
					RemittanceUstrd:  "Intraday Fedwire credit",
				},
				{
					EntryRef:        "N54-USD-2",
					Currency:        "USD",
					AmountMinor:     125_000_00,
					CreditDebitInd:  "DBIT",
					Status:          "PDNG",
					BookingDate:     creDt,
					ValueDate:       creDt,
					EndToEndID:      "E2E-54-2",
					UETR:            uetr2,
					RemittanceUstrd: "Queued CHIPS outflow",
				},
			},
		},
		{
			MessageID:        "MSG-054-JPY-01",
			CreationDateTime: creDt,
			NotificationID:   "NTF-JPY-01",
			AccountOtherID:   "NOSTRO-JPY-MUFG-88",
			Currency:         "JPY",
			ServicerBIC:      "BOTKJPJT",
			Entries: []Camt054Entry{
				{
					EntryRef:        "N54-JPY-1",
					Currency:        "JPY",
					AmountMinor:     77_162_500,
					CreditDebitInd:  "CRDT",
					Status:          "BOOK",
					BookingDate:     valDay,
					ValueDate:       valDay,
					EndToEndID:      "E2E-JPY-54",
					TxID:            "TX-JPY-54",
					UETR:            uetrJpy,
					DebtorAgentBIC:  "CHASUS33",
					CreditorAgentBIC: "BOTKJPJT",
					RemittanceUstrd: "BOJ-NET RTGS credit",
				},
			},
		},
		{
			MessageID:        "MSG-054-KWD-01",
			CreationDateTime: creDt,
			NotificationID:   "NTF-KWD-01",
			AccountIBAN:      "GB29NWBK60161331926819",
			Currency:         "KWD",
			ServicerBIC:      "NWBKGB2L",
			Entries: []Camt054Entry{
				{
					EntryRef:        "N54-KWD-1",
					Currency:        "KWD",
					AmountMinor:     15_250_750, // 15,250.750 KWD
					CreditDebitInd:  "DBIT",
					Status:          "BOOK",
					BookingDate:     creDt,
					ValueDate:       valDay,
					EndToEndID:      "E2E-KWD-54",
					UETR:            uetrKwd,
					RemittanceUstrd: "KASSIP RTGS debit",
				},
			},
		},
	}

	for _, tc := range camt054Cases {
		rawXML, err := EncodeISO20022Camt054(tc)
		if err != nil {
			t.Fatalf("EncodeISO20022Camt054(%s) failed: %v", tc.Currency, err)
		}
		if !bytes.Contains(rawXML, []byte(ISO20022Camt054Namespace)) {
			t.Fatalf("camt.054(%s) missing namespace", tc.Currency)
		}
		got, err := ParseISO20022Camt054(rawXML)
		if err != nil {
			t.Fatalf("ParseISO20022Camt054(%s) failed: %v", tc.Currency, err)
		}
		if got.MessageID != tc.MessageID ||
			got.NotificationID != tc.NotificationID ||
			got.Currency != tc.Currency ||
			got.AccountIBAN != tc.AccountIBAN ||
			got.AccountOtherID != tc.AccountOtherID ||
			got.ServicerBIC != tc.ServicerBIC ||
			len(got.Entries) != len(tc.Entries) {
			t.Fatalf("camt.054(%s) header mismatch: got %+v, want %+v", tc.Currency, got, tc)
		}
		for i := range tc.Entries {
			wantSigned := tc.Entries[i].AmountMinor
			if tc.Entries[i].CreditDebitInd == "DBIT" {
				wantSigned = -wantSigned
			}
			ge := got.Entries[i]
			if ge.EntryRef != tc.Entries[i].EntryRef ||
				ge.AmountMinor != tc.Entries[i].AmountMinor ||
				ge.SignedAmountMinor != wantSigned ||
				ge.Status != tc.Entries[i].Status ||
				ge.UETR != tc.Entries[i].UETR ||
				ge.EndToEndID != tc.Entries[i].EndToEndID ||
				ge.TxID != tc.Entries[i].TxID ||
				ge.DebtorAgentBIC != tc.Entries[i].DebtorAgentBIC ||
				ge.CreditorAgentBIC != tc.Entries[i].CreditorAgentBIC ||
				ge.RemittanceUstrd != tc.Entries[i].RemittanceUstrd {
				t.Fatalf("camt.054(%s) entry[%d] mismatch: got %+v", tc.Currency, i, ge)
			}
		}

		if tc.Currency == "KWD" {
			// Verify KWD rejects 2-decimal formatting in camt.054 XML
			badScale := bytes.Replace(rawXML, []byte(">15250.750<"), []byte(">15250.75<"), 1)
			if _, err := ParseISO20022Camt054(badScale); !errors.Is(err, ErrInvalidISO20022) {
				t.Fatalf("expected ErrInvalidISO20022 on KWD 2-decimal camt.054 XML, got %v", err)
			}
		}
	}

	// Invalid camt.054 inputs
	badUETRNtf := *camt054Cases[0]
	badUETRNtf.Entries = []Camt054Entry{{
		EntryRef:       "BAD-1",
		Currency:       "USD",
		AmountMinor:    100_00,
		CreditDebitInd: "CRDT",
		Status:         "BOOK",
		UETR:           "00000000-0000-1000-8000-000000000000", // UUIDv1, not v4!
	}}
	if _, err := EncodeISO20022Camt054(&badUETRNtf); !errors.Is(err, ErrInvalidISO20022) {
		t.Fatalf("expected ErrInvalidISO20022 on UUIDv1 UETR in camt.054, got %v", err)
	}
}

func TestFXTreasuryNostroStatementReconciliationUSDJPYAndEURUSD(t *testing.T) {
	t0 := time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC)

	desk, err := NewFXTreasuryDesk(FXTreasuryConfig{
		DeskID:              "GLOBAL-NOSTRO-RECON",
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR", "JPY"},
		InstitutionBIC:      "CHASUS33",
		InstitutionName:     "JPMorgan Chase Bank NA",
	})
	if err != nil {
		t.Fatalf("NewFXTreasuryDesk failed: %v", err)
	}

	// Opening Nostro balances funded prior to period activity:
	//   USD: $10,000,000.00 (1_000_000_000 cents)
	//   EUR:  €5,000,000.00 (  500_000_000 cents)
	//   JPY: ¥500,000,000   (  500_000_000 yen)
	if err := desk.FundNostro("USD", 10_000_000_00, "OPEN-FUND-USD", t0); err != nil {
		t.Fatalf("FundNostro USD failed: %v", err)
	}
	if err := desk.FundNostro("EUR", 5_000_000_00, "OPEN-FUND-EUR", t0); err != nil {
		t.Fatalf("FundNostro EUR failed: %v", err)
	}
	if err := desk.FundNostro("JPY", 500_000_000, "OPEN-FUND-JPY", t0); err != nil {
		t.Fatalf("FundNostro JPY failed: %v", err)
	}

	// Create quotes for USD/JPY (150.00000000) and EUR/USD (1.08540000)
	for _, q := range []FXQuote{
		{
			QuoteID:       "Q-USDJPY-ABORT",
			BaseCurrency:  "USD",
			QuoteCurrency: "JPY",
			BidScaled:     15_000_000_000, // 150.00 JPY/USD
			AskScaled:     15_002_000_000,
			IssuedAt:      t0,
			ExpiresAt:     t0.Add(2 * time.Hour),
		},
		{
			QuoteID:       "Q-USDJPY-MATCH",
			BaseCurrency:  "USD",
			QuoteCurrency: "JPY",
			BidScaled:     15_000_000_000, // 150.00 JPY/USD
			AskScaled:     15_002_000_000,
			IssuedAt:      t0,
			ExpiresAt:     t0.Add(2 * time.Hour),
		},
		{
			QuoteID:       "Q-USDJPY-TRANSIT",
			BaseCurrency:  "USD",
			QuoteCurrency: "JPY",
			BidScaled:     15_000_000_000,
			AskScaled:     15_002_000_000,
			IssuedAt:      t0,
			ExpiresAt:     t0.Add(8 * time.Hour),
		},
		{
			QuoteID:       "Q-EURUSD-BREAK",
			BaseCurrency:  "EUR",
			QuoteCurrency: "USD",
			BidScaled:     108_540_000, // 1.08540000 USD/EUR
			AskScaled:     108_560_000,
			IssuedAt:      t0,
			ExpiresAt:     t0.Add(4 * time.Hour),
		},
	} {
		if _, err := desk.CreateQuote(q); err != nil {
			t.Fatalf("CreateQuote(%s) failed: %v", q.QuoteID, err)
		}
	}

	// 0. Execute an ABORTED PvP (AC04) on USD/JPY to prove internal hold+release pairs cause zero statement breaks
	uetrAborted := DeterministicUETR("recon-pvp-aborted")
	abortRes, err := desk.ExecutePvPSettlement(PvPSettlementRequest{
		SettlementID:           "PVP-ABORT-01",
		UETR:                   uetrAborted,
		QuoteID:                "Q-USDJPY-ABORT",
		SellCurrency:           "USD",
		SellAmountMinor:        1_500_000_00,
		BuyCurrency:            "JPY",
		CounterpartyBIC:        "BOTKJPJT",
		CounterpartyFailReason: "AC04",
		SettledAt:              t0.Add(10 * time.Minute),
	})
	if err != nil || abortRes.Status != PvPStatusAborted {
		t.Fatalf("aborted PvP setup failed: res=%+v err=%v", abortRes, err)
	}

	// 1. Settled USD/JPY PvP #1 (Exact Match): Sell $2,000,000.00 -> Buy ¥300,000,000
	uetrMatch := DeterministicUETR("recon-pvp-usdjpy-match")
	resMatch, err := desk.ExecutePvPSettlement(PvPSettlementRequest{
		SettlementID:    "PVP-USDJPY-MATCH",
		UETR:            uetrMatch,
		QuoteID:         "Q-USDJPY-MATCH",
		SellCurrency:    "USD",
		SellAmountMinor: 2_000_000_00,
		BuyCurrency:     "JPY",
		CounterpartyBIC: "BOTKJPJT",
		SettledAt:       t0.Add(30 * time.Minute),
	})
	if err != nil || resMatch.BuyAmountMinor != 300_000_000 {
		t.Fatalf("PVP-USDJPY-MATCH failed: res=%+v err=%v", resMatch, err)
	}

	// 2. Settled EUR/USD PvP #2 (Amount Break on USD inbound leg): Sell €1,000,000.00 -> Ledger expects +$1,085,400.00
	uetrBreak := DeterministicUETR("recon-pvp-eurusd-break")
	resBreak, err := desk.ExecutePvPSettlement(PvPSettlementRequest{
		SettlementID:    "PVP-EURUSD-BREAK",
		UETR:            uetrBreak,
		QuoteID:         "Q-EURUSD-BREAK",
		SellCurrency:    "EUR",
		SellAmountMinor: 1_000_000_00,
		BuyCurrency:     "USD",
		CounterpartyBIC: "DEUTDEFF",
		SettledAt:       t0.Add(90 * time.Minute),
	})
	if err != nil || resBreak.BuyAmountMinor != 1_085_400_00 {
		t.Fatalf("PVP-EURUSD-BREAK failed: res=%+v err=%v", resBreak, err)
	}

	// 3. Settled USD/JPY PvP #3 (In-Transit on USD EOD Day-1 statement): Sell $500,000.00 -> Buy ¥75,000,000
	uetrTransit := DeterministicUETR("recon-pvp-usdjpy-transit")
	resTransit, err := desk.ExecutePvPSettlement(PvPSettlementRequest{
		SettlementID:    "PVP-USDJPY-TRANSIT",
		UETR:            uetrTransit,
		QuoteID:         "Q-USDJPY-TRANSIT",
		SellCurrency:    "USD",
		SellAmountMinor: 500_000_00,
		BuyCurrency:     "JPY",
		CounterpartyBIC: "BOTKJPJT",
		SettledAt:       t0.Add(7 * time.Hour),
	})
	if err != nil || resTransit.BuyAmountMinor != 75_000_000 {
		t.Fatalf("PVP-USDJPY-TRANSIT failed: res=%+v err=%v", resTransit, err)
	}

	// Pre-reconciliation USD Nostro ledger balance:
	//   $10,000,000.00 - $2,000,000.00 + $1,085,400.00 - $500,000.00 = $8,585,400.00 (858_540_000 cents)
	if gotUSD := desk.SubLedger("USD").Balance(FXNostroReserveAccountID("USD")); gotUSD != 8_585_400_00 {
		t.Fatalf("unexpected pre-recon USD Nostro balance: %d", gotUSD)
	}

	// Build Day-1 Correspondent USD camt.053.001.08 statement via EncodeISO20022Camt053 -> ParseISO20022Camt053Message:
	//   - OPBD: $10,000,000.00 CRDT
	//   - Entry 1 (BOOK, DBIT $2,000,000.00, UETR=uetrMatch): exact match with PVP-USDJPY-MATCH sell leg!
	//   - Entry 2 (BOOK, CRDT $1,085,375.00, EndToEndID="E2E-BUY-PVP-EURUSD-BREAK"): $25.00 intermediary fee break (-2500 cents)!
	//   - Entry 3 (BOOK, DBIT $45.00, no ledger match): correspondent wire fee -> UnmatchedBankEntry!
	//   - Entry 4 (PDNG, DBIT $500,000.00, UETR=uetrTransit): pending at cutoff -> IgnoredPendingBankCount=1, leaving ledger leg in-transit!
	//   - CLBD: $10,000,000.00 - $2,000,000.00 + $1,085,375.00 - $45.00 = $9,085,330.00 CRDT
	eodDay1 := t0.Add(9 * time.Hour)
	usdCamtXML, err := EncodeISO20022Camt053(&Camt053Message{
		MessageID:        "MSG-USD-DAY1",
		CreationDateTime: eodDay1,
		Statements: []Camt053Statement{{
			StatementID:         "STMT-USD-20261114",
			AccountOtherID:      "NOSTRO-USD-CORR-01",
			ServicerBIC:         "CITIUS33XXX",
			Currency:            "USD",
			CreationDateTime:    eodDay1,
			OpeningBalanceMinor: 10_000_000_00,
			ClosingBalanceMinor: 9_085_330_00,
			Entries: []Camt053Entry{
				{
					EntryRef:         "BNK-USD-1",
					Currency:         "USD",
					AmountMinor:      2_000_000_00,
					CreditDebitInd:   "DBIT",
					Status:           "BOOK",
					BookingDate:      eodDay1,
					ValueDate:        eodDay1,
					UETR:             uetrMatch,
					EndToEndID:       "E2E-SELL-PVP-USDJPY-MATCH",
					UnstructuredInfo: "USD PvP outbound settlement",
				},
				{
					EntryRef:         "BNK-USD-2",
					Currency:         "USD",
					AmountMinor:      1_085_375_00, // $25.00 short of ledger's $1,085,400.00
					CreditDebitInd:   "CRDT",
					Status:           "BOOK",
					BookingDate:      eodDay1,
					ValueDate:        eodDay1,
					EndToEndID:       "E2E-BUY-PVP-EURUSD-BREAK", // matched via pacs.009 EndToEndID!
					UnstructuredInfo: "EUR/USD inbound net of $25 lifting charge",
				},
				{
					EntryRef:         "BNK-USD-3",
					Currency:         "USD",
					AmountMinor:      45_00,
					CreditDebitInd:   "DBIT",
					Status:           "BOOK",
					BookingDate:      eodDay1,
					ValueDate:        eodDay1,
					UnstructuredInfo: "MONTHLY NOSTRO WIRE MAINTENANCE FEE",
				},
				{
					EntryRef:         "BNK-USD-4-PDNG",
					Currency:         "USD",
					AmountMinor:      500_000_00,
					CreditDebitInd:   "DBIT",
					Status:           "PDNG",
					BookingDate:      eodDay1,
					ValueDate:        eodDay1,
					UETR:             uetrTransit,
					UnstructuredInfo: "Pending late-afternoon CHIPS settlement",
				},
			},
		}},
	})
	if err != nil {
		t.Fatalf("EncodeISO20022Camt053 USD Day-1 failed: %v", err)
	}
	parsedUSDDay1Msg, err := ParseISO20022Camt053Message(usdCamtXML)
	if err != nil {
		t.Fatalf("ParseISO20022Camt053Message USD Day-1 failed: %v", err)
	}
	usdDay1Stmt := &parsedUSDDay1Msg.Statements[0]

	// Step A: Dry-run reconciliation (PostSuspenseAdjustments: false) -> classifies breaks without mutating books
	dryRep, err := desk.ReconcileNostroStatement(usdDay1Stmt, NostroReconcileOptions{
		PostSuspenseAdjustments: false,
		ReconciledAt:            eodDay1,
	})
	if err != nil {
		t.Fatalf("dry-run ReconcileNostroStatement failed: %v", err)
	}
	if len(dryRep.Matched) != 1 ||
		len(dryRep.AmountBreaks) != 1 ||
		len(dryRep.UnmatchedBankEntries) != 1 ||
		len(dryRep.UnmatchedLedgerItems) != 1 ||
		dryRep.IgnoredPendingBankCount != 1 ||
		len(dryRep.AdjustmentTxIDs) != 0 ||
		dryRep.ClosingReconciled {
		t.Fatalf("unexpected dry-run report: %+v", dryRep)
	}

	// Step B: Live reconciliation with PostSuspenseAdjustments: true
	liveRep, err := desk.ReconcileNostroStatement(usdDay1Stmt, NostroReconcileOptions{
		PostSuspenseAdjustments: true,
		ReconciledAt:            eodDay1,
	})
	if err != nil {
		t.Fatalf("live ReconcileNostroStatement failed: %v", err)
	}
	if liveRep.IdempotentReplay {
		t.Fatalf("expected IdempotentReplay=false on first live post")
	}
	if len(liveRep.Matched) != 1 || liveRep.Matched[0].UETR != uetrMatch || liveRep.Matched[0].BreakDeltaMinor != 0 {
		t.Fatalf("unexpected Matched items: %+v", liveRep.Matched)
	}
	if len(liveRep.AmountBreaks) != 1 ||
		liveRep.AmountBreaks[0].UETR != uetrBreak ||
		liveRep.AmountBreaks[0].BreakDeltaMinor != -25_00 ||
		liveRep.AmountBreaks[0].AdjustmentTxID == "" {
		t.Fatalf("unexpected AmountBreaks: %+v", liveRep.AmountBreaks)
	}
	if len(liveRep.UnmatchedBankEntries) != 1 ||
		liveRep.UnmatchedBankEntries[0].BankSignedMinor != -45_00 ||
		liveRep.UnmatchedBankEntries[0].AdjustmentTxID == "" {
		t.Fatalf("unexpected UnmatchedBankEntries: %+v", liveRep.UnmatchedBankEntries)
	}
	if len(liveRep.UnmatchedLedgerItems) != 1 ||
		liveRep.UnmatchedLedgerItems[0].UETR != uetrTransit ||
		liveRep.UnmatchedLedgerItems[0].LedgerNostroDeltaMinor != -500_000_00 ||
		liveRep.UnmatchedInTransitMinor != -500_000_00 {
		t.Fatalf("unexpected UnmatchedLedgerItems: %+v", liveRep.UnmatchedLedgerItems)
	}

	// Verify fundamental accounting identities:
	//   ReconciledBookBalanceMinor ($8,585,330.00) - UnmatchedInTransitMinor (-$500,000.00) == $9,085,330.00 == StatementClosingMinor!
	if liveRep.ReconciledBookBalanceMinor != 8_585_330_00 {
		t.Fatalf("ReconciledBookBalanceMinor = %d, want 858533000", liveRep.ReconciledBookBalanceMinor)
	}
	if liveRep.ReconciledBookBalanceMinor-liveRep.UnmatchedInTransitMinor != usdDay1Stmt.ClosingBalanceMinor {
		t.Fatalf("Nostro reconciliation identity failed: book(%d) - transit(%d) != stmt_close(%d)",
			liveRep.ReconciledBookBalanceMinor, liveRep.UnmatchedInTransitMinor, usdDay1Stmt.ClosingBalanceMinor)
	}
	if !liveRep.TrialBalanceOK || !liveRep.ClosingReconciled {
		t.Fatalf("expected TrialBalanceOK=true & ClosingReconciled=true, got %+v", liveRep)
	}
	// Verify suspense & correspondent fee account balances
	if gotSusp := desk.SubLedger("USD").Balance(FXNostroSuspenseAccountID("USD")); gotSusp != -25_00 {
		t.Fatalf("USD Nostro suspense balance = %d, want -2500", gotSusp)
	}
	if gotFee := desk.SubLedger("USD").Balance(FXCorrespondentFeeAccountID("USD")); gotFee != 45_00 {
		t.Fatalf("USD correspondent fee expense balance = %d, want 4500", gotFee)
	}
	assertFXDeskInvariants(t, desk, "after-usd-day1-recon", eodDay1.Add(time.Minute))

	// Step C: Idempotent re-run of identical statement -> zero duplicate adjustments!
	txCountBeforeReplay := len(desk.SubLedger("USD").committedTxs)
	debitsBeforeReplay := desk.Snapshot().Balances["USD"].TotalDebitsMinor
	replayRep, err := desk.ReconcileNostroStatement(usdDay1Stmt, NostroReconcileOptions{
		PostSuspenseAdjustments: true,
		ReconciledAt:            eodDay1,
	})
	if err != nil {
		t.Fatalf("idempotent replay ReconcileNostroStatement failed: %v", err)
	}
	if !replayRep.IdempotentReplay ||
		replayRep.ReconciledBookBalanceMinor != liveRep.ReconciledBookBalanceMinor ||
		len(desk.SubLedger("USD").committedTxs) != txCountBeforeReplay ||
		desk.Snapshot().Balances["USD"].TotalDebitsMinor != debitsBeforeReplay {
		t.Fatalf("idempotent replay mutated ledger or returned unexpected report: %+v", replayRep)
	}

	// Mutated statement with same StatementID must fail with ErrNostroReconcileConflict
	mutatedStmt := *usdDay1Stmt
	mutatedStmt.Entries = append([]Camt053Entry(nil), usdDay1Stmt.Entries...)
	mutatedStmt.Entries[2].AmountMinor = 55_00
	mutatedStmt.Entries[2].SignedAmountMinor = -55_00
	mutatedStmt.ClosingBalanceMinor -= 10_00
	if _, err := desk.ReconcileNostroStatement(&mutatedStmt, NostroReconcileOptions{PostSuspenseAdjustments: true}); !errors.Is(err, ErrNostroReconcileConflict) {
		t.Fatalf("expected ErrNostroReconcileConflict on mutated statement replay, got %v", err)
	}

	// Step D: Reconcile JPY (0-decimal) and EUR (with overnight interest CRDT) statements
	jpyXML, err := EncodeISO20022Camt053(&Camt053Message{
		MessageID:        "MSG-JPY-DAY1",
		CreationDateTime: eodDay1,
		Statements: []Camt053Statement{{
			StatementID:         "STMT-JPY-20261114",
			AccountOtherID:      "NOSTRO-JPY-MUFG-01",
			ServicerBIC:         "BOTKJPJT",
			Currency:            "JPY",
			CreationDateTime:    eodDay1,
			OpeningBalanceMinor: 500_000_000,
			ClosingBalanceMinor: 875_000_000, // +300,000,000 + 75,000,000
			Entries: []Camt053Entry{
				{
					EntryRef:       "BNK-JPY-1",
					Currency:       "JPY",
					AmountMinor:    300_000_000,
					CreditDebitInd: "CRDT",
					Status:         "BOOK",
					UETR:           uetrMatch,
				},
				{
					EntryRef:       "BNK-JPY-2",
					Currency:       "JPY",
					AmountMinor:    75_000_000,
					CreditDebitInd: "CRDT",
					Status:         "BOOK",
					UETR:           uetrTransit,
				},
			},
		}},
	})
	if err != nil {
		t.Fatalf("EncodeISO20022Camt053 JPY failed: %v", err)
	}
	jpyMsg, err := ParseISO20022Camt053Message(jpyXML)
	if err != nil {
		t.Fatalf("ParseISO20022Camt053Message JPY failed: %v", err)
	}
	jpyRep, err := desk.ReconcileNostroStatement(&jpyMsg.Statements[0], NostroReconcileOptions{PostSuspenseAdjustments: true})
	if err != nil || !jpyRep.ClosingReconciled || len(jpyRep.Matched) != 2 || jpyRep.UnmatchedInTransitMinor != 0 {
		t.Fatalf("JPY reconciliation failed: rep=%+v err=%v", jpyRep, err)
	}

	eurXML, err := EncodeISO20022Camt053(&Camt053Message{
		MessageID:        "MSG-EUR-DAY1",
		CreationDateTime: eodDay1,
		Statements: []Camt053Statement{{
			StatementID:         "STMT-EUR-20261114",
			AccountIBAN:         "DE89370400440532013000",
			ServicerBIC:         "DEUTDEFF",
			Currency:            "EUR",
			CreationDateTime:    eodDay1,
			OpeningBalanceMinor: 5_000_000_00,
			ClosingBalanceMinor: 4_000_120_50, // -€1,000,000.00 PvP sell + €120.50 overnight interest
			Entries: []Camt053Entry{
				{
					EntryRef:       "BNK-EUR-1",
					Currency:       "EUR",
					AmountMinor:    1_000_000_00,
					CreditDebitInd: "DBIT",
					Status:         "BOOK",
					UETR:           uetrBreak,
				},
				{
					EntryRef:         "BNK-EUR-INT",
					Currency:         "EUR",
					AmountMinor:      120_50,
					CreditDebitInd:   "CRDT",
					Status:           "BOOK",
					UnstructuredInfo: "OVERNIGHT CREDIT INTEREST",
				},
			},
		}},
	})
	if err != nil {
		t.Fatalf("EncodeISO20022Camt053 EUR failed: %v", err)
	}
	eurMsg, err := ParseISO20022Camt053Message(eurXML)
	if err != nil {
		t.Fatalf("ParseISO20022Camt053Message EUR failed: %v", err)
	}
	eurRep, err := desk.ReconcileNostroStatement(&eurMsg.Statements[0], NostroReconcileOptions{PostSuspenseAdjustments: true})
	if err != nil || !eurRep.ClosingReconciled || len(eurRep.Matched) != 1 || len(eurRep.UnmatchedBankEntries) != 1 {
		t.Fatalf("EUR reconciliation failed: rep=%+v err=%v", eurRep, err)
	}
	if gotInt := desk.SubLedger("EUR").Balance(FXCorrespondentInterestAccountID("EUR")); gotInt != 120_50 {
		t.Fatalf("EUR correspondent interest income = %d, want 12050", gotInt)
	}

	// Step E: Day-2 USD statement clears the previously in-transit $500,000.00 leg!
	eodDay2 := eodDay1.Add(24 * time.Hour)
	usdDay2XML, err := EncodeISO20022Camt053(&Camt053Message{
		MessageID:        "MSG-USD-DAY2",
		CreationDateTime: eodDay2,
		Statements: []Camt053Statement{{
			StatementID:         "STMT-USD-20261115",
			AccountOtherID:      "NOSTRO-USD-CORR-01",
			ServicerBIC:         "CITIUS33XXX",
			Currency:            "USD",
			CreationDateTime:    eodDay2,
			OpeningBalanceMinor: 9_085_330_00, // == Day-1 CLBD
			ClosingBalanceMinor: 8_585_330_00, // clears -$500,000.00 in-transit PvP leg
			Entries: []Camt053Entry{{
				EntryRef:       "BNK-USD-DAY2-1",
				Currency:       "USD",
				AmountMinor:    500_000_00,
				CreditDebitInd: "DBIT",
				Status:         "BOOK",
				BookingDate:    eodDay2,
				ValueDate:      eodDay2,
				UETR:           uetrTransit,
			}},
		}},
	})
	if err != nil {
		t.Fatalf("EncodeISO20022Camt053 USD Day-2 failed: %v", err)
	}
	usdDay2Msg, err := ParseISO20022Camt053Message(usdDay2XML)
	if err != nil {
		t.Fatalf("ParseISO20022Camt053Message USD Day-2 failed: %v", err)
	}
	day2Rep, err := desk.ReconcileNostroStatement(&usdDay2Msg.Statements[0], NostroReconcileOptions{
		PostSuspenseAdjustments: true,
		ReconciledAt:            eodDay2,
	})
	if err != nil {
		t.Fatalf("Day-2 ReconcileNostroStatement failed: %v", err)
	}
	if !day2Rep.ClosingReconciled ||
		day2Rep.UnmatchedInTransitMinor != 0 ||
		day2Rep.ReconciledBookBalanceMinor != 8_585_330_00 ||
		len(day2Rep.Matched) != 1 {
		t.Fatalf("Day-2 USD reconciliation did not clear in-transit item cleanly: %+v", day2Rep)
	}
	assertFXDeskInvariants(t, desk, "after-all-day2-recon", eodDay2.Add(time.Hour))
}

func TestIngestIntradayCamt054IdempotencyLifecycleAndEODMatch(t *testing.T) {
	t0 := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)

	desk, err := NewFXTreasuryDesk(FXTreasuryConfig{
		DeskID:              "NYC-CAMT054-DESK",
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR"},
		InstitutionBIC:      "CHASUS33",
	})
	if err != nil {
		t.Fatalf("NewFXTreasuryDesk failed: %v", err)
	}
	if err := desk.FundNostro("USD", 5_000_000_00, "OPEN-USD-5M", t0); err != nil {
		t.Fatalf("FundNostro USD failed: %v", err)
	}
	if err := desk.FundNostro("EUR", 2_000_000_00, "OPEN-EUR-2M", t0); err != nil {
		t.Fatalf("FundNostro EUR failed: %v", err)
	}

	_, err = desk.CreateQuote(FXQuote{
		QuoteID:       "Q-54-1",
		BaseCurrency:  "USD",
		QuoteCurrency: "EUR",
		BidScaled:     92_000_000,
		AskScaled:     92_020_000,
		IssuedAt:      t0,
		ExpiresAt:     t0.Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("CreateQuote failed: %v", err)
	}

	uetrPvP := DeterministicUETR("camt054-pvp-leg")
	if _, err := desk.ExecutePvPSettlement(PvPSettlementRequest{
		SettlementID:    "PVP-54-01",
		UETR:            uetrPvP,
		QuoteID:         "Q-54-1",
		SellCurrency:    "USD",
		SellAmountMinor: 1_000_000_00, // USD Nostro becomes $4,000,000.00
		BuyCurrency:     "EUR",
		CounterpartyBIC: "DEUTDEFF",
		SettledAt:       t0.Add(5 * time.Minute),
	}); err != nil {
		t.Fatalf("ExecutePvPSettlement failed: %v", err)
	}

	uetrInbound := DeterministicUETR("camt054-inbound-wire")
	// 1. Ingest camt.054 confirming the $1M PvP debit (BOOK -> CONFIRMED) + announcing a $750k pending wire (PDNG -> PENDING)
	ntf1XML, err := EncodeISO20022Camt054(&Camt054Notification{
		MessageID:        "MSG-NTF-01",
		CreationDateTime: t0.Add(10 * time.Minute),
		NotificationID:   "NTF-INTRADAY-01",
		AccountOtherID:   "NOSTRO-USD-01",
		Currency:         "USD",
		ServicerBIC:      "CHASUS33",
		Entries: []Camt054Entry{
			{
				EntryRef:        "N54-PVP-SELL",
				Currency:        "USD",
				AmountMinor:     1_000_000_00,
				CreditDebitInd:  "DBIT",
				Status:          "BOOK",
				ValueDate:       t0.Add(10 * time.Minute),
				UETR:            uetrPvP,
				RemittanceUstrd: "Confirm PvP USD sell leg",
			},
			{
				EntryRef:        "N54-WIRE-IN",
				Currency:        "USD",
				AmountMinor:     750_000_00,
				CreditDebitInd:  "CRDT",
				Status:          "PDNG",
				ValueDate:       t0.Add(45 * time.Minute),
				UETR:            uetrInbound,
				RemittanceUstrd: "Pending Fedwire client funding",
			},
		},
	})
	if err != nil {
		t.Fatalf("EncodeISO20022Camt054 failed: %v", err)
	}
	ntf1, err := ParseISO20022Camt054(ntf1XML)
	if err != nil {
		t.Fatalf("ParseISO20022Camt054 failed: %v", err)
	}

	res1, err := desk.IngestIntradayCamt054(ntf1)
	if err != nil {
		t.Fatalf("IngestIntradayCamt054(ntf1) failed: %v", err)
	}
	if res1.ConfirmedCount != 1 ||
		res1.PendingCount != 1 ||
		res1.BookedCount != 0 ||
		res1.NostroReserveBalanceMinor != 4_000_000_00 ||
		res1.IntradayPendingNetMinor != 750_000_00 ||
		res1.ProjectedAvailableMinor != 4_750_000_00 ||
		!res1.TrialBalanceOK ||
		res1.IdempotentReplay {
		t.Fatalf("unexpected res1: %+v", res1)
	}

	// 2. Concurrent goroutine replay of ntf1 -> 100% race-safe & idempotent
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := desk.IngestIntradayCamt054(ntf1)
			if err != nil || !r.IdempotentReplay || r.NostroReserveBalanceMinor != 4_000_000_00 {
				t.Errorf("concurrent replay failed: r=%+v err=%v", r, err)
			}
		}()
	}
	wg.Wait()

	// 3. Upgrade pending $750k wire from PDNG -> BOOK + book a new $30 correspondent wire fee
	ntf2 := &Camt054Notification{
		MessageID:        "MSG-NTF-02",
		CreationDateTime: t0.Add(50 * time.Minute),
		NotificationID:   "NTF-INTRADAY-02",
		AccountOtherID:   "NOSTRO-USD-01",
		Currency:         "USD",
		ServicerBIC:      "CHASUS33",
		Entries: []Camt054Entry{
			{
				EntryRef:        "N54-WIRE-IN",
				Currency:        "USD",
				AmountMinor:     750_000_00,
				CreditDebitInd:  "CRDT",
				Status:          "BOOK",
				ValueDate:       t0.Add(50 * time.Minute),
				UETR:            uetrInbound,
				RemittanceUstrd: "Settled Fedwire client funding",
			},
			{
				EntryRef:        "N54-FEE-01",
				Currency:        "USD",
				AmountMinor:     30_00,
				CreditDebitInd:  "DBIT",
				Status:          "BOOK",
				ValueDate:       t0.Add(50 * time.Minute),
				RemittanceUstrd: "FEDWIRE INBOUND CHARGE",
			},
		},
	}
	res2, err := desk.IngestIntradayCamt054(ntf2)
	if err != nil {
		t.Fatalf("IngestIntradayCamt054(ntf2) failed: %v", err)
	}
	// Nostro balance is now $4,000,000.00 + $750,000.00 - $30.00 = $4,749,970.00, pending = 0
	if res2.BookedCount != 2 ||
		res2.NostroReserveBalanceMinor != 4_749_970_00 ||
		res2.IntradayPendingNetMinor != 0 ||
		res2.ProjectedAvailableMinor != 4_749_970_00 ||
		!res2.TrialBalanceOK {
		t.Fatalf("unexpected res2 after PDNG->BOOK promotion: %+v", res2)
	}

	// Disallow BOOK -> PDNG regression and payload conflict
	regressNtf := &Camt054Notification{
		MessageID:      "MSG-NTF-REGRESS",
		NotificationID: "NTF-INTRADAY-REGRESS",
		Currency:       "USD",
		Entries: []Camt054Entry{{
			EntryRef:       "N54-WIRE-IN",
			Currency:       "USD",
			AmountMinor:    750_000_00,
			CreditDebitInd: "CRDT",
			Status:         "PDNG",
			UETR:           uetrInbound,
		}},
	}
	if _, err := desk.IngestIntradayCamt054(regressNtf); !errors.Is(err, ErrCamt054Conflict) {
		t.Fatalf("expected ErrCamt054Conflict on BOOK->PDNG regression, got %v", err)
	}
	mutatedNtf2 := *ntf2
	mutatedNtf2.Entries = []Camt054Entry{ntf2.Entries[0]}
	if _, err := desk.IngestIntradayCamt054(&mutatedNtf2); !errors.Is(err, ErrCamt054Conflict) {
		t.Fatalf("expected ErrCamt054Conflict on reused NotificationID with altered entries, got %v", err)
	}

	// 4. EOD camt.053 reconciliation matches all 3 items (PvP debit, camt.054-booked wire, camt.054-booked fee) with ZERO adjustments!
	eodStmt := &Camt053Statement{
		StatementID:         "STMT-USD-AFTER-054",
		AccountOtherID:      "NOSTRO-USD-01",
		Currency:            "USD",
		CreationDateTime:    t0.Add(8 * time.Hour),
		OpeningBalanceMinor: 5_000_000_00,
		ClosingBalanceMinor: 4_749_970_00,
		Entries: []Camt053Entry{
			{
				EntryRef:       "S-1",
				Currency:       "USD",
				AmountMinor:    1_000_000_00,
				CreditDebitInd: "DBIT",
				Status:         "BOOK",
				UETR:           uetrPvP,
			},
			{
				EntryRef:       "S-2",
				Currency:       "USD",
				AmountMinor:    750_000_00,
				CreditDebitInd: "CRDT",
				Status:         "BOOK",
				UETR:           uetrInbound,
			},
			{
				EntryRef:       "N54-FEE-01",
				Currency:       "USD",
				AmountMinor:    30_00,
				CreditDebitInd: "DBIT",
				Status:         "BOOK",
			},
		},
	}
	reconRep, err := desk.ReconcileNostroStatement(eodStmt, NostroReconcileOptions{PostSuspenseAdjustments: true})
	if err != nil {
		t.Fatalf("EOD ReconcileNostroStatement after camt.054 failed: %v", err)
	}
	if len(reconRep.Matched) != 3 ||
		len(reconRep.AmountBreaks) != 0 ||
		len(reconRep.UnmatchedBankEntries) != 0 ||
		len(reconRep.UnmatchedLedgerItems) != 0 ||
		len(reconRep.AdjustmentTxIDs) != 0 ||
		!reconRep.ClosingReconciled {
		t.Fatalf("expected 3 exact matches and 0 adjustments after intraday camt.054 booking, got %+v", reconRep)
	}
	assertFXDeskInvariants(t, desk, "after-camt054-and-eod-recon", t0.Add(9*time.Hour))
}

func TestSimulateIntradayLiquidityBCBS248AndPvPHerstattComparison(t *testing.T) {
	// Test ApplyHaircut banker's rounding precision first
	if got := ApplyHaircut(10_000_000_00, 2500); got != 7_500_000_00 {
		t.Fatalf("ApplyHaircut($10M, 2500 bps) = %d, want 750000000", got)
	}
	// Exact half-tie: 101 * (10000 - 5000) / 10000 = 50.5 -> rounds to EVEN 50
	if got := ApplyHaircut(101, 5000); got != 50 {
		t.Fatalf("ApplyHaircut(101, 5000) = %d, want 50 (banker's rounding)", got)
	}
	// Exact half-tie: 103 * (10000 - 5000) / 10000 = 51.5 -> rounds to EVEN 52
	if got := ApplyHaircut(103, 5000); got != 52 {
		t.Fatalf("ApplyHaircut(103, 5000) = %d, want 52 (banker's rounding)", got)
	}

	winStart := time.Date(2026, 11, 14, 8, 0, 0, 0, time.UTC)
	winEnd := time.Date(2026, 11, 14, 18, 0, 0, 0, time.UTC) // 600-minute RTGS operating day

	buildSchedule := func(pvpProtected bool) []IntradayCashflowEvent {
		return []IntradayCashflowEvent{
			// 09:00 UTC: CLS time-critical pay-in obligation -$6,000,000.00 (exempt from discretionary outflow scaling)
			{
				EventID:                    "EV-CLS-PAYIN-0900",
				Timestamp:                  winStart.Add(60 * time.Minute),
				Currency:                   "USD",
				AmountMinor:                6_000_000_00,
				Direction:                  "DBIT",
				CounterpartyID:             "CLS-BANK",
				ExemptFromOutflowStress:    true,
				TimeSpecificObligationFlag: true,
				UETR:                       DeterministicUETR("bcbs-ev-1"),
				Description:                "09:00 CET/UTC CLS time-specific pay-in",
			},
			// 09:30 UTC: Inbound Nostro client settlement +$5,000,000.00 (delayed by 120m to 11:30 under stress)
			{
				EventID:        "EV-CLIENT-IN-0930",
				Timestamp:      winStart.Add(90 * time.Minute),
				Currency:       "USD",
				AmountMinor:    5_000_000_00,
				Direction:      "CRDT",
				CounterpartyID: "CORP-ALPHA",
				UETR:           DeterministicUETR("bcbs-ev-2"),
			},
			// 10:00 UTC: Discretionary correspondent sweep outflow -$4,000,000.00 (scales +10% to -$4,400,000.00 under stress)
			{
				EventID:        "EV-CORR-OUT-1000",
				Timestamp:      winStart.Add(120 * time.Minute),
				Currency:       "USD",
				AmountMinor:    4_000_000_00,
				Direction:      "DBIT",
				CounterpartyID: "BANK-BETA",
				UETR:           DeterministicUETR("bcbs-ev-3"),
			},
			// 11:00 UTC: FX settlement with CPTY-HERSTATT: outbound -$8,000,000.00 & inbound +$8,000,000.00
			{
				EventID:                    "EV-FX-OUT-1100",
				Timestamp:                  winStart.Add(180 * time.Minute),
				Currency:                   "USD",
				AmountMinor:                8_000_000_00,
				Direction:                  "DBIT",
				CounterpartyID:             "CPTY-HERSTATT",
				ExemptFromOutflowStress:    true,
				TimeSpecificObligationFlag: true,
				PvPProtected:               pvpProtected,
				UETR:                       DeterministicUETR("bcbs-ev-4-out"),
			},
			{
				EventID:        "EV-FX-IN-1100",
				Timestamp:      winStart.Add(180 * time.Minute),
				Currency:       "USD",
				AmountMinor:    8_000_000_00,
				Direction:      "CRDT",
				CounterpartyID: "CPTY-HERSTATT",
				PvPProtected:   pvpProtected,
				UETR:           DeterministicUETR("bcbs-ev-4-in"),
			},
			// 14:00 UTC: Central bank collateral coupon inflow +$3,000,000.00 (IsCentralBank=true -> NOT delayed!)
			{
				EventID:       "EV-CB-IN-1400",
				Timestamp:     winStart.Add(360 * time.Minute),
				Currency:      "USD",
				AmountMinor:   3_000_000_00,
				Direction:     "CRDT",
				IsCentralBank: true,
			},
			// 16:30 UTC: Late-day correspondent inflow +$4,500,000.00 (delayed +120m to 18:30 > 18:00 WindowEnd -> dropped EOD!)
			{
				EventID:        "EV-LATE-IN-1630",
				Timestamp:      winStart.Add(510 * time.Minute),
				Currency:       "USD",
				AmountMinor:    4_500_000_00,
				Direction:      "CRDT",
				CounterpartyID: "BANK-OMEGA",
			},
		}
	}

	// 1. Baseline Scenario (Unbreached):
	//   OpeningNostro = $8M, CreditLine = $8M (0% haircut) -> OpeningAvailable = $16M, ReserveFloor = $3M
	//   09:00: -6M (cum -6M, buf 10M) -> PeakUsage = 6M @ 09:00!
	//   09:30: +5M (cum -1M, buf 15M)
	//   10:00: -4M (cum -5M, buf 11M)
	//   11:00: -8M + 8M = 0 (cum -5M, buf 11M)
	//   14:00: +3M (cum -2M, buf 14M)
	//   16:30: +4.5M (cum +2.5M, buf 18.5M)
	baseRep, err := SimulateIntradayLiquidity(IntradayLiquidityRequest{
		Currency:                  "USD",
		WindowStart:               winStart,
		WindowEnd:                 winEnd,
		BucketMinutes:             1,
		OpeningNostroReserveMinor: 8_000_000_00,
		CommittedCreditLineMinor:  8_000_000_00,
		ReserveFloorMinor:         3_000_000_00,
		Events:                    buildSchedule(false),
		Scenario: IntradayStressScenario{
			ScenarioID: "BCBS248-BASELINE",
		},
	})
	if err != nil {
		t.Fatalf("baseline SimulateIntradayLiquidity failed: %v", err)
	}
	if baseRep.OpeningAvailableLiquidityMinor != 16_000_000_00 ||
		baseRep.DailyMaxLiquidityUsageMinor != 6_000_000_00 ||
		baseRep.MinLiquidityBufferMinor != 10_000_000_00 ||
		!baseRep.PeakUsageTime.Equal(winStart.Add(60*time.Minute)) ||
		baseRep.ReserveFloorBreached ||
		baseRep.FirstBreachTime != nil ||
		baseRep.SurvivalHorizonMinutes != 600 ||
		baseRep.TimeSpecificTotalMinor != 14_000_000_00 ||
		baseRep.TimeSpecificMissedCount != 0 ||
		baseRep.DelayedInflowsDroppedEODMinor != 0 ||
		baseRep.LiquidityCoverageBps != (16_000_000_00*10_000)/6_000_000_00 {
		t.Fatalf("unexpected baseline BCBS 248 report: %+v", baseRep)
	}

	// 2. Severe Combined BCBS 248 Stress WITHOUT PvP (PvPProtected = false):
	//   - CreditLineHaircutBps: 2500 -> $8M * 0.75 = $6M -> OpeningAvailable = $8M + $6M = $14,000,000.00
	//   - ReserveFloorMinor: $3,000,000.00
	//   - InboundDelayMinutes: 120, OutflowStressBps: 1000 (+10%), CounterpartyDefaultIDs: ["CPTY-HERSTATT"]
	//   Chronological stressed path:
	//     09:00: -6.0M CLS        -> cum =  -6.0M, buf =  +8.0M (>= 3M floor)
	//     10:00: -4.4M (+10% str) -> cum = -10.4M, buf =  +3.6M (>= 3M floor)
	//     11:00: -8.0M FX out, +0 FX in (CPTY-HERSTATT defaulted!) -> cum = -18.4M, buf = -4.4M (< 3M floor -> FIRST BREACH @ 11:00 = 180m! PeakUsage = 18.4M! TimeSpecificMissedCount = 1!)
	//     11:30: +5.0M delayed 09:30 client inflow -> cum = -13.4M, buf = +0.6M
	//     14:00: +3.0M central bank inflow (undelayed) -> cum = -10.4M, buf = +3.6M
	//     16:30 inflow shifted to 18:30 > 18:00 -> DelayedInflowsDroppedEODMinor = $4,500,000.00!
	stressScenario := IntradayStressScenario{
		ScenarioID:             "BCBS248-COMBINED-SEVERE",
		CreditLineHaircutBps:   2500,
		InboundDelayMinutes:    120,
		CounterpartyDefaultIDs: []string{"CPTY-HERSTATT"},
		OutflowStressBps:       1000,
	}
	nonPvPRep, err := SimulateIntradayLiquidity(IntradayLiquidityRequest{
		Currency:                  "USD",
		WindowStart:               winStart,
		WindowEnd:                 winEnd,
		BucketMinutes:             1,
		OpeningNostroReserveMinor: 8_000_000_00,
		CommittedCreditLineMinor:  8_000_000_00,
		ReserveFloorMinor:         3_000_000_00,
		Events:                    buildSchedule(false),
		Scenario:                  stressScenario,
	})
	if err != nil {
		t.Fatalf("stressed non-PvP SimulateIntradayLiquidity failed: %v", err)
	}
	wantBreachTime := winStart.Add(180 * time.Minute) // 11:00 UTC
	if nonPvPRep.OpeningAvailableLiquidityMinor != 14_000_000_00 ||
		nonPvPRep.DailyMaxLiquidityUsageMinor != 18_400_000_00 ||
		nonPvPRep.MinLiquidityBufferMinor != -4_400_000_00 ||
		!nonPvPRep.PeakUsageTime.Equal(wantBreachTime) ||
		!nonPvPRep.ReserveFloorBreached ||
		nonPvPRep.FirstBreachTime == nil ||
		!nonPvPRep.FirstBreachTime.Equal(wantBreachTime) ||
		nonPvPRep.SurvivalHorizonMinutes != 180 ||
		nonPvPRep.DelayedInflowsDroppedEODMinor != 4_500_000_00 ||
		nonPvPRep.DefaultedInflowsDroppedMinor != 8_000_000_00 ||
		nonPvPRep.HerstattExposureMinor != 8_000_000_00 ||
		nonPvPRep.PvPProtectedOutflowsSavedMinor != 0 ||
		nonPvPRep.TimeSpecificMissedCount != 1 ||
		nonPvPRep.LiquidityCoverageBps != (14_000_000_00*10_000)/18_400_000_00 {
		t.Fatalf("unexpected non-PvP stressed BCBS 248 report: %+v", nonPvPRep)
	}

	// 3. Identical Severe BCBS 248 Stress WITH PvP Protection (PvPProtected = true):
	//   Synchronized PvP withholds the -$8.0M outbound leg when CPTY-HERSTATT defaults!
	//   Max usage stays at $10,400,000.00 (@ 10:00 UTC), MinLiquidityBuffer = +$3,600,000.00 >= $3,000,000.00 floor -> ZERO BREACH!
	pvpRep, err := SimulateIntradayLiquidity(IntradayLiquidityRequest{
		Currency:                  "USD",
		WindowStart:               winStart,
		WindowEnd:                 winEnd,
		BucketMinutes:             1,
		OpeningNostroReserveMinor: 8_000_000_00,
		CommittedCreditLineMinor:  8_000_000_00,
		ReserveFloorMinor:         3_000_000_00,
		Events:                    buildSchedule(true),
		Scenario:                  stressScenario,
	})
	if err != nil {
		t.Fatalf("stressed PvP SimulateIntradayLiquidity failed: %v", err)
	}
	if pvpRep.HerstattExposureMinor != 0 ||
		pvpRep.PvPProtectedOutflowsSavedMinor != 8_000_000_00 ||
		pvpRep.DailyMaxLiquidityUsageMinor != 10_400_000_00 ||
		pvpRep.MinLiquidityBufferMinor != 3_600_000_00 ||
		pvpRep.ReserveFloorBreached ||
		pvpRep.FirstBreachTime != nil ||
		pvpRep.SurvivalHorizonMinutes != 600 ||
		pvpRep.TimeSpecificMissedCount != 0 {
		t.Fatalf("expected PvP protection to eliminate Herstatt breach under identical stress, got %+v", pvpRep)
	}

	// 4. Convenience method desk.SimulateNostroIntradayStress seeded from live Nostro + pending camt.054
	desk, err := NewFXTreasuryDesk(FXTreasuryConfig{
		DeskID:              "LIQ-DESK-01",
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR"},
		InstitutionBIC:      "CHASUS33",
	})
	if err != nil {
		t.Fatalf("NewFXTreasuryDesk failed: %v", err)
	}
	if err := desk.FundNostro("USD", 8_000_000_00, "SEED-8M", winStart); err != nil {
		t.Fatalf("FundNostro failed: %v", err)
	}
	// Seed a pending camt.054 inflow (+$1,500,000.00 at 08:30 UTC)
	if _, err := desk.IngestIntradayCamt054(&Camt054Notification{
		MessageID:        "MSG-SEED-PDNG",
		CreationDateTime: winStart,
		NotificationID:   "NTF-SEED-PDNG",
		AccountOtherID:   "NOSTRO-USD-LIQ",
		Currency:         "USD",
		Entries: []Camt054Entry{{
			EntryRef:       "PDNG-IN-0830",
			Currency:       "USD",
			AmountMinor:    1_500_000_00,
			CreditDebitInd: "CRDT",
			Status:         "PDNG",
			ValueDate:      winStart.Add(30 * time.Minute),
		}},
	}); err != nil {
		t.Fatalf("IngestIntradayCamt054 failed: %v", err)
	}

	deskSimRep, err := desk.SimulateNostroIntradayStress(IntradayLiquidityRequest{
		Currency:                 "USD",
		WindowStart:              winStart,
		WindowEnd:                winEnd,
		CommittedCreditLineMinor: 2_000_000_00,
		ReserveFloorMinor:        1_000_000_00,
		Events: []IntradayCashflowEvent{{
			EventID:     "OUT-0900",
			Timestamp:   winStart.Add(60 * time.Minute),
			Currency:    "USD",
			AmountMinor: 4_000_000_00,
			Direction:   "DBIT",
		}},
		Scenario: IntradayStressScenario{ScenarioID: "DESK-SEEDED"},
	})
	if err != nil {
		t.Fatalf("SimulateNostroIntradayStress failed: %v", err)
	}
	// +1.5M @ 08:30, then -4.0M @ 09:00 -> cumNet = -2.5M -> DailyMaxLiquidityUsageMinor = $2,500,000.00
	if deskSimRep.OpeningNostroReserveMinor != 8_000_000_00 ||
		deskSimRep.DailyMaxLiquidityUsageMinor != 2_500_000_00 ||
		deskSimRep.ClosingLiquidityBufferMinor != 7_500_000_00 {
		t.Fatalf("unexpected desk-seeded simulation report: %+v", deskSimRep)
	}
}

func BenchmarkEncodeParseCamt054(b *testing.B) {
	cre := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	entries := make([]Camt054Entry, 10)
	for i := 0; i < 10; i++ {
		entries[i] = Camt054Entry{
			EntryRef:         fmt.Sprintf("NTRY-54-%03d", i+1),
			Currency:         "USD",
			AmountMinor:      int64(100_000_00 + i*250_50),
			CreditDebitInd:   "CRDT",
			Status:           "BOOK",
			BookingDate:      cre,
			ValueDate:        cre,
			EndToEndID:       fmt.Sprintf("E2E-54-%03d", i+1),
			TxID:             fmt.Sprintf("TX-54-%03d", i+1),
			UETR:             DeterministicUETR(fmt.Sprintf("bench-camt054-%d", i)),
			DebtorAgentBIC:   "DEUTDEFFXXX",
			CreditorAgentBIC: "CHASUS33XXX",
			RemittanceUstrd:  "Intraday correspondent wire notification",
		}
	}
	ntf := &Camt054Notification{
		MessageID:        "BENCH-CAMT054-MSG",
		CreationDateTime: cre,
		NotificationID:   "BENCH-CAMT054-NTF",
		AccountOtherID:   "NOSTRO-USD-BENCH-01",
		Currency:         "USD",
		ServicerBIC:      "CHASUS33XXX",
		Entries:          entries,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		raw, err := EncodeISO20022Camt054(ntf)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := ParseISO20022Camt054(raw); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkReconcileNostroCamt053(b *testing.B) {
	t0 := time.Date(2026, 11, 14, 8, 0, 0, 0, time.UTC)
	desk, err := NewFXTreasuryDesk(FXTreasuryConfig{
		DeskID:              "BENCH-RECON-DESK",
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR"},
		InstitutionBIC:      "CHASUS33",
	})
	if err != nil {
		b.Fatal(err)
	}
	const entryCount = 100
	const openBal = int64(50_000_000_00)
	if err := desk.FundNostro("USD", openBal, "BENCH-OPEN", t0); err != nil {
		b.Fatal(err)
	}

	sub := desk.SubLedger("USD")
	entries := make([]Camt053Entry, 0, entryCount)
	var netBooked int64
	for i := 0; i < entryCount; i++ {
		uetr := DeterministicUETR(fmt.Sprintf("bench-recon-uetr-%d", i))
		amt := int64(10_000_00 + i*100_00)
		_, err := sub.CommitTransaction(Transaction{
			TxID:           fmt.Sprintf("bench-nostro-tx-%d", i),
			IdempotencyKey: fmt.Sprintf("bench-nostro-idem-%d", i),
			ExternalRef:    uetr,
			Description:    "Bench Nostro wire",
			Timestamp:      t0.Add(time.Duration(i+1) * time.Minute),
			Postings: []Posting{
				{AccountID: FXNostroReserveAccountID("USD"), Type: EntryDebit, AmountCents: amt, Currency: "USD"},
				{AccountID: FXCounterpartyClearingAccountID("USD"), Type: EntryCredit, AmountCents: amt, Currency: "USD"},
			},
		})
		if err != nil {
			b.Fatal(err)
		}
		entries = append(entries, Camt053Entry{
			EntryRef:          fmt.Sprintf("BNK-%04d", i),
			Currency:          "USD",
			AmountMinor:       amt,
			CreditDebitInd:    "CRDT",
			SignedAmountMinor: amt,
			Status:            "BOOK",
			BookingDate:       t0.Add(10 * time.Hour),
			ValueDate:         t0.Add(10 * time.Hour),
			UETR:              uetr,
		})
		netBooked += amt
	}

	stmt := &Camt053Statement{
		StatementID:         "BENCH-STMT-100",
		AccountOtherID:      "NOSTRO-USD-BENCH",
		Currency:            "USD",
		CreationDateTime:    t0.Add(10 * time.Hour),
		OpeningBalanceMinor: openBal,
		ClosingBalanceMinor: openBal + netBooked,
		Entries:             entries,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sCopy := *stmt
		sCopy.StatementID = fmt.Sprintf("BENCH-STMT-%d", i)
		if _, err := desk.ReconcileNostroStatement(&sCopy, NostroReconcileOptions{PostSuspenseAdjustments: false}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSimulateIntradayLiquidityBCBS248(b *testing.B) {
	winStart := time.Date(2026, 11, 14, 8, 0, 0, 0, time.UTC)
	winEnd := time.Date(2026, 11, 14, 18, 0, 0, 0, time.UTC)
	events := make([]IntradayCashflowEvent, 240)
	for i := 0; i < len(events); i++ {
		dir := "DBIT"
		if i%2 == 1 {
			dir = "CRDT"
		}
		cpty := fmt.Sprintf("CPTY-%02d", i%8)
		events[i] = IntradayCashflowEvent{
			EventID:                    fmt.Sprintf("EV-%04d", i),
			Timestamp:                  winStart.Add(time.Duration((i*2)%580) * time.Minute),
			Currency:                   "USD",
			AmountMinor:                int64(250_000_00 + (i%17)*15_000_00),
			Direction:                  dir,
			CounterpartyID:             cpty,
			TimeSpecificObligationFlag: i%10 == 0 && dir == "DBIT",
			PvPProtected:               i%4 == 0,
		}
	}
	req := IntradayLiquidityRequest{
		Currency:                  "USD",
		WindowStart:               winStart,
		WindowEnd:                 winEnd,
		BucketMinutes:             1,
		OpeningNostroReserveMinor: 50_000_000_00,
		CommittedCreditLineMinor:  25_000_000_00,
		ReserveFloorMinor:         10_000_000_00,
		Events:                    events,
		Scenario: IntradayStressScenario{
			ScenarioID:             "BENCH-BCBS248",
			CreditLineHaircutBps:   2500,
			InboundDelayMinutes:    90,
			CounterpartyDefaultIDs: []string{"CPTY-03"},
			OutflowStressBps:       1000,
		},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SimulateIntradayLiquidity(req); err != nil {
			b.Fatal(err)
		}
	}
}
