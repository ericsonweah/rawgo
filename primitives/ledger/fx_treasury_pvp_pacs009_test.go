package ledger

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCurrencyMinorDigitsAndBankersFXConversion(t *testing.T) {
	minorDigitCases := []struct {
		ccy    string
		digits int
	}{
		{"JPY", 0},
		{"KRW", 0},
		{"USD", 2},
		{"EUR", 2},
		{"GBP", 2},
		{"CAD", 2},
		{"CHF", 2},
		{"AUD", 2},
		{"SGD", 2},
		{"BHD", 3},
		{"KWD", 3},
		{"JOD", 3},
	}
	for _, tc := range minorDigitCases {
		got, err := CurrencyMinorDigits(tc.ccy)
		if err != nil || got != tc.digits {
			t.Fatalf("CurrencyMinorDigits(%q) = (%d, %v), want (%d, nil)", tc.ccy, got, err, tc.digits)
		}
	}

	invalidCodes := []string{"", "US", "USDD", "XYZ", "123", "BTC", "$US"}
	for _, bad := range invalidCodes {
		if _, err := CurrencyMinorDigits(bad); !errors.Is(err, ErrUnsupportedCurrency) {
			t.Fatalf("CurrencyMinorDigits(%q) = %v, want ErrUnsupportedCurrency", bad, err)
		}
	}

	// 1. Exact IEEE-754 round-half-to-even (banker's rounding) across 2-decimal, 0-decimal, and 3-decimal pairs
	convCases := []struct {
		name       string
		sellMinor  int64
		sellCcy    string
		buyCcy     string
		rateScaled int64
		wantMinor  int64
	}{
		{
			name:       "EUR/USD standard 2-decimal fractional below half",
			sellMinor:  100_00,      // €100.00
			sellCcy:    "EUR",
			buyCcy:     "USD",
			rateScaled: 108_542_500, // 1.08542500 -> $108.5425 -> 10854 cents
			wantMinor:  108_54,
		},
		{
			name:       "EUR/USD exact half tie rounds down to EVEN cent (21708.5 -> 21708)",
			sellMinor:  200_00,      // €200.00
			sellCcy:    "EUR",
			buyCcy:     "USD",
			rateScaled: 108_542_500, // 20000 * 1.08542500 = 21708.50 cents (even -> 21708)
			wantMinor:  217_08,
		},
		{
			name:       "EUR/USD exact half tie rounds up to EVEN cent (21709.5 -> 21710)",
			sellMinor:  200_00,      // €200.00
			sellCcy:    "EUR",
			buyCcy:     "USD",
			rateScaled: 108_547_500, // 20000 * 1.08547500 = 21709.50 cents (odd -> 21710)
			wantMinor:  217_10,
		},
		{
			name:       "USD/JPY 2-to-0 decimal exact half tie to EVEN yen (15432.5 -> 15432)",
			sellMinor:  100_00,         // $100.00
			sellCcy:    "USD",
			buyCcy:     "JPY",
			rateScaled: 15_432_500_000, // 154.32500000 -> ¥15,432.5 -> ¥15,432
			wantMinor:  15_432,
		},
		{
			name:       "USD/JPY 2-to-0 decimal exact half tie to EVEN yen (15433.5 -> 15434)",
			sellMinor:  100_00,         // $100.00
			sellCcy:    "USD",
			buyCcy:     "JPY",
			rateScaled: 15_433_500_000, // 154.33500000 -> ¥15,433.5 -> ¥15,434
			wantMinor:  15_434,
		},
		{
			name:       "USD/KWD 2-to-3 decimal conversion",
			sellMinor:  1_000_00,   // $1,000.00
			sellCcy:    "USD",
			buyCcy:     "KWD",
			rateScaled: 30_750_000, // 0.30750000 -> 307.500 KWD (307,500 fils)
			wantMinor:  307_500,
		},
		{
			name:       "USD/KWD exact half-fils tie to EVEN (308.5 -> 308 fils)",
			sellMinor:  1_00,       // $1.00 (100 cents)
			sellCcy:    "USD",
			buyCcy:     "KWD",
			rateScaled: 30_850_000, // 0.30850000 -> 308.5 fils -> 308 (even)
			wantMinor:  308,
		},
		{
			name:       "USD/KWD exact half-fils tie to EVEN (307.5 -> 308 fils)",
			sellMinor:  1_00,       // $1.00 (100 cents)
			sellCcy:    "USD",
			buyCcy:     "KWD",
			rateScaled: 30_750_000, // 0.30750000 -> 307.5 fils -> 308 (even)
			wantMinor:  308,
		},
		{
			name:       "Institutional $500,000,000.00 USD -> JPY notional without int64 intermediate overflow",
			sellMinor:  500_000_000_00, // $500,000,000.00 = 50,000,000,000 cents (5e10 * 1.54325e10 = 7.716e20 > MaxInt64!)
			sellCcy:    "USD",
			buyCcy:     "JPY",
			rateScaled: 15_432_500_000, // 154.32500000 JPY/USD
			wantMinor:  77_162_500_000, // ¥77,162,500,000
		},
		{
			name:       "Institutional $500,000,000.00 USD -> EUR notional",
			sellMinor:  500_000_000_00, // $500,000,000.00
			sellCcy:    "USD",
			buyCcy:     "EUR",
			rateScaled: 92_129_815,     // 0.92129815 EUR/USD -> €460,649,075.00
			wantMinor:  460_649_075_00,
		},
		{
			name:       "Institutional $500,000,000.00 USD -> KWD notional",
			sellMinor:  500_000_000_00, // $500,000,000.00
			sellCcy:    "USD",
			buyCcy:     "KWD",
			rateScaled: 30_745_000,     // 0.30745000 KWD/USD -> 153,725,000.000 KWD
			wantMinor:  153_725_000_000,
		},
		{
			name:       "Symmetric negative position banker's rounding (-21709.5 -> -21710)",
			sellMinor:  -200_00,
			sellCcy:    "EUR",
			buyCcy:     "USD",
			rateScaled: 108_547_500,
			wantMinor:  -217_10,
		},
		{
			name:       "Zero amount returns exact zero",
			sellMinor:  0,
			sellCcy:    "USD",
			buyCcy:     "EUR",
			rateScaled: 92_000_000,
			wantMinor:  0,
		},
	}

	for _, tc := range convCases {
		got, err := ConvertMinorUnitsBankers(tc.sellMinor, tc.sellCcy, tc.buyCcy, tc.rateScaled)
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", tc.name, err)
		}
		if got != tc.wantMinor {
			t.Fatalf("%s: ConvertMinorUnitsBankers(%d, %q, %q, %d) = %d, want %d",
				tc.name, tc.sellMinor, tc.sellCcy, tc.buyCcy, tc.rateScaled, got, tc.wantMinor)
		}
	}

	// Reject non-positive FX rates and output int64 overflow
	if _, err := ConvertMinorUnitsBankers(100_00, "USD", "EUR", 0); !errors.Is(err, ErrInvalidFXRate) {
		t.Fatalf("expected ErrInvalidFXRate on zero rate, got %v", err)
	}
	if _, err := ConvertMinorUnitsBankers(100_00, "USD", "EUR", -100_000_000); !errors.Is(err, ErrInvalidFXRate) {
		t.Fatalf("expected ErrInvalidFXRate on negative rate, got %v", err)
	}
	if _, err := ConvertMinorUnitsBankers(math.MaxInt64, "JPY", "KWD", 1_000*FXRateScale); !errors.Is(err, ErrArithmeticOverflow) {
		t.Fatalf("expected ErrArithmeticOverflow when converted result exceeds int64, got %v", err)
	}
}

func TestISO20022Pacs009EncodeParseAndValidation(t *testing.T) {
	tCre := time.Date(2026, 11, 14, 13, 30, 0, 0, time.UTC)
	uetr1 := DeterministicUETR("pacs009-eur-1")
	uetr2 := DeterministicUETR("pacs009-eur-2")

	// 1. Homogeneous EUR COVE batch (2 decimals -> "125000.00" + "75000.50" = "200000.50")
	eurMsg := ISO20022Pacs009Message{
		MsgID:               "PACS009-EUR-BATCH-01",
		CreationDateTime:    tCre,
		SettlementDate:      "2026-11-14",
		SettlementMethod:    "COVE",
		ClearingSystem:      "TGT",
		InstructingAgentBIC: "CHASUS33",
		InstructedAgentBIC:  "DEUTDEFF",
		Transactions: []ISO20022Pacs009Tx{
			{
				InstructionID:              "INSTR-009-1",
				EndToEndID:                 "E2E-009-1",
				TxID:                       "TX-009-1",
				UETR:                       uetr1,
				AmountMinor:                125_000_00,
				Currency:                   "EUR",
				DebtorFIBIC:                "CHASUS33",
				DebtorFIName:               "JPMorgan Chase Bank NA",
				CreditorFIBIC:              "DEUTDEFF",
				CreditorFIName:             "Deutsche Bank AG",
				DebtorAccountIBAN:          "DE89370400440532013000",
				CreditorAccountIBAN:        "FR7630006000011234567890189",
				UnderlyingCustomerDebtor:   "Apex Global Treasury Corp",
				UnderlyingCustomerCreditor: "Rheinmetall Industrial GmbH",
				RemittanceInfo:             "Cover settlement ref FX-9901",
			},
			{
				InstructionID:  "INSTR-009-2",
				EndToEndID:     "E2E-009-2",
				TxID:           "TX-009-2",
				UETR:           uetr2,
				AmountMinor:    75_000_50,
				Currency:       "EUR",
				DebtorFIBIC:    "CHASUS33",
				DebtorFIName:   "JPMorgan Chase Bank NA",
				CreditorFIBIC:  "BNPAFRPP",
				CreditorFIName: "BNP Paribas SA",
				RemittanceInfo: "Liquidity sweep leg 2",
			},
		},
	}

	eurXML, err := EncodeISO20022Pacs009(eurMsg)
	if err != nil {
		t.Fatalf("EncodeISO20022Pacs009 EUR failed: %v", err)
	}
	xmlStr := string(eurXML)
	if !strings.Contains(xmlStr, `xmlns="urn:iso:std:iso:20022:tech:xsd:pacs.009.001.08"`) ||
		!strings.Contains(xmlStr, `<FICdtTrf>`) ||
		!strings.Contains(xmlStr, `<IntrBkSttlmAmt Ccy="EUR">125000.00</IntrBkSttlmAmt>`) ||
		!strings.Contains(xmlStr, `<TtlIntrBkSttlmAmt Ccy="EUR">200000.50</TtlIntrBkSttlmAmt>`) {
		t.Fatalf("unexpected canonical EUR pacs.009 XML:\n%s", xmlStr)
	}

	parsedEUR, err := ParseISO20022Pacs009(eurXML)
	if err != nil {
		t.Fatalf("ParseISO20022Pacs009 EUR failed: %v", err)
	}
	if parsedEUR.MsgID != eurMsg.MsgID ||
		parsedEUR.SettlementMethod != "COVE" ||
		parsedEUR.ClearingSystem != "TGT" ||
		parsedEUR.InstructingAgentBIC != "CHASUS33" ||
		parsedEUR.InstructedAgentBIC != "DEUTDEFF" ||
		len(parsedEUR.Transactions) != 2 {
		t.Fatalf("parsed EUR header mismatch: %+v", parsedEUR)
	}
	if parsedEUR.Transactions[0].AmountMinor != 125_000_00 ||
		parsedEUR.Transactions[0].UnderlyingCustomerDebtor != "Apex Global Treasury Corp" ||
		parsedEUR.Transactions[0].CreditorAccountIBAN != "FR7630006000011234567890189" {
		t.Fatalf("parsed EUR tx[0] mismatch: %+v", parsedEUR.Transactions[0])
	}

	// 2. JPY 0-decimal formatting ("15000000") & KWD 3-decimal formatting ("500.250")
	jpyXML, err := EncodeISO20022Pacs009(ISO20022Pacs009Message{
		MsgID:               "PACS009-JPY-01",
		CreationDateTime:    tCre,
		SettlementDate:      "2026-11-14",
		SettlementMethod:    "CLRG",
		ClearingSystem:      "BOJ",
		InstructingAgentBIC: "CHASUS33",
		InstructedAgentBIC:  "BOTKJPJT",
		Transactions: []ISO20022Pacs009Tx{{
			EndToEndID:    "E2E-JPY-1",
			UETR:          DeterministicUETR("pacs009-jpy-1"),
			AmountMinor:   15_000_000,
			Currency:      "JPY",
			DebtorFIBIC:   "CHASUS33",
			CreditorFIBIC: "BOTKJPJT",
		}},
	})
	if err != nil {
		t.Fatalf("EncodeISO20022Pacs009 JPY failed: %v", err)
	}
	if !strings.Contains(string(jpyXML), `<IntrBkSttlmAmt Ccy="JPY">15000000</IntrBkSttlmAmt>`) {
		t.Fatalf("expected 0-decimal JPY amount '15000000', got:\n%s", string(jpyXML))
	}
	if parsedJPY, err := ParseISO20022Pacs009(jpyXML); err != nil || parsedJPY.Transactions[0].AmountMinor != 15_000_000 {
		t.Fatalf("ParseISO20022Pacs009 JPY failed: msg=%+v err=%v", parsedJPY, err)
	}

	kwdXML, err := EncodeISO20022Pacs009(ISO20022Pacs009Message{
		MsgID:               "PACS009-KWD-01",
		CreationDateTime:    tCre,
		SettlementDate:      "2026-11-14",
		SettlementMethod:    "INDA",
		InstructingAgentBIC: "CHASUS33",
		InstructedAgentBIC:  "NBOKKWKW",
		Transactions: []ISO20022Pacs009Tx{{
			EndToEndID:    "E2E-KWD-1",
			UETR:          DeterministicUETR("pacs009-kwd-1"),
			AmountMinor:   500_250, // 500.250 KWD
			Currency:      "KWD",
			DebtorFIBIC:   "CHASUS33",
			CreditorFIBIC: "NBOKKWKW",
		}},
	})
	if err != nil {
		t.Fatalf("EncodeISO20022Pacs009 KWD failed: %v", err)
	}
	if !strings.Contains(string(kwdXML), `<IntrBkSttlmAmt Ccy="KWD">500.250</IntrBkSttlmAmt>`) {
		t.Fatalf("expected 3-decimal KWD amount '500.250', got:\n%s", string(kwdXML))
	}
	if parsedKWD, err := ParseISO20022Pacs009(kwdXML); err != nil || parsedKWD.Transactions[0].AmountMinor != 500_250 {
		t.Fatalf("ParseISO20022Pacs009 KWD failed: msg=%+v err=%v", parsedKWD, err)
	}

	// 3. Rejections: Invalid BICFI, wrong decimal scale, duplicate UETR / EndToEndID, tampered header total, wrong namespace
	if err := ValidateBICFI("badbic"); !errors.Is(err, ErrInvalidBIC) {
		t.Fatalf("expected ErrInvalidBIC from ValidateBICFI, got %v", err)
	}
	badBICMsg := eurMsg
	badBICMsg.InstructedAgentBIC = "1234DEFF"
	if _, err := EncodeISO20022Pacs009(badBICMsg); !errors.Is(err, ErrInvalidBIC) {
		t.Fatalf("expected ErrInvalidBIC on invalid InstructedAgentBIC, got %v", err)
	}

	// Wrong decimal scale for JPY ("15000000.00" instead of "15000000")
	badJPYScale := bytes.ReplaceAll(jpyXML, []byte(">15000000<"), []byte(">15000000.00<"))
	if _, err := ParseISO20022Pacs009(badJPYScale); !errors.Is(err, ErrInvalidISO20022) {
		t.Fatalf("expected ErrInvalidISO20022 on JPY decimal scale violation, got %v", err)
	}

	// Wrong decimal scale for KWD ("500.25" instead of "500.250")
	badKWDScale := bytes.ReplaceAll(kwdXML, []byte(">500.250<"), []byte(">500.25<"))
	if _, err := ParseISO20022Pacs009(badKWDScale); !errors.Is(err, ErrInvalidISO20022) {
		t.Fatalf("expected ErrInvalidISO20022 on KWD 2-decimal truncation, got %v", err)
	}

	// Wrong decimal scale for EUR ("125000.000" instead of "125000.00")
	badEURScale := bytes.Replace(eurXML, []byte(">125000.00<"), []byte(">125000.000<"), 1)
	if _, err := ParseISO20022Pacs009(badEURScale); !errors.Is(err, ErrInvalidISO20022) {
		t.Fatalf("expected ErrInvalidISO20022 on EUR 3-decimal scale violation, got %v", err)
	}

	// Duplicate UETR rejection
	dupUETRXML := bytes.Replace(eurXML, []byte(uetr2), []byte(uetr1), 1)
	if _, err := ParseISO20022Pacs009(dupUETRXML); !errors.Is(err, ErrInvalidISO20022) {
		t.Fatalf("expected ErrInvalidISO20022 on duplicate UETR, got %v", err)
	}

	// Duplicate EndToEndID rejection
	dupE2EXML := bytes.Replace(eurXML, []byte("E2E-009-2"), []byte("E2E-009-1"), 1)
	if _, err := ParseISO20022Pacs009(dupE2EXML); !errors.Is(err, ErrInvalidISO20022) {
		t.Fatalf("expected ErrInvalidISO20022 on duplicate EndToEndID, got %v", err)
	}

	// Tampered header TtlIntrBkSttlmAmt (+0.01 drift)
	tamperedTotal := bytes.Replace(eurXML, []byte(">200000.50<"), []byte(">200000.51<"), 1)
	if _, err := ParseISO20022Pacs009(tamperedTotal); !errors.Is(err, ErrInvalidISO20022) {
		t.Fatalf("expected ErrInvalidISO20022 on tampered TtlIntrBkSttlmAmt, got %v", err)
	}

	// Wrong XML namespace
	wrongNS := bytes.Replace(eurXML, []byte(ISO20022Pacs009Namespace), []byte(ISO20022Pacs008Namespace), 1)
	if _, err := ParseISO20022Pacs009(wrongNS); !errors.Is(err, ErrInvalidISO20022) {
		t.Fatalf("expected ErrInvalidISO20022 on wrong XML namespace, got %v", err)
	}
}

func assertFXDeskInvariants(t *testing.T, desk *FXTreasuryDesk, step string, asOf time.Time) FXTreasurySnapshot {
	t.Helper()
	snap := desk.Snapshot()
	if !snap.AllTrialBalancesOK {
		t.Fatalf("[%s] AllTrialBalancesOK == false: %+v", step, snap.Balances)
	}
	for ccy, bal := range snap.Balances {
		if !bal.TrialBalanceOK || bal.TotalDebitsMinor != bal.TotalCreditsMinor {
			t.Fatalf("[%s] %s TrialBalance broken: %+v", step, ccy, bal)
		}
		if bal.NostroPvPHoldMinor != 0 {
			t.Fatalf("[%s] %s leaked PvP hold %d", step, ccy, bal.NostroPvPHoldMinor)
		}
		sub := desk.SubLedger(ccy)
		if sub == nil {
			t.Fatalf("[%s] nil SubLedger(%s)", step, ccy)
		}
		bs, err := sub.BalanceSheet(ccy, asOf)
		if err != nil || !bs.Balanced {
			t.Fatalf("[%s] %s BalanceSheet unbalanced: %+v (err=%v)", step, ccy, bs, err)
		}
	}
	return snap
}

func TestFXTreasuryDeskAtomicPvPAndHerstattProtection(t *testing.T) {
	t0 := time.Date(2026, 11, 14, 14, 0, 0, 0, time.UTC)

	desk, err := NewFXTreasuryDesk(FXTreasuryConfig{
		DeskID:              "NYC-FX-G10",
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR", "GBP", "JPY", "KWD"},
		InstitutionBIC:      "CHASUS33",
		InstitutionName:     "JPMorgan Chase Bank NA",
	})
	if err != nil {
		t.Fatalf("NewFXTreasuryDesk failed: %v", err)
	}

	// Fund USD ($10,000,000.00) and EUR (€2,000,000.00) Nostro reserves
	if err := desk.FundNostro("USD", 10_000_000_00, "FUND-USD-01", t0); err != nil {
		t.Fatalf("FundNostro USD failed: %v", err)
	}
	if err := desk.FundNostro("EUR", 2_000_000_00, "FUND-EUR-01", t0); err != nil {
		t.Fatalf("FundNostro EUR failed: %v", err)
	}
	assertFXDeskInvariants(t, desk, "after-funding", t0.Add(time.Hour))

	// Create executable quote Q-EURUSD-01 (1 USD = 0.92130000 Bid / 0.92140000 Mid / 0.92150000 Ask EUR)
	quote1, err := desk.CreateQuote(FXQuote{
		QuoteID:       "Q-USDEUR-01",
		BaseCurrency:  "USD",
		QuoteCurrency: "EUR",
		BidScaled:     92_130_000,
		MidScaled:     92_140_000,
		AskScaled:     92_150_000,
		IssuedAt:      t0,
		ExpiresAt:     t0.Add(60 * time.Second),
	})
	if err != nil {
		t.Fatalf("CreateQuote Q-USDEUR-01 failed: %v", err)
	}
	if quote1.Consumed || quote1.SpreadBps <= 0 {
		t.Fatalf("unexpected initial quote state: %+v", quote1)
	}

	// 1. Slippage guard rejection (ExpectedBuyMinMinor > converted 921,300.00 EUR)
	_, err = desk.ExecutePvPSettlement(PvPSettlementRequest{
		SettlementID:        "PVP-SLIP-01",
		UETR:                DeterministicUETR("pvp-slippage-01"),
		QuoteID:             "Q-USDEUR-01",
		SellCurrency:        "USD",
		SellAmountMinor:     1_000_000_00,
		BuyCurrency:         "EUR",
		ExpectedBuyMinMinor: 925_000_00, // exceeds 921,300.00 EUR
		CounterpartyBIC:     "DEUTDEFF",
		CounterpartyName:    "Deutsche Bank AG",
		SettledAt:           t0.Add(5 * time.Second),
	})
	if !errors.Is(err, ErrFXSlippageExceeded) {
		t.Fatalf("expected ErrFXSlippageExceeded, got %v", err)
	}

	// 2. Expired quote rejection
	_, err = desk.CreateQuote(FXQuote{
		QuoteID:       "Q-EXPIRED-01",
		BaseCurrency:  "USD",
		QuoteCurrency: "EUR",
		BidScaled:     92_100_000,
		AskScaled:     92_120_000,
		IssuedAt:      t0,
		ExpiresAt:     t0.Add(5 * time.Second),
	})
	if err != nil {
		t.Fatalf("CreateQuote Q-EXPIRED-01 failed: %v", err)
	}
	_, err = desk.ExecutePvPSettlement(PvPSettlementRequest{
		SettlementID:        "PVP-EXP-01",
		UETR:                DeterministicUETR("pvp-expired-01"),
		QuoteID:             "Q-EXPIRED-01",
		SellCurrency:        "USD",
		SellAmountMinor:     500_000_00,
		BuyCurrency:         "EUR",
		ExpectedBuyMinMinor: 450_000_00,
		CounterpartyBIC:     "DEUTDEFF",
		CounterpartyName:    "Deutsche Bank AG",
		SettledAt:           t0.Add(10 * time.Second), // 5s past expiry
	})
	if !errors.Is(err, ErrFXQuoteExpired) {
		t.Fatalf("expected ErrFXQuoteExpired, got %v", err)
	}

	// 3. Insufficient Nostro liquidity guard ($25M > $10M USD Nostro)
	_, err = desk.ExecutePvPSettlement(PvPSettlementRequest{
		SettlementID:    "PVP-NOLIQ-01",
		UETR:            DeterministicUETR("pvp-noliq-01"),
		QuoteID:         "Q-USDEUR-01",
		SellCurrency:    "USD",
		SellAmountMinor: 25_000_000_00,
		BuyCurrency:     "EUR",
		CounterpartyBIC: "DEUTDEFF",
		SettledAt:       t0.Add(5 * time.Second),
	})
	if !errors.Is(err, ErrInsufficientNostroLiquidity) {
		t.Fatalf("expected ErrInsufficientNostroLiquidity, got %v", err)
	}

	// 4. Deterministic Herstatt / Counterparty Reject ("AC04"):
	// Stages dual-leg PvP hold, detects counterparty failure, releases both holds atomically!
	uetrAbort := DeterministicUETR("pvp-herstatt-ac04")
	abortReq := PvPSettlementRequest{
		SettlementID:           "PVP-ABORT-AC04",
		UETR:                   uetrAbort,
		QuoteID:                "Q-USDEUR-01",
		SellCurrency:           "USD",
		SellAmountMinor:        2_000_000_00, // $2,000,000.00
		BuyCurrency:            "EUR",
		ExpectedBuyMinMinor:    1_840_000_00,
		CounterpartyBIC:        "DEUTDEFF",
		CounterpartyName:       "Deutsche Bank AG",
		CounterpartyFailReason: "AC04",
		SettledAt:              t0.Add(10 * time.Second),
	}
	abortRes, err := desk.ExecutePvPSettlement(abortReq)
	if err != nil {
		t.Fatalf("ExecutePvPSettlement AC04 abort failed unexpectedly: %v", err)
	}
	if abortRes.Status != PvPStatusAborted ||
		abortRes.HerstattExposureMinor != 0 ||
		abortRes.IdempotentReplay ||
		len(abortRes.OutboundPacs009XML) != 0 ||
		len(abortRes.InboundPacs009XML) != 0 {
		t.Fatalf("unexpected aborted PvP result: %+v", abortRes)
	}

	snapAfterAbort := assertFXDeskInvariants(t, desk, "after-ac04-abort", t0.Add(time.Hour))
	if snapAfterAbort.AbortedPvPCount != 1 || snapAfterAbort.SettledPvPCount != 0 {
		t.Fatalf("expected AbortedPvPCount=1 SettledPvPCount=0, got %+v", snapAfterAbort)
	}
	if snapAfterAbort.Balances["USD"].NostroReserveMinor != 10_000_000_00 ||
		snapAfterAbort.Balances["EUR"].NostroReserveMinor != 2_000_000_00 {
		t.Fatalf("Nostro balances changed after Herstatt-safe abort: USD=%d EUR=%d",
			snapAfterAbort.Balances["USD"].NostroReserveMinor, snapAfterAbort.Balances["EUR"].NostroReserveMinor)
	}
	// Verify hold & release journal entries were auditable on SubLedger("USD")
	if _, ok := desk.SubLedger("USD").TransactionByID("pvp-hold-sell-" + uetrAbort); !ok {
		t.Fatalf("missing staged hold entry pvp-hold-sell-%s in USD subledger", uetrAbort)
	}
	if _, ok := desk.SubLedger("USD").TransactionByID("pvp-abort-sell-" + uetrAbort); !ok {
		t.Fatalf("missing hold release entry pvp-abort-sell-%s in USD subledger", uetrAbort)
	}
	// Verify quote Q-USDEUR-01 was released / unconsumed!
	qCheck, ok := desk.GetQuote("Q-USDEUR-01")
	if !ok || qCheck.Consumed {
		t.Fatalf("expected Q-USDEUR-01 to remain unconsumed after abort, got %+v", qCheck)
	}

	// 5. Atomic Dual-Leg PvP Settlement ("SETTLED") using the still-unconsumed Q-USDEUR-01
	uetrSettle := DeterministicUETR("pvp-settle-01")
	settleReq := PvPSettlementRequest{
		SettlementID:        "PVP-SETTLE-01",
		UETR:                uetrSettle,
		QuoteID:             "Q-USDEUR-01",
		SellCurrency:        "USD",
		SellAmountMinor:     2_000_000_00, // $2,000,000.00 -> €1,842,600.00 at 0.92130000
		BuyCurrency:         "EUR",
		ExpectedBuyMinMinor: 1_842_000_00,
		CounterpartyBIC:     "DEUTDEFF",
		CounterpartyName:    "Deutsche Bank AG",
		SettledAt:           t0.Add(15 * time.Second),
	}
	settleRes, err := desk.ExecutePvPSettlement(settleReq)
	if err != nil {
		t.Fatalf("ExecutePvPSettlement SETTLED failed: %v", err)
	}
	if settleRes.Status != PvPStatusSettled ||
		settleRes.BuyAmountMinor != 1_842_600_00 ||
		settleRes.HerstattExposureMinor != 0 ||
		settleRes.IdempotentReplay {
		t.Fatalf("unexpected settled PvP result: %+v", settleRes)
	}

	// Verify both outbound and inbound ISO 20022 pacs.009.001.08 XML documents parse cleanly
	outPacs, err := ParseISO20022Pacs009(settleRes.OutboundPacs009XML)
	if err != nil {
		t.Fatalf("outbound pacs.009 parse failed: %v", err)
	}
	inPacs, err := ParseISO20022Pacs009(settleRes.InboundPacs009XML)
	if err != nil {
		t.Fatalf("inbound pacs.009 parse failed: %v", err)
	}
	if outPacs.Transactions[0].UETR != uetrSettle ||
		outPacs.Transactions[0].Currency != "USD" ||
		outPacs.Transactions[0].AmountMinor != 2_000_000_00 ||
		inPacs.Transactions[0].UETR != uetrSettle ||
		inPacs.Transactions[0].Currency != "EUR" ||
		inPacs.Transactions[0].AmountMinor != 1_842_600_00 {
		t.Fatalf("pacs.009 leg mismatch: out=%+v in=%+v", outPacs.Transactions[0], inPacs.Transactions[0])
	}

	snapAfterSettle := assertFXDeskInvariants(t, desk, "after-settle-01", t0.Add(time.Hour))
	if snapAfterSettle.SettledPvPCount != 1 || snapAfterSettle.AbortedPvPCount != 1 {
		t.Fatalf("expected SettledPvPCount=1 AbortedPvPCount=1, got %+v", snapAfterSettle)
	}
	if snapAfterSettle.Balances["USD"].NostroReserveMinor != 8_000_000_00 ||
		snapAfterSettle.Balances["USD"].FXPositionMinor != -2_000_000_00 ||
		snapAfterSettle.Balances["EUR"].NostroReserveMinor != 3_842_600_00 ||
		snapAfterSettle.Balances["EUR"].FXPositionMinor != 1_842_600_00 {
		t.Fatalf("unexpected post-PvP balances: USD=%+v EUR=%+v",
			snapAfterSettle.Balances["USD"], snapAfterSettle.Balances["EUR"])
	}

	qConsumed, _ := desk.GetQuote("Q-USDEUR-01")
	if !qConsumed.Consumed {
		t.Fatalf("expected Q-USDEUR-01 to be marked Consumed=true")
	}

	// 6. UETR / SettlementID Idempotent Replay vs Conflict Detection
	replayReq := settleReq
	replayReq.SettledAt = t0.Add(45 * time.Second) // network retry after quote would even have progressed
	replayRes, err := desk.ExecutePvPSettlement(replayReq)
	if err != nil {
		t.Fatalf("idempotent UETR replay failed: %v", err)
	}
	if !replayRes.IdempotentReplay ||
		replayRes.BuyAmountMinor != settleRes.BuyAmountMinor ||
		!bytes.Equal(replayRes.OutboundPacs009XML, settleRes.OutboundPacs009XML) {
		t.Fatalf("idempotent replay mismatch: %+v", replayRes)
	}
	// Ensure no double debit occurred on replay
	if desk.Snapshot().Balances["USD"].NostroReserveMinor != 8_000_000_00 {
		t.Fatalf("idempotent replay double-debited USD Nostro!")
	}

	// Mutated amount with same UETR must fail with ErrPvPIdempotencyConflict
	mutatedReq := settleReq
	mutatedReq.SellAmountMinor = 2_000_000_01
	if _, err := desk.ExecutePvPSettlement(mutatedReq); !errors.Is(err, ErrPvPIdempotencyConflict) {
		t.Fatalf("expected ErrPvPIdempotencyConflict on mutated UETR payload, got %v", err)
	}

	// Reusing consumed quote with a new UETR must fail with ErrFXQuoteConsumed
	reuseQuoteReq := settleReq
	reuseQuoteReq.SettlementID = "PVP-REUSE-QUOTE"
	reuseQuoteReq.UETR = DeterministicUETR("pvp-reuse-quote")
	if _, err := desk.ExecutePvPSettlement(reuseQuoteReq); !errors.Is(err, ErrFXQuoteConsumed) {
		t.Fatalf("expected ErrFXQuoteConsumed on second use of consumed quote, got %v", err)
	}
}

func TestFXTreasuryRevaluePositionsMarkToMarket(t *testing.T) {
	t0 := time.Date(2026, 11, 14, 15, 0, 0, 0, time.UTC)

	desk, err := NewFXTreasuryDesk(FXTreasuryConfig{
		DeskID:              "LON-FX-MTM",
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR", "JPY", "KWD"},
		InstitutionBIC:      "CHASUS33",
		InstitutionName:     "JPMorgan Chase Bank NA",
	})
	if err != nil {
		t.Fatalf("NewFXTreasuryDesk failed: %v", err)
	}

	// Fund $20,000,000.00 USD Nostro
	if err := desk.FundNostro("USD", 20_000_000_00, "MTM-FUND-USD", t0); err != nil {
		t.Fatalf("FundNostro failed: %v", err)
	}

	// Trade 1: Buy €1,000,000.00 EUR for $1,080,000.00 USD (EUR/USD Ask = 1.08000000 -> inverse pair check!)
	if _, err := desk.CreateQuote(FXQuote{
		QuoteID:       "Q-MTM-EUR",
		BaseCurrency:  "EUR",
		QuoteCurrency: "USD",
		BidScaled:     107_980_000,
		MidScaled:     107_990_000,
		AskScaled:     108_000_000, // 1 EUR = 1.0800 USD
		IssuedAt:      t0,
		ExpiresAt:     t0.Add(time.Minute),
	}); err != nil {
		t.Fatalf("CreateQuote EUR failed: %v", err)
	}
	resEUR, err := desk.ExecutePvPSettlement(PvPSettlementRequest{
		SettlementID:    "MTM-PVP-EUR",
		UETR:            DeterministicUETR("mtm-pvp-eur"),
		QuoteID:         "Q-MTM-EUR",
		SellCurrency:    "USD",
		SellAmountMinor: 1_080_000_00,
		BuyCurrency:     "EUR",
		CounterpartyBIC: "DEUTDEFF",
		SettledAt:       t0.Add(5 * time.Second),
	})
	if err != nil || resEUR.BuyAmountMinor != 1_000_000_00 {
		t.Fatalf("EUR PvP failed: res=%+v err=%v", resEUR, err)
	}

	// Trade 2: Sell $1,000,000.00 USD -> Buy ¥150,000,000 JPY (USD/JPY Bid = 150.00000000)
	if _, err := desk.CreateQuote(FXQuote{
		QuoteID:       "Q-MTM-JPY",
		BaseCurrency:  "USD",
		QuoteCurrency: "JPY",
		BidScaled:     15_000_000_000, // 150.00 JPY/USD
		AskScaled:     15_002_000_000,
		IssuedAt:      t0,
		ExpiresAt:     t0.Add(time.Minute),
	}); err != nil {
		t.Fatalf("CreateQuote JPY failed: %v", err)
	}
	resJPY, err := desk.ExecutePvPSettlement(PvPSettlementRequest{
		SettlementID:    "MTM-PVP-JPY",
		UETR:            DeterministicUETR("mtm-pvp-jpy"),
		QuoteID:         "Q-MTM-JPY",
		SellCurrency:    "USD",
		SellAmountMinor: 1_000_000_00,
		BuyCurrency:     "JPY",
		CounterpartyBIC: "BOTKJPJT",
		SettledAt:       t0.Add(6 * time.Second),
	})
	if err != nil || resJPY.BuyAmountMinor != 150_000_000 {
		t.Fatalf("JPY PvP failed: res=%+v err=%v", resJPY, err)
	}

	// Trade 3: Sell $1,000,000.00 USD -> Buy 307,500.000 KWD (USD/KWD Bid = 0.30750000)
	if _, err := desk.CreateQuote(FXQuote{
		QuoteID:       "Q-MTM-KWD",
		BaseCurrency:  "USD",
		QuoteCurrency: "KWD",
		BidScaled:     30_750_000,
		AskScaled:     30_760_000,
		IssuedAt:      t0,
		ExpiresAt:     t0.Add(time.Minute),
	}); err != nil {
		t.Fatalf("CreateQuote KWD failed: %v", err)
	}
	resKWD, err := desk.ExecutePvPSettlement(PvPSettlementRequest{
		SettlementID:    "MTM-PVP-KWD",
		UETR:            DeterministicUETR("mtm-pvp-kwd"),
		QuoteID:         "Q-MTM-KWD",
		SellCurrency:    "USD",
		SellAmountMinor: 1_000_000_00,
		BuyCurrency:     "KWD",
		CounterpartyBIC: "NBOKKWKW",
		SettledAt:       t0.Add(7 * time.Second),
	})
	if err != nil || resKWD.BuyAmountMinor != 307_500_000 {
		t.Fatalf("KWD PvP failed: res=%+v err=%v", resKWD, err)
	}

	// Revalue after spot moves:
	// - EUR rallies 1.0800 -> 1.1050 USD/EUR: €1,000,000 = $1,105,000.00 (+$25,000.00 unrealized gain)
	// - JPY weakens to 0.00650000 USD/JPY: ¥150,000,000 = $975,000.00 (-$25,000.00 unrealized loss)
	// - KWD strengthens to 3.26000000 USD/KWD: 307,500.000 KWD = $1,002,450.00 (+$2,450.00 unrealized gain)
	rep, err := desk.RevaluePositions(map[string]int64{
		"EUR": 110_500_000, // 1.10500000 USD per EUR
		"JPY": 650_000,     // 0.00650000 USD per JPY
		"KWD": 326_000_000, // 3.26000000 USD per KWD
	}, t0.Add(5*time.Minute))
	if err != nil {
		t.Fatalf("RevaluePositions failed: %v", err)
	}

	eurLine := rep.ByCurrency["EUR"]
	if eurLine.NetPositionMinor != 1_000_000_00 ||
		eurLine.CostBasisReportingMinor != 1_080_000_00 ||
		eurLine.ReportingEquivalentMinor != 1_105_000_00 ||
		eurLine.UnrealizedPnLReportingMinor != 25_000_00 {
		t.Fatalf("EUR revaluation mismatch: %+v", eurLine)
	}

	jpyLine := rep.ByCurrency["JPY"]
	if jpyLine.NetPositionMinor != 150_000_000 ||
		jpyLine.CostBasisReportingMinor != 1_000_000_00 ||
		jpyLine.ReportingEquivalentMinor != 975_000_00 ||
		jpyLine.UnrealizedPnLReportingMinor != -25_000_00 {
		t.Fatalf("JPY revaluation mismatch: %+v", jpyLine)
	}

	kwdLine := rep.ByCurrency["KWD"]
	if kwdLine.NetPositionMinor != 307_500_000 ||
		kwdLine.CostBasisReportingMinor != 1_000_000_00 ||
		kwdLine.ReportingEquivalentMinor != 1_002_450_00 ||
		kwdLine.UnrealizedPnLReportingMinor != 2_450_00 {
		t.Fatalf("KWD revaluation mismatch: %+v", kwdLine)
	}

	// Net unrealized PnL across desk = +$25,000 - $25,000 + $2,450 = +$2,450.00 (+245,000 cents)
	// Total MTM Nostro across desk = $20,000,000.00 initial + $2,450.00 MTM gain = $20,002,450.00
	if rep.TotalCostBasisReportingMinor != 0 ||
		rep.TotalUnrealizedPnLReportingMinor != 2_450_00 ||
		rep.TotalNostroReportingMinor != 20_002_450_00 {
		t.Fatalf("aggregate revaluation mismatch: cost=%d unreal=%d totalNostro=%d",
			rep.TotalCostBasisReportingMinor, rep.TotalUnrealizedPnLReportingMinor, rep.TotalNostroReportingMinor)
	}
	assertFXDeskInvariants(t, desk, "after-mtm-revaluation", t0.Add(time.Hour))
}

func TestFXTreasuryConcurrentPvPContention(t *testing.T) {
	t0 := time.Date(2026, 11, 14, 16, 0, 0, 0, time.UTC)
	desk, err := NewFXTreasuryDesk(FXTreasuryConfig{
		DeskID:              "CONC-FX-01",
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR", "JPY"},
		InstitutionBIC:      "CHASUS33",
		InstitutionName:     "JPMorgan Chase Bank NA",
	})
	if err != nil {
		t.Fatalf("NewFXTreasuryDesk failed: %v", err)
	}
	if err := desk.FundNostro("USD", 50_000_000_00, "CONC-FUND", t0); err != nil {
		t.Fatalf("FundNostro failed: %v", err)
	}
	if _, err := desk.CreateQuote(FXQuote{
		QuoteID:       "Q-RACE-SINGLE",
		BaseCurrency:  "USD",
		QuoteCurrency: "EUR",
		BidScaled:     92_000_000,
		AskScaled:     92_020_000,
		IssuedAt:      t0,
		ExpiresAt:     t0.Add(time.Minute),
	}); err != nil {
		t.Fatalf("CreateQuote failed: %v", err)
	}

	const workers = 16
	var settledWins atomic.Int32
	var consumedErrors atomic.Int32
	var wg sync.WaitGroup

	// 16 goroutines contend on the same single-use quote with distinct UETRs
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			res, err := desk.ExecutePvPSettlement(PvPSettlementRequest{
				SettlementID:    fmt.Sprintf("RACE-PVP-%d", idx),
				UETR:            DeterministicUETR(fmt.Sprintf("race-pvp-%d", idx)),
				QuoteID:         "Q-RACE-SINGLE",
				SellCurrency:    "USD",
				SellAmountMinor: 1_000_000_00,
				BuyCurrency:     "EUR",
				CounterpartyBIC: "DEUTDEFF",
				SettledAt:       t0.Add(time.Second),
			})
			if err == nil && res.Status == PvPStatusSettled {
				settledWins.Add(1)
			} else if errors.Is(err, ErrFXQuoteConsumed) {
				consumedErrors.Add(1)
			} else {
				t.Errorf("worker %d unexpected outcome: res=%+v err=%v", idx, res, err)
			}
			_ = desk.Snapshot()
		}(i)
	}
	wg.Wait()

	if settledWins.Load() != 1 || consumedErrors.Load() != workers-1 {
		t.Fatalf("expected 1 single-use quote winner and %d ErrFXQuoteConsumed, got wins=%d consumed=%d",
			workers-1, settledWins.Load(), consumedErrors.Load())
	}
	snap := assertFXDeskInvariants(t, desk, "after-concurrent-race", t0.Add(time.Hour))
	if snap.Balances["USD"].NostroReserveMinor != 49_000_000_00 ||
		snap.Balances["EUR"].NostroReserveMinor != 920_000_00 {
		t.Fatalf("unexpected balances after single-use quote race: %+v", snap.Balances)
	}
}

func TestPropertyBankersRoundingAndPvPConservation(t *testing.T) {
	currencies := []string{"USD", "EUR", "GBP", "CAD", "CHF", "AUD", "SGD", "JPY", "KRW", "BHD", "KWD", "JOD"}

	// Deterministic LCG PRNG for reproducible property testing without external packages
	seed := uint64(0x526177476f763034)
	nextU64 := func() uint64 {
		seed = seed*6364136223846793005 + 1442695040888963407
		return seed
	}

	// Property 1: Identity (rate == FXRateScale on same currency), Odd Symmetry f(-x) == -f(x), and Monotonicity x1 <= x2 => f(x1) <= f(x2)
	for i := 0; i < 250; i++ {
		c1 := currencies[int(nextU64()%uint64(len(currencies)))]
		c2 := currencies[int(nextU64()%uint64(len(currencies)))]
		amt1 := int64(nextU64()%60_000_000_000) + 1 // up to 60 billion minor units ($600M+)
		amt2 := amt1 + int64(nextU64()%1_000_000)
		rate := int64(nextU64()%(200*uint64(FXRateScale))) + 10_000 // (0.0001 .. 200.0000)

		idOut, err := ConvertMinorUnitsBankers(amt1, c1, c1, FXRateScale)
		if err != nil || idOut != amt1 {
			t.Fatalf("identity property failed for %s amt=%d: got (%d, %v)", c1, amt1, idOut, err)
		}

		pos1, err := ConvertMinorUnitsBankers(amt1, c1, c2, rate)
		if err != nil {
			t.Fatalf("ConvertMinorUnitsBankers pos1 failed: %v", err)
		}
		neg1, err := ConvertMinorUnitsBankers(-amt1, c1, c2, rate)
		if err != nil || neg1 != -pos1 {
			t.Fatalf("odd symmetry failed: f(%d)=%d, f(%d)=%d (err=%v)", amt1, pos1, -amt1, neg1, err)
		}

		pos2, err := ConvertMinorUnitsBankers(amt2, c1, c2, rate)
		if err != nil || pos2 < pos1 {
			t.Fatalf("monotonicity failed for %s->%s rate=%d: f(%d)=%d > f(%d)=%d",
				c1, c2, rate, amt1, pos1, amt2, pos2)
		}
	}

	// Property 2: Multi-step randomized PvP settlements, aborts, position closes, and MTM accounting identity
	t0 := time.Date(2026, 11, 14, 17, 0, 0, 0, time.UTC)
	deskCurrencies := []string{"USD", "EUR", "GBP", "JPY", "KWD"}
	desk, err := NewFXTreasuryDesk(FXTreasuryConfig{
		DeskID:              "PROP-FX-DESK",
		ReportingCurrency:   "USD",
		SupportedCurrencies: deskCurrencies,
		InstitutionBIC:      "CHASUS33",
		InstitutionName:     "JPMorgan Chase Bank NA",
	})
	if err != nil {
		t.Fatalf("NewFXTreasuryDesk failed: %v", err)
	}
	const initialUSD = int64(100_000_000_00) // $100,000,000.00
	if err := desk.FundNostro("USD", initialUSD, "PROP-INIT-USD", t0); err != nil {
		t.Fatalf("FundNostro failed: %v", err)
	}

	foreignCcys := []string{"EUR", "GBP", "JPY", "KWD"}
	usdPerUnitRates := map[string]int64{
		"EUR": 108_500_000, // 1.0850 USD/EUR
		"GBP": 127_200_000, // 1.2720 USD/GBP
		"JPY": 655_000,     // 0.006550 USD/JPY
		"KWD": 325_500_000, // 3.2550 USD/KWD
	}

	for step := 1; step <= 40; step++ {
		fCcy := foreignCcys[int(nextU64()%uint64(len(foreignCcys)))]
		baseMid := usdPerUnitRates[fCcy]
		jitter := int64(nextU64()%20_000) - 10_000
		mid := baseMid + jitter
		if mid < 100_000 {
			mid = baseMid
		}
		qID := fmt.Sprintf("PROP-Q-%d", step)
		_, err := desk.CreateQuote(FXQuote{
			QuoteID:       qID,
			BaseCurrency:  fCcy,
			QuoteCurrency: "USD",
			MidScaled:     mid,
			SpreadBps:     4,
			IssuedAt:      t0,
			ExpiresAt:     t0.Add(time.Hour),
		})
		if err != nil {
			t.Fatalf("step %d CreateQuote failed: %v", step, err)
		}

		failReason := ""
		if step%4 == 0 {
			failReason = "AC04"
		}

		// Alternate buying foreign currency vs selling part of accumulated foreign currency back to USD
		fBal := desk.Snapshot().Balances[fCcy].NostroReserveMinor
		sellCur := "USD"
		buyCur := fCcy
		sellAmt := int64(250_000_00) + int64(nextU64()%500_000_00)
		if fBal > 0 && step%3 == 0 {
			sellCur = fCcy
			buyCur = "USD"
			sellAmt = fBal / 2
			if sellAmt <= 0 {
				sellAmt = fBal
			}
		}

		uetr := DeterministicUETR(fmt.Sprintf("prop-uetr-%d", step))
		req := PvPSettlementRequest{
			SettlementID:           fmt.Sprintf("PROP-S-%d", step),
			UETR:                   uetr,
			QuoteID:                qID,
			SellCurrency:           sellCur,
			SellAmountMinor:        sellAmt,
			BuyCurrency:            buyCur,
			CounterpartyBIC:        "DEUTDEFF",
			CounterpartyName:       "Deutsche Bank AG",
			CounterpartyFailReason: failReason,
			SettledAt:              t0.Add(time.Duration(step) * time.Second),
		}
		res, err := desk.ExecutePvPSettlement(req)
		if err != nil {
			t.Fatalf("step %d ExecutePvPSettlement failed: %v", step, err)
		}
		if res.HerstattExposureMinor != 0 {
			t.Fatalf("step %d non-zero HerstattExposureMinor=%d", step, res.HerstattExposureMinor)
		}

		// Replay every 5th step to verify UETR idempotency preserves invariants
		if step%5 == 0 {
			repRes, err := desk.ExecutePvPSettlement(req)
			if err != nil || !repRes.IdempotentReplay || repRes.Status != res.Status {
				t.Fatalf("step %d idempotent replay failed: res=%+v err=%v", step, repRes, err)
			}
		}

		assertFXDeskInvariants(t, desk, fmt.Sprintf("prop-step-%d", step), t0.Add(2*time.Hour))
	}

	// Revalue at shock MTM rates and verify exact portfolio capital identity:
	// TotalNostroReportingMinor == initialUSD + TotalRealizedPnLReportingMinor + TotalUnrealizedPnLReportingMinor
	mtmRep, err := desk.RevaluePositions(map[string]int64{
		"EUR": 111_250_000,
		"GBP": 129_800_000,
		"JPY": 670_000,
		"KWD": 328_000_000,
	}, t0.Add(time.Hour))
	if err != nil {
		t.Fatalf("property RevaluePositions failed: %v", err)
	}
	expectedTotalNostroUSD := initialUSD + mtmRep.TotalRealizedPnLReportingMinor + mtmRep.TotalUnrealizedPnLReportingMinor
	if mtmRep.TotalNostroReportingMinor != expectedTotalNostroUSD {
		t.Fatalf("MTM capital identity drift: TotalNostroReporting=%d != initialUSD(%d) + realized(%d) + unrealized(%d) = %d",
			mtmRep.TotalNostroReportingMinor, initialUSD,
			mtmRep.TotalRealizedPnLReportingMinor, mtmRep.TotalUnrealizedPnLReportingMinor,
			expectedTotalNostroUSD)
	}
}

func BenchmarkEncodeParsePacs009(b *testing.B) {
	tCre := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	msg := ISO20022Pacs009Message{
		MsgID:               "BENCH-PACS009-01",
		CreationDateTime:    tCre,
		SettlementDate:      "2026-11-14",
		SettlementMethod:    "CLRG",
		ClearingSystem:      "CLS",
		InstructingAgentBIC: "CHASUS33",
		InstructedAgentBIC:  "DEUTDEFF",
		Transactions: []ISO20022Pacs009Tx{{
			InstructionID:  "INSTR-BENCH-1",
			EndToEndID:     "E2E-BENCH-1",
			TxID:           "TX-BENCH-1",
			UETR:           "550e8400-e29b-41d4-a716-446655440000",
			AmountMinor:    10_000_000_00,
			Currency:       "EUR",
			DebtorFIBIC:    "CHASUS33",
			DebtorFIName:   "JPMorgan Chase Bank NA",
			CreditorFIBIC:  "DEUTDEFF",
			CreditorFIName: "Deutsche Bank AG",
			RemittanceInfo: "CLS PvP Institutional Settlement",
		}},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		raw, err := EncodeISO20022Pacs009(msg)
		if err != nil {
			b.Fatal(err)
		}
		parsed, err := ParseISO20022Pacs009(raw)
		if err != nil || parsed.Transactions[0].AmountMinor != 10_000_000_00 {
			b.Fatalf("parse failed: %v", err)
		}
	}
}

func BenchmarkAtomicPvPFXSettlement(b *testing.B) {
	t0 := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	desk, err := NewFXTreasuryDesk(FXTreasuryConfig{
		DeskID:              "BENCH-FX-DESK",
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR"},
		InstitutionBIC:      "CHASUS33",
		InstitutionName:     "JPMorgan Chase Bank NA",
	})
	if err != nil {
		b.Fatal(err)
	}
	if err := desk.FundNostro("USD", 1_000_000_000_000_00, "BENCH-FUND", t0); err != nil {
		b.Fatal(err)
	}

	uetrs := make([]string, b.N)
	quoteIDs := make([]string, b.N)
	settleIDs := make([]string, b.N)
	for i := 0; i < b.N; i++ {
		uetrs[i] = fmt.Sprintf("550e8400-e29b-41d4-a716-%012x", i+1)
		quoteIDs[i] = fmt.Sprintf("QB-%d", i+1)
		settleIDs[i] = fmt.Sprintf("SB-%d", i+1)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := desk.CreateQuote(FXQuote{
			QuoteID:       quoteIDs[i],
			BaseCurrency:  "USD",
			QuoteCurrency: "EUR",
			BidScaled:     92_140_000,
			MidScaled:     92_150_000,
			AskScaled:     92_160_000,
			IssuedAt:      t0,
			ExpiresAt:     t0.Add(time.Hour),
		}); err != nil {
			b.Fatal(err)
		}
		res, err := desk.ExecutePvPSettlement(PvPSettlementRequest{
			SettlementID:        settleIDs[i],
			UETR:                uetrs[i],
			QuoteID:             quoteIDs[i],
			SellCurrency:        "USD",
			SellAmountMinor:     100_00,
			BuyCurrency:         "EUR",
			ExpectedBuyMinMinor: 90_00,
			CounterpartyBIC:     "DEUTDEFF",
			CounterpartyName:    "Deutsche Bank AG",
			SettledAt:           t0.Add(time.Minute),
		})
		if err != nil || res.Status != PvPStatusSettled {
			b.Fatalf("PvP settlement failed at %d: %v", i, err)
		}
	}
}
