package ledger

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Ledger aliases Engine so standalone multi-currency subledgers, FX treasury desks,
// and accounting consumers compose directly over the core double-entry Chart-of-Accounts ledger.
type Ledger = Engine

// Account aliases AccountSpec for Chart-of-Accounts workflows.
type Account = AccountSpec

// NewLedger constructs a new double-entry Ledger (Engine).
func NewLedger() *Ledger {
	return NewEngine()
}

// ============================================================================
// 1. Multi-Currency Precision, Exact Integer FX Rates & Banker's Rounding
// ============================================================================

const (
	// FXRateScale is the fixed-point integer pip scale (10^8) for FX rates
	// (e.g., 1.08542500 -> 108_542_500).
	FXRateScale int64 = 100_000_000

	// ISO20022Pacs009Namespace is the canonical ISO 20022 FinancialInstitutionCreditTransferV08 XML namespace.
	ISO20022Pacs009Namespace = "urn:iso:std:iso:20022:tech:xsd:pacs.009.001.08"

	// PvPStatusSettled indicates both currency legs of an FX PvP settlement committed atomically.
	PvPStatusSettled = "SETTLED"
	// PvPStatusAborted indicates staged PvP holds were atomically released with zero Herstatt exposure.
	PvPStatusAborted = "ABORTED"
)

var (
	// ErrInvalidFXRate indicates a non-positive scaled integer FX rate.
	ErrInvalidFXRate = errors.New("ledger: invalid scaled integer FX rate (must be > 0)")
	// ErrInvalidFXQuote indicates malformed currencies, spread/bid/mid/ask ordering, or timestamps on an FXQuote.
	ErrInvalidFXQuote = errors.New("ledger: invalid FX quote")
	// ErrFXQuoteNotFound indicates the referenced QuoteID does not exist on FXTreasuryDesk.
	ErrFXQuoteNotFound = errors.New("ledger: FX quote not found")
	// ErrFXQuoteExpired indicates the FXQuote expired prior to settlement execution.
	ErrFXQuoteExpired = errors.New("ledger: FX quote has expired")
	// ErrFXQuoteConsumed indicates a single-use FXQuote has already been consumed by a prior PvP settlement.
	ErrFXQuoteConsumed = errors.New("ledger: FX quote has already been consumed")
	// ErrFXCurrencyPairMismatch indicates PvP settlement currencies do not match the referenced FXQuote pair.
	ErrFXCurrencyPairMismatch = errors.New("ledger: PvP settlement currencies do not match FX quote currency pair")
	// ErrFXSlippageExceeded indicates the converted buy-leg amount fell below ExpectedBuyMinMinor.
	ErrFXSlippageExceeded = errors.New("ledger: FX PvP buy amount below minimum expected threshold (slippage exceeded)")
	// ErrInsufficientNostroLiquidity indicates the sell-currency Nostro reserve lacks spendable liquidity.
	ErrInsufficientNostroLiquidity = errors.New("ledger: insufficient Nostro reserve liquidity for FX PvP sell leg")
	// ErrPvPIdempotencyConflict indicates a UETR or SettlementID was reused with mutated PvP parameters.
	ErrPvPIdempotencyConflict = errors.New("ledger: PvP UETR or SettlementID reused with conflicting parameters")
	// ErrInvalidFXTreasuryConfig indicates invalid BIC, currencies, or configuration in NewFXTreasuryDesk.
	ErrInvalidFXTreasuryConfig = errors.New("ledger: invalid FXTreasuryDesk configuration")
)

var (
	fxBigRateScale = big.NewInt(FXRateScale)
	fxBigTenPow    = [4]*big.Int{
		big.NewInt(1),
		big.NewInt(10),
		big.NewInt(100),
		big.NewInt(1000),
	}
	fxBigDenomBySellDigits = [4]*big.Int{
		big.NewInt(FXRateScale),
		big.NewInt(FXRateScale * 10),
		big.NewInt(FXRateScale * 100),
		big.NewInt(FXRateScale * 1000),
	}
)

func pow10Big(exp int) *big.Int {
	if exp >= 0 && exp < len(fxBigTenPow) {
		return fxBigTenPow[exp]
	}
	return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(exp)), nil)
}

func denomForSellScale(sellDigits int) *big.Int {
	if sellDigits >= 0 && sellDigits < len(fxBigDenomBySellDigits) {
		return fxBigDenomBySellDigits[sellDigits]
	}
	return new(big.Int).Mul(fxBigRateScale, pow10Big(sellDigits))
}

// CurrencyMinorDigits returns the ISO 4217 minor-unit decimal exponent for currency
// (e.g., 0 for JPY/KRW; 2 for USD/EUR/GBP/CAD/CHF/AUD/SGD; 3 for BHD/KWD/JOD),
// rejecting unsupported or malformed ISO 4217 codes with ErrUnsupportedCurrency.
func CurrencyMinorDigits(currency string) (int, error) {
	return CurrencyScale(currency)
}

// ConvertMinorUnitsBankers converts sellMinor (in sellCurrency minor units) into buyCurrency minor units
// at rateScaled (where 1 major unit of sellCurrency == rateScaled / FXRateScale major units of buyCurrency).
// Intermediate arithmetic uses math/big.Int ((sellMinor * rateScaled * 10^buyDigits) / (FXRateScale * 10^sellDigits))
// with exact IEEE-754 round-half-to-even (banker's rounding), avoiding both int64 overflow and float64 drift.
func ConvertMinorUnitsBankers(sellMinor int64, sellCurrency, buyCurrency string, rateScaled int64) (buyMinor int64, err error) {
	sellDigits, err := CurrencyMinorDigits(sellCurrency)
	if err != nil {
		return 0, err
	}
	buyDigits, err := CurrencyMinorDigits(buyCurrency)
	if err != nil {
		return 0, err
	}
	if rateScaled <= 0 {
		return 0, fmt.Errorf("%w: got %d", ErrInvalidFXRate, rateScaled)
	}
	if sellMinor == 0 {
		return 0, nil
	}

	// num = sellMinor * rateScaled * 10^buyDigits
	num := big.NewInt(sellMinor)
	num.Mul(num, big.NewInt(rateScaled))
	if buyDigits > 0 {
		num.Mul(num, pow10Big(buyDigits))
	}

	// den = FXRateScale * 10^sellDigits
	den := denomForSellScale(sellDigits)

	rounded := RoundBigQuoRem(num, den, RoundHalfEven)
	if !rounded.IsInt64() {
		return 0, ErrArithmeticOverflow
	}
	return rounded.Int64(), nil
}

// convertInverseMinorUnitsBankers converts sellMinor (in QuoteCurrency minor units) into BaseCurrency minor units
// where 1 major unit of BaseCurrency costs askScaled / FXRateScale major units of QuoteCurrency:
// buyMinor = round_half_even((sellMinor * FXRateScale * 10^buyDigits) / (askScaled * 10^sellDigits)).
func convertInverseMinorUnitsBankers(sellMinor int64, sellDigits, buyDigits int, askScaled int64) (int64, error) {
	if askScaled <= 0 {
		return 0, fmt.Errorf("%w: got %d", ErrInvalidFXRate, askScaled)
	}
	if sellMinor == 0 {
		return 0, nil
	}
	num := big.NewInt(sellMinor)
	num.Mul(num, fxBigRateScale)
	if buyDigits > 0 {
		num.Mul(num, pow10Big(buyDigits))
	}
	den := big.NewInt(askScaled)
	if sellDigits > 0 {
		den.Mul(den, pow10Big(sellDigits))
	}
	rounded := RoundBigQuoRem(num, den, RoundHalfEven)
	if !rounded.IsInt64() {
		return 0, ErrArithmeticOverflow
	}
	return rounded.Int64(), nil
}

// FXQuote represents a time-bounded, single-use institutional FX quote with scaled integer bid/mid/ask pips.
type FXQuote struct {
	QuoteID       string    `json:"quote_id"`
	BaseCurrency  string    `json:"base_currency"`
	QuoteCurrency string    `json:"quote_currency"`
	BidScaled     int64     `json:"bid_scaled"`
	MidScaled     int64     `json:"mid_scaled"`
	AskScaled     int64     `json:"ask_scaled"`
	SpreadBps     int64     `json:"spread_bps"`
	IssuedAt      time.Time `json:"issued_at"`
	ExpiresAt     time.Time `json:"expires_at"`
	Consumed      bool      `json:"consumed"`
}

func cloneFXQuote(q *FXQuote) *FXQuote {
	if q == nil {
		return nil
	}
	cp := *q
	return &cp
}

// ============================================================================
// 2. ISO 20022 pacs.009.001.08 Financial Institution Credit Transfer
// ============================================================================

// ISO20022Pacs009Tx represents one CreditTransferTransaction36 (<CdtTrfTxInf>) leg in an ISO 20022 pacs.009.001.08 message.
type ISO20022Pacs009Tx struct {
	InstructionID              string `json:"instruction_id,omitempty"`
	EndToEndID                 string `json:"end_to_end_id"`
	TxID                       string `json:"tx_id,omitempty"`
	UETR                       string `json:"uetr"`
	AmountMinor                int64  `json:"amount_minor"`
	Currency                   string `json:"currency"`
	DebtorFIBIC                string `json:"debtor_fi_bic"`
	DebtorFIName               string `json:"debtor_fi_name,omitempty"`
	CreditorFIBIC              string `json:"creditor_fi_bic"`
	CreditorFIName             string `json:"creditor_fi_name,omitempty"`
	DebtorAccountIBAN          string `json:"debtor_account_iban,omitempty"`
	CreditorAccountIBAN        string `json:"creditor_account_iban,omitempty"`
	UnderlyingCustomerDebtor   string `json:"underlying_customer_debtor,omitempty"`
	UnderlyingCustomerCreditor string `json:"underlying_customer_creditor,omitempty"`
	RemittanceInfo             string `json:"remittance_info,omitempty"`
}

// ISO20022Pacs009Message represents an ISO 20022 pacs.009.001.08 FinancialInstitutionCreditTransferV08 document.
type ISO20022Pacs009Message struct {
	MsgID               string              `json:"msg_id"`
	CreationDateTime    time.Time           `json:"creation_date_time"`
	SettlementDate      string              `json:"settlement_date"`
	SettlementMethod    string              `json:"settlement_method"` // "CLRG", "INDA", "INGA", "COVE"
	ClearingSystem      string              `json:"clearing_system,omitempty"`
	InstructingAgentBIC string              `json:"instructing_agent_bic"`
	InstructedAgentBIC  string              `json:"instructed_agent_bic"`
	Transactions        []ISO20022Pacs009Tx `json:"transactions"`
}

// ValidateBICFI strictly validates an 8- or 11-character ISO 9362 Financial Institution BIC.
func ValidateBICFI(bic string) error {
	return ValidateBIC(bic)
}

type xmlPacs009Document struct {
	XMLName  xml.Name       `xml:"Document"`
	Xmlns    string         `xml:"xmlns,attr"`
	FICdtTrf xmlPacs009Root `xml:"FICdtTrf"`
}

type xmlPacs009Root struct {
	GrpHdr      xmlPacs009GrpHdr      `xml:"GrpHdr"`
	CdtTrfTxInf []xmlPacs009CdtTrfTx  `xml:"CdtTrfTxInf"`
}

type xmlPacs009GrpHdr struct {
	MsgId             string                   `xml:"MsgId"`
	CreDtTm           string                   `xml:"CreDtTm"`
	NbOfTxs           string                   `xml:"NbOfTxs"`
	TtlIntrBkSttlmAmt *xmlActiveCurrencyAndAmt `xml:"TtlIntrBkSttlmAmt,omitempty"`
	IntrBkSttlmDt     string                   `xml:"IntrBkSttlmDt"`
	SttlmInf          xmlPacsSttlmInf          `xml:"SttlmInf"`
	InstgAgt          *xmlPacs009FIAgent       `xml:"InstgAgt,omitempty"`
	InstdAgt          *xmlPacs009FIAgent       `xml:"InstdAgt,omitempty"`
}

type xmlPacs009FinInstnID struct {
	BICFI string `xml:"BICFI"`
	Nm    string `xml:"Nm,omitempty"`
}

type xmlPacs009FIAgent struct {
	FinInstnId xmlPacs009FinInstnID `xml:"FinInstnId"`
}

type xmlPacs009PmtID struct {
	InstrId    string `xml:"InstrId,omitempty"`
	EndToEndId string `xml:"EndToEndId"`
	TxId       string `xml:"TxId,omitempty"`
	UETR       string `xml:"UETR"`
}

type xmlPacs009IBANAcctID struct {
	IBAN string `xml:"IBAN"`
}

type xmlPacs009IBANAcct struct {
	Id xmlPacs009IBANAcctID `xml:"Id"`
}

type xmlPacs009UndrlygCstmr struct {
	Dbtr   *xmlPain001Party  `xml:"Dbtr,omitempty"`
	Cdtr   *xmlPain001Party  `xml:"Cdtr,omitempty"`
	RmtInf *xmlPain001RmtInf `xml:"RmtInf,omitempty"`
}

type xmlPacs009CdtTrfTx struct {
	PmtId              xmlPacs009PmtID         `xml:"PmtId"`
	IntrBkSttlmAmt     xmlActiveCurrencyAndAmt `xml:"IntrBkSttlmAmt"`
	IntrBkSttlmDt      string                  `xml:"IntrBkSttlmDt,omitempty"`
	InstgAgt           *xmlPacs009FIAgent      `xml:"InstgAgt,omitempty"`
	InstdAgt           *xmlPacs009FIAgent      `xml:"InstdAgt,omitempty"`
	Dbtr               xmlPacs009FIAgent       `xml:"Dbtr"`
	DbtrAcct           *xmlPacs009IBANAcct     `xml:"DbtrAcct,omitempty"`
	Cdtr               xmlPacs009FIAgent       `xml:"Cdtr"`
	CdtrAcct           *xmlPacs009IBANAcct     `xml:"CdtrAcct,omitempty"`
	UndrlygCstmrCdtTrf *xmlPacs009UndrlygCstmr `xml:"UndrlygCstmrCdtTrf,omitempty"`
	RmtInf             *xmlPain001RmtInf       `xml:"RmtInf,omitempty"`
}

// parseStrictMinorAmountExactScale parses an unsigned ISO 20022 decimal string and strictly enforces
// that its fractional digit count matches CurrencyMinorDigits(currency) (0 decimals with no '.' for JPY;
// exact 2 decimals for USD/EUR; exact 3 decimals for KWD/BHD/JOD).
func parseStrictMinorAmountExactScale(raw string, currency string, fieldName string) (int64, error) {
	digits, err := CurrencyMinorDigits(currency)
	if err != nil {
		return 0, fmt.Errorf("%w: %s: %w", ErrInvalidISO20022, fieldName, err)
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, fmt.Errorf("%w: empty %s", ErrInvalidISO20022, fieldName)
	}
	if s[0] == '-' || s[0] == '+' {
		return 0, fmt.Errorf("%w: signed amount %q not allowed in %s", ErrInvalidISO20022, raw, fieldName)
	}

	dot := strings.IndexByte(s, '.')
	if digits == 0 {
		if dot >= 0 {
			return 0, fmt.Errorf("%w: %s (%q) must have 0 decimal places for %s",
				ErrInvalidISO20022, fieldName, raw, currency)
		}
	} else {
		if dot < 0 {
			return 0, fmt.Errorf("%w: %s (%q) must have exactly %d decimal places for %s",
				ErrInvalidISO20022, fieldName, raw, digits, currency)
		}
		frac := s[dot+1:]
		if strings.IndexByte(frac, '.') >= 0 || len(frac) != digits {
			return 0, fmt.Errorf("%w: %s (%q) fractional digits %d != %d required for %s",
				ErrInvalidISO20022, fieldName, raw, len(frac), digits, currency)
		}
	}

	minor, err := ParseMinorAmount(s, currency)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", fieldName, err)
	}
	if minor <= 0 {
		return 0, fmt.Errorf("%w: %s (%q) must be strictly > 0", ErrInvalidISO20022, fieldName, raw)
	}
	return minor, nil
}

// EncodeISO20022Pacs009 validates all BICFIs, UETRs, IBANs, settlement methods, and currency minor-unit scales,
// computes the exact header TtlIntrBkSttlmAmt when transactions share a homogeneous currency, and emits
// canonical ISO 20022 pacs.009.001.08 UTF-8 XML.
func EncodeISO20022Pacs009(msg ISO20022Pacs009Message) ([]byte, error) {
	msgID := strings.TrimSpace(msg.MsgID)
	if msgID == "" {
		return nil, fmt.Errorf("%w: pacs.009 GrpHdr.MsgId is required", ErrInvalidISO20022)
	}
	if len(msg.Transactions) == 0 {
		return nil, fmt.Errorf("%w: pacs.009 requires at least one CdtTrfTxInf transaction", ErrInvalidISO20022)
	}

	instgBIC := strings.TrimSpace(msg.InstructingAgentBIC)
	if err := ValidateBICFI(instgBIC); err != nil {
		return nil, fmt.Errorf("%w: InstructingAgentBIC: %w", ErrInvalidISO20022, err)
	}
	instdBIC := strings.TrimSpace(msg.InstructedAgentBIC)
	if err := ValidateBICFI(instdBIC); err != nil {
		return nil, fmt.Errorf("%w: InstructedAgentBIC: %w", ErrInvalidISO20022, err)
	}

	creTime := msg.CreationDateTime
	if creTime.IsZero() {
		creTime = time.Now().UTC()
	}
	sttlmDt := strings.TrimSpace(msg.SettlementDate)
	if sttlmDt == "" {
		sttlmDt = creTime.UTC().Format("2006-01-02")
	} else {
		var err error
		sttlmDt, err = parseISODateStrict(sttlmDt, "IntrBkSttlmDt")
		if err != nil {
			return nil, err
		}
	}

	clrSys := strings.ToUpper(strings.TrimSpace(msg.ClearingSystem))
	sttlmMtd := strings.ToUpper(strings.TrimSpace(msg.SettlementMethod))
	if sttlmMtd == "" {
		if clrSys != "" {
			sttlmMtd = "CLRG"
		} else {
			sttlmMtd = "INDA"
		}
	}
	if !isValidSettlementMethod(sttlmMtd) {
		return nil, fmt.Errorf("%w: unsupported pacs.009 SttlmMtd %q (expected CLRG, INDA, INGA, or COVE)",
			ErrInvalidISO20022, sttlmMtd)
	}

	seenE2E := make(map[string]struct{}, len(msg.Transactions))
	seenUETR := make(map[string]struct{}, len(msg.Transactions))
	xmlTxs := make([]xmlPacs009CdtTrfTx, 0, len(msg.Transactions))

	var firstCur string
	homogeneousCurrency := true
	var homogeneousTotalMinor int64

	for i, tx := range msg.Transactions {
		e2e := strings.TrimSpace(tx.EndToEndID)
		if e2e == "" {
			return nil, fmt.Errorf("%w: tx[%d] EndToEndId is required", ErrInvalidISO20022, i)
		}
		if _, dup := seenE2E[e2e]; dup {
			return nil, fmt.Errorf("%w: duplicate EndToEndId %q in pacs.009", ErrInvalidISO20022, e2e)
		}
		seenE2E[e2e] = struct{}{}

		uetr := strings.TrimSpace(tx.UETR)
		if err := ValidateUETR(uetr); err != nil {
			return nil, fmt.Errorf("%w: tx[%d]: %w", ErrInvalidISO20022, i, err)
		}
		if _, dup := seenUETR[uetr]; dup {
			return nil, fmt.Errorf("%w: duplicate UETR %s in pacs.009", ErrInvalidISO20022, uetr)
		}
		seenUETR[uetr] = struct{}{}

		cur := strings.ToUpper(strings.TrimSpace(tx.Currency))
		if _, err := CurrencyMinorDigits(cur); err != nil {
			return nil, fmt.Errorf("%w: tx[%d]: %w", ErrInvalidISO20022, i, err)
		}
		if tx.AmountMinor <= 0 {
			return nil, fmt.Errorf("%w: tx[%d] IntrBkSttlmAmt (%d) must be > 0", ErrInvalidISO20022, i, tx.AmountMinor)
		}
		amtStr, err := FormatMinorAmount(tx.AmountMinor, cur)
		if err != nil {
			return nil, err
		}

		if i == 0 {
			firstCur = cur
			homogeneousTotalMinor = tx.AmountMinor
		} else if cur != firstCur {
			homogeneousCurrency = false
		} else if homogeneousCurrency {
			nextTot, ok := safeAddInt64(homogeneousTotalMinor, tx.AmountMinor)
			if !ok {
				return nil, ErrArithmeticOverflow
			}
			homogeneousTotalMinor = nextTot
		}

		dbtrBIC := strings.TrimSpace(tx.DebtorFIBIC)
		if err := ValidateBICFI(dbtrBIC); err != nil {
			return nil, fmt.Errorf("%w: tx[%d].DebtorFIBIC: %w", ErrInvalidISO20022, i, err)
		}
		cdtrBIC := strings.TrimSpace(tx.CreditorFIBIC)
		if err := ValidateBICFI(cdtrBIC); err != nil {
			return nil, fmt.Errorf("%w: tx[%d].CreditorFIBIC: %w", ErrInvalidISO20022, i, err)
		}

		var dbtrAcct *xmlPacs009IBANAcct
		if rawIBAN := strings.TrimSpace(tx.DebtorAccountIBAN); rawIBAN != "" {
			normIBAN, err := normalizeIBANElectronic(rawIBAN)
			if err != nil {
				return nil, fmt.Errorf("%w: tx[%d].DebtorAccountIBAN: %w", ErrInvalidISO20022, i, err)
			}
			dbtrAcct = &xmlPacs009IBANAcct{Id: xmlPacs009IBANAcctID{IBAN: normIBAN}}
		}

		var cdtrAcct *xmlPacs009IBANAcct
		if rawIBAN := strings.TrimSpace(tx.CreditorAccountIBAN); rawIBAN != "" {
			normIBAN, err := normalizeIBANElectronic(rawIBAN)
			if err != nil {
				return nil, fmt.Errorf("%w: tx[%d].CreditorAccountIBAN: %w", ErrInvalidISO20022, i, err)
			}
			cdtrAcct = &xmlPacs009IBANAcct{Id: xmlPacs009IBANAcctID{IBAN: normIBAN}}
		}

		var undrlyg *xmlPacs009UndrlygCstmr
		uDbtr := strings.TrimSpace(tx.UnderlyingCustomerDebtor)
		uCdtr := strings.TrimSpace(tx.UnderlyingCustomerCreditor)
		if uDbtr != "" || uCdtr != "" {
			undrlyg = &xmlPacs009UndrlygCstmr{}
			if uDbtr != "" {
				undrlyg.Dbtr = &xmlPain001Party{Nm: uDbtr}
			}
			if uCdtr != "" {
				undrlyg.Cdtr = &xmlPain001Party{Nm: uCdtr}
			}
		}

		var rmt *xmlPain001RmtInf
		if r := strings.TrimSpace(tx.RemittanceInfo); r != "" {
			rmt = &xmlPain001RmtInf{Ustrd: r}
		}

		xmlTxs = append(xmlTxs, xmlPacs009CdtTrfTx{
			PmtId: xmlPacs009PmtID{
				InstrId:    strings.TrimSpace(tx.InstructionID),
				EndToEndId: e2e,
				TxId:       strings.TrimSpace(tx.TxID),
				UETR:       uetr,
			},
			IntrBkSttlmAmt: xmlActiveCurrencyAndAmt{
				Ccy:   cur,
				Value: amtStr,
			},
			IntrBkSttlmDt: sttlmDt,
			InstgAgt:      &xmlPacs009FIAgent{FinInstnId: xmlPacs009FinInstnID{BICFI: instgBIC}},
			InstdAgt:      &xmlPacs009FIAgent{FinInstnId: xmlPacs009FinInstnID{BICFI: instdBIC}},
			Dbtr: xmlPacs009FIAgent{
				FinInstnId: xmlPacs009FinInstnID{
					BICFI: dbtrBIC,
					Nm:    strings.TrimSpace(tx.DebtorFIName),
				},
			},
			DbtrAcct: dbtrAcct,
			Cdtr: xmlPacs009FIAgent{
				FinInstnId: xmlPacs009FinInstnID{
					BICFI: cdtrBIC,
					Nm:    strings.TrimSpace(tx.CreditorFIName),
				},
			},
			CdtrAcct:           cdtrAcct,
			UndrlygCstmrCdtTrf: undrlyg,
			RmtInf:             rmt,
		})
	}

	var hdrTotal *xmlActiveCurrencyAndAmt
	if homogeneousCurrency {
		totStr, err := FormatMinorAmount(homogeneousTotalMinor, firstCur)
		if err != nil {
			return nil, err
		}
		hdrTotal = &xmlActiveCurrencyAndAmt{
			Ccy:   firstCur,
			Value: totStr,
		}
	}

	var clrSysElem *xmlClrSysID
	if clrSys != "" {
		clrSysElem = &xmlClrSysID{Cd: clrSys}
	}

	doc := xmlPacs009Document{
		Xmlns: ISO20022Pacs009Namespace,
		FICdtTrf: xmlPacs009Root{
			GrpHdr: xmlPacs009GrpHdr{
				MsgId:             msgID,
				CreDtTm:           formatRFC3339UTC(creTime),
				NbOfTxs:           strconv.Itoa(len(xmlTxs)),
				TtlIntrBkSttlmAmt: hdrTotal,
				IntrBkSttlmDt:     sttlmDt,
				SttlmInf: xmlPacsSttlmInf{
					SttlmMtd: sttlmMtd,
					ClrSys:   clrSysElem,
				},
				InstgAgt: &xmlPacs009FIAgent{FinInstnId: xmlPacs009FinInstnID{BICFI: instgBIC}},
				InstdAgt: &xmlPacs009FIAgent{FinInstnId: xmlPacs009FinInstnID{BICFI: instdBIC}},
			},
			CdtTrfTxInf: xmlTxs,
		},
	}

	var buf bytes.Buffer
	buf.WriteString(xml.Header)
	enc := xml.NewEncoder(&buf)
	enc.Indent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ParseISO20022Pacs009 parses and strictly validates an ISO 20022 pacs.009.001.08 XML document,
// enforcing namespace, BICFI, RFC 4122 UUIDv4 UETR, exact ISO 4217 minor-unit decimal precision,
// homogeneous TtlIntrBkSttlmAmt conservation, and duplicate EndToEndID / UETR rejection.
func ParseISO20022Pacs009(xmlData []byte) (*ISO20022Pacs009Message, error) {
	var doc xmlPacs009Document
	if err := xml.Unmarshal(xmlData, &doc); err != nil {
		return nil, fmt.Errorf("%w: pacs.009 xml decode error: %v", ErrInvalidISO20022, err)
	}
	if doc.XMLName.Local != "Document" || doc.XMLName.Space != ISO20022Pacs009Namespace {
		return nil, fmt.Errorf("%w: unexpected pacs.009 namespace %q (expected %q)",
			ErrInvalidISO20022, doc.XMLName.Space, ISO20022Pacs009Namespace)
	}

	hdr := doc.FICdtTrf.GrpHdr
	msgID := strings.TrimSpace(hdr.MsgId)
	if msgID == "" {
		return nil, fmt.Errorf("%w: missing GrpHdr.MsgId", ErrInvalidISO20022)
	}
	creDt, err := parseRFC3339Strict(hdr.CreDtTm, "GrpHdr.CreDtTm")
	if err != nil {
		return nil, err
	}
	hdrCount, err := parseStrictPositiveCount(hdr.NbOfTxs, "GrpHdr.NbOfTxs")
	if err != nil {
		return nil, err
	}
	rawTxs := doc.FICdtTrf.CdtTrfTxInf
	if len(rawTxs) != hdrCount {
		return nil, fmt.Errorf("%w: GrpHdr.NbOfTxs (%d) != actual CdtTrfTxInf count (%d)",
			ErrInvalidISO20022, hdrCount, len(rawTxs))
	}

	sttlmDtRaw := strings.TrimSpace(hdr.IntrBkSttlmDt)
	if sttlmDtRaw == "" && len(rawTxs) > 0 {
		sttlmDtRaw = strings.TrimSpace(rawTxs[0].IntrBkSttlmDt)
	}
	sttlmDt, err := parseISODateStrict(sttlmDtRaw, "IntrBkSttlmDt")
	if err != nil {
		return nil, err
	}

	sttlmMtd := strings.ToUpper(strings.TrimSpace(hdr.SttlmInf.SttlmMtd))
	if !isValidSettlementMethod(sttlmMtd) {
		return nil, fmt.Errorf("%w: invalid GrpHdr.SttlmInf.SttlmMtd %q", ErrInvalidISO20022, hdr.SttlmInf.SttlmMtd)
	}
	var clrSys string
	if hdr.SttlmInf.ClrSys != nil {
		clrSys = strings.ToUpper(strings.TrimSpace(hdr.SttlmInf.ClrSys.Cd))
	}

	var instgBIC, instdBIC string
	if hdr.InstgAgt != nil {
		instgBIC = strings.TrimSpace(hdr.InstgAgt.FinInstnId.BICFI)
	}
	if instgBIC == "" && rawTxs[0].InstgAgt != nil {
		instgBIC = strings.TrimSpace(rawTxs[0].InstgAgt.FinInstnId.BICFI)
	}
	if err := ValidateBICFI(instgBIC); err != nil {
		return nil, fmt.Errorf("%w: GrpHdr.InstgAgt.BICFI: %w", ErrInvalidISO20022, err)
	}

	if hdr.InstdAgt != nil {
		instdBIC = strings.TrimSpace(hdr.InstdAgt.FinInstnId.BICFI)
	}
	if instdBIC == "" && rawTxs[0].InstdAgt != nil {
		instdBIC = strings.TrimSpace(rawTxs[0].InstdAgt.FinInstnId.BICFI)
	}
	if err := ValidateBICFI(instdBIC); err != nil {
		return nil, fmt.Errorf("%w: GrpHdr.InstdAgt.BICFI: %w", ErrInvalidISO20022, err)
	}

	seenE2E := make(map[string]struct{}, len(rawTxs))
	seenUETR := make(map[string]struct{}, len(rawTxs))
	parsedTxs := make([]ISO20022Pacs009Tx, 0, len(rawTxs))

	var firstCur string
	homogeneousCurrency := true
	var sumMinor int64

	for i, xtx := range rawTxs {
		e2e := strings.TrimSpace(xtx.PmtId.EndToEndId)
		if e2e == "" {
			return nil, fmt.Errorf("%w: tx[%d] missing EndToEndId", ErrInvalidISO20022, i)
		}
		if _, dup := seenE2E[e2e]; dup {
			return nil, fmt.Errorf("%w: duplicate EndToEndId %q in pacs.009", ErrInvalidISO20022, e2e)
		}
		seenE2E[e2e] = struct{}{}

		uetr := strings.TrimSpace(xtx.PmtId.UETR)
		if err := ValidateUETR(uetr); err != nil {
			return nil, fmt.Errorf("%w: tx[%d]: %w", ErrInvalidISO20022, i, err)
		}
		if _, dup := seenUETR[uetr]; dup {
			return nil, fmt.Errorf("%w: duplicate UETR %s in pacs.009", ErrInvalidISO20022, uetr)
		}
		seenUETR[uetr] = struct{}{}

		if xtx.InstgAgt != nil && strings.TrimSpace(xtx.InstgAgt.FinInstnId.BICFI) != "" {
			if err := ValidateBICFI(strings.TrimSpace(xtx.InstgAgt.FinInstnId.BICFI)); err != nil {
				return nil, fmt.Errorf("%w: tx[%d].InstgAgt.BICFI: %w", ErrInvalidISO20022, i, err)
			}
		}
		if xtx.InstdAgt != nil && strings.TrimSpace(xtx.InstdAgt.FinInstnId.BICFI) != "" {
			if err := ValidateBICFI(strings.TrimSpace(xtx.InstdAgt.FinInstnId.BICFI)); err != nil {
				return nil, fmt.Errorf("%w: tx[%d].InstdAgt.BICFI: %w", ErrInvalidISO20022, i, err)
			}
		}
		if txDt := strings.TrimSpace(xtx.IntrBkSttlmDt); txDt != "" {
			if _, err := parseISODateStrict(txDt, fmt.Sprintf("tx[%d].IntrBkSttlmDt", i)); err != nil {
				return nil, err
			}
		}

		cur := strings.ToUpper(strings.TrimSpace(xtx.IntrBkSttlmAmt.Ccy))
		amtMinor, err := parseStrictMinorAmountExactScale(
			xtx.IntrBkSttlmAmt.Value,
			cur,
			fmt.Sprintf("tx[%d].IntrBkSttlmAmt", i),
		)
		if err != nil {
			return nil, err
		}

		if i == 0 {
			firstCur = cur
			sumMinor = amtMinor
		} else if cur != firstCur {
			homogeneousCurrency = false
		} else if homogeneousCurrency {
			nextSum, ok := safeAddInt64(sumMinor, amtMinor)
			if !ok {
				return nil, ErrArithmeticOverflow
			}
			sumMinor = nextSum
		}

		dbtrBIC := strings.TrimSpace(xtx.Dbtr.FinInstnId.BICFI)
		if err := ValidateBICFI(dbtrBIC); err != nil {
			return nil, fmt.Errorf("%w: tx[%d].Dbtr.BICFI: %w", ErrInvalidISO20022, i, err)
		}
		cdtrBIC := strings.TrimSpace(xtx.Cdtr.FinInstnId.BICFI)
		if err := ValidateBICFI(cdtrBIC); err != nil {
			return nil, fmt.Errorf("%w: tx[%d].Cdtr.BICFI: %w", ErrInvalidISO20022, i, err)
		}

		var dbtrIBAN, cdtrIBAN string
		if xtx.DbtrAcct != nil {
			norm, err := normalizeIBANElectronic(xtx.DbtrAcct.Id.IBAN)
			if err != nil {
				return nil, fmt.Errorf("%w: tx[%d].DbtrAcct.IBAN: %w", ErrInvalidISO20022, i, err)
			}
			dbtrIBAN = norm
		}
		if xtx.CdtrAcct != nil {
			norm, err := normalizeIBANElectronic(xtx.CdtrAcct.Id.IBAN)
			if err != nil {
				return nil, fmt.Errorf("%w: tx[%d].CdtrAcct.IBAN: %w", ErrInvalidISO20022, i, err)
			}
			cdtrIBAN = norm
		}

		var uDbtr, uCdtr, rmt string
		if xtx.UndrlygCstmrCdtTrf != nil {
			if xtx.UndrlygCstmrCdtTrf.Dbtr != nil {
				uDbtr = strings.TrimSpace(xtx.UndrlygCstmrCdtTrf.Dbtr.Nm)
			}
			if xtx.UndrlygCstmrCdtTrf.Cdtr != nil {
				uCdtr = strings.TrimSpace(xtx.UndrlygCstmrCdtTrf.Cdtr.Nm)
			}
			if xtx.UndrlygCstmrCdtTrf.RmtInf != nil {
				rmt = strings.TrimSpace(xtx.UndrlygCstmrCdtTrf.RmtInf.Ustrd)
			}
		}
		if xtx.RmtInf != nil && strings.TrimSpace(xtx.RmtInf.Ustrd) != "" {
			rmt = strings.TrimSpace(xtx.RmtInf.Ustrd)
		}

		parsedTxs = append(parsedTxs, ISO20022Pacs009Tx{
			InstructionID:              strings.TrimSpace(xtx.PmtId.InstrId),
			EndToEndID:                 e2e,
			TxID:                       strings.TrimSpace(xtx.PmtId.TxId),
			UETR:                       uetr,
			AmountMinor:                amtMinor,
			Currency:                   cur,
			DebtorFIBIC:                dbtrBIC,
			DebtorFIName:               strings.TrimSpace(xtx.Dbtr.FinInstnId.Nm),
			CreditorFIBIC:              cdtrBIC,
			CreditorFIName:             strings.TrimSpace(xtx.Cdtr.FinInstnId.Nm),
			DebtorAccountIBAN:          dbtrIBAN,
			CreditorAccountIBAN:        cdtrIBAN,
			UnderlyingCustomerDebtor:   uDbtr,
			UnderlyingCustomerCreditor: uCdtr,
			RemittanceInfo:             rmt,
		})
	}

	if hdr.TtlIntrBkSttlmAmt != nil {
		if !homogeneousCurrency {
			return nil, fmt.Errorf("%w: GrpHdr.TtlIntrBkSttlmAmt cannot be set on multi-currency pacs.009 batch",
				ErrInvalidISO20022)
		}
		hdrCur := strings.ToUpper(strings.TrimSpace(hdr.TtlIntrBkSttlmAmt.Ccy))
		if hdrCur != firstCur {
			return nil, fmt.Errorf("%w: GrpHdr.TtlIntrBkSttlmAmt currency %s != transaction currency %s",
				ErrInvalidISO20022, hdrCur, firstCur)
		}
		hdrTotalMinor, err := parseStrictMinorAmountExactScale(
			hdr.TtlIntrBkSttlmAmt.Value,
			hdrCur,
			"GrpHdr.TtlIntrBkSttlmAmt",
		)
		if err != nil {
			return nil, err
		}
		if hdrTotalMinor != sumMinor {
			return nil, fmt.Errorf("%w: GrpHdr.TtlIntrBkSttlmAmt (%d) != sum of CdtTrfTxInf amounts (%d)",
				ErrInvalidISO20022, hdrTotalMinor, sumMinor)
		}
	}

	return &ISO20022Pacs009Message{
		MsgID:               msgID,
		CreationDateTime:    creDt,
		SettlementDate:      sttlmDt,
		SettlementMethod:    sttlmMtd,
		ClearingSystem:      clrSys,
		InstructingAgentBIC: instgBIC,
		InstructedAgentBIC:  instdBIC,
		Transactions:        parsedTxs,
	}, nil
}

// ============================================================================
// 3. Multi-Currency Nostro/Vostro FX Treasury & Atomic PvP Engine
// ============================================================================

// FXNostroReserveAccountID returns the canonical Chart-of-Accounts ID for a currency's Nostro Reserve asset account.
func FXNostroReserveAccountID(currency string) string {
	return "fx:" + strings.ToLower(strings.TrimSpace(currency)) + ":nostro_reserve"
}

// FXNostroPvPHoldAccountID returns the canonical Chart-of-Accounts ID for a currency's staged PvP hold asset account.
func FXNostroPvPHoldAccountID(currency string) string {
	return "fx:" + strings.ToLower(strings.TrimSpace(currency)) + ":nostro_pvp_hold"
}

// FXCounterpartyClearingAccountID returns the canonical Chart-of-Accounts ID for Nostro funding & PvP clearing liability.
func FXCounterpartyClearingAccountID(currency string) string {
	return "fx:" + strings.ToLower(strings.TrimSpace(currency)) + ":counterparty_clearing"
}

// FXPositionAccountID returns the canonical Chart-of-Accounts ID for a currency's FX Position equity account.
func FXPositionAccountID(currency string) string {
	return "fx:" + strings.ToLower(strings.TrimSpace(currency)) + ":fx_position"
}

// FXTreasuryConfig configures an isolated multi-currency Nostro/Vostro & PvP FXTreasuryDesk.
type FXTreasuryConfig struct {
	DeskID              string   `json:"desk_id"`
	ReportingCurrency   string   `json:"reporting_currency"`   // defaults to "USD"
	SupportedCurrencies []string `json:"supported_currencies"` // e.g., ["USD", "EUR", "GBP", "JPY"]
	InstitutionBIC      string   `json:"institution_bic"`
	InstitutionName     string   `json:"institution_name"`
}

// PvPSettlementRequest specifies an atomic Payment-versus-Payment dual-currency settlement instruction.
type PvPSettlementRequest struct {
	SettlementID           string    `json:"settlement_id"`
	UETR                   string    `json:"uetr"`
	QuoteID                string    `json:"quote_id"`
	SellCurrency           string    `json:"sell_currency"`
	SellAmountMinor        int64     `json:"sell_amount_minor"`
	BuyCurrency            string    `json:"buy_currency"`
	ExpectedBuyMinMinor    int64     `json:"expected_buy_min_minor"`
	CounterpartyBIC        string    `json:"counterparty_bic"`
	CounterpartyName       string    `json:"counterparty_name"`
	CounterpartyFailReason string    `json:"counterparty_fail_reason,omitempty"`
	SettledAt              time.Time `json:"settled_at,omitempty"`
}

// PvPSettlementResult reports the outcome of an atomic FX PvP settlement or deterministic Herstatt-safe abort.
type PvPSettlementResult struct {
	SettlementID          string `json:"settlement_id"`
	UETR                  string `json:"uetr"`
	Status                string `json:"status"` // "SETTLED" or "ABORTED"
	AbortReason           string `json:"abort_reason,omitempty"`
	SellCurrency          string `json:"sell_currency"`
	SellAmountMinor       int64  `json:"sell_amount_minor"`
	BuyCurrency           string `json:"buy_currency"`
	BuyAmountMinor        int64  `json:"buy_amount_minor"`
	RateScaled            int64  `json:"rate_scaled"`
	OutboundPacs009XML    []byte `json:"outbound_pacs009_xml,omitempty"`
	InboundPacs009XML     []byte `json:"inbound_pacs009_xml,omitempty"`
	HerstattExposureMinor int64  `json:"herstatt_exposure_minor"`
	IdempotentReplay      bool   `json:"idempotent_replay"`
}

func clonePvPResult(r *PvPSettlementResult, replay bool) *PvPSettlementResult {
	cp := *r
	if len(r.OutboundPacs009XML) > 0 {
		cp.OutboundPacs009XML = append([]byte(nil), r.OutboundPacs009XML...)
	}
	if len(r.InboundPacs009XML) > 0 {
		cp.InboundPacs009XML = append([]byte(nil), r.InboundPacs009XML...)
	}
	cp.IdempotentReplay = replay
	return &cp
}

type pvpIdempotencyEntry struct {
	fingerprint string
	settlement  string
	uetr        string
	result      *PvPSettlementResult
}

// FXPositionRevaluation reports mark-to-market valuation and unrealized/realized FX PnL for one currency book.
type FXPositionRevaluation struct {
	Currency                    string `json:"currency"`
	MinorDigits                 int    `json:"minor_digits"`
	RateToReportingScaled       int64  `json:"rate_to_reporting_scaled"`
	NostroBalanceMinor          int64  `json:"nostro_balance_minor"`
	NostroReportingMinor        int64  `json:"nostro_reporting_minor"`
	NetPositionMinor            int64  `json:"net_position_minor"`
	ReportingEquivalentMinor    int64  `json:"reporting_equivalent_minor"`
	CostBasisReportingMinor     int64  `json:"cost_basis_reporting_minor"`
	UnrealizedPnLReportingMinor int64  `json:"unrealized_pnl_reporting_minor"`
	RealizedPnLReportingMinor   int64  `json:"realized_pnl_reporting_minor"`
}

// FXRevaluationReport aggregates reporting-currency mark-to-market valuations across all currency books on FXTreasuryDesk.
type FXRevaluationReport struct {
	DeskID                         string                           `json:"desk_id"`
	ReportingCurrency              string                           `json:"reporting_currency"`
	RevaluedAt                     time.Time                        `json:"revalued_at"`
	Positions                      []FXPositionRevaluation          `json:"positions"`
	ByCurrency                     map[string]FXPositionRevaluation `json:"by_currency"`
	TotalNostroReportingMinor      int64                            `json:"total_nostro_reporting_minor"`
	TotalReportingEquivalentMinor  int64                            `json:"total_reporting_equivalent_minor"`
	TotalCostBasisReportingMinor   int64                            `json:"total_cost_basis_reporting_minor"`
	TotalUnrealizedPnLReportingMinor int64                          `json:"total_unrealized_pnl_reporting_minor"`
	TotalRealizedPnLReportingMinor int64                            `json:"total_realized_pnl_reporting_minor"`
}

// FXCurrencyBalance summarizes native minor-unit account balances and TrialBalance conservation for one currency subledger.
type FXCurrencyBalance struct {
	Currency                      string `json:"currency"`
	MinorDigits                   int    `json:"minor_digits"`
	NostroReserveMinor            int64  `json:"nostro_reserve_minor"`
	NostroPvPHoldMinor            int64  `json:"nostro_pvp_hold_minor"`
	CounterpartyClearingMinor     int64  `json:"counterparty_clearing_minor"`
	FXPositionMinor               int64  `json:"fx_position_minor"`
	CSAMarginPostedMinor          int64  `json:"csa_margin_posted_minor"`
	CSAMarginHeldMinor            int64  `json:"csa_margin_held_minor"`
	CSACustodyMinor               int64  `json:"csa_custody_minor"`
	SIMMCustodianPostedMinor      int64  `json:"simm_custodian_posted_minor"`
	SIMMPledgedReserveMinor       int64  `json:"simm_pledged_reserve_minor"`
	SIMMThirdPartyCustodyMinor    int64  `json:"simm_thirdparty_custody_minor"`
	SIMMSegregatedObligationMinor int64  `json:"simm_segregated_obligation_minor"`
	RecallClaimPendingMinor       int64  `json:"recall_claim_pending_minor"`
	RecallReturnFeeMinor          int64  `json:"recall_return_fee_minor"`
	CentralBankFacilityMinor      int64  `json:"central_bank_facility_minor"`
	IntradayRepoLiabilityMinor    int64  `json:"intraday_repo_liability_minor"`
	TotalDebitsMinor              int64  `json:"total_debits_minor"`
	TotalCreditsMinor             int64  `json:"total_credits_minor"`
	TrialBalanceOK                bool   `json:"trial_balance_ok"`
}

// FXTreasurySnapshot captures live Nostro/Hold/Position balances, PvP settlement counters, and TrialBalance health.
type FXTreasurySnapshot struct {
	DeskID              string                       `json:"desk_id"`
	ReportingCurrency   string                       `json:"reporting_currency"`
	InstitutionBIC      string                       `json:"institution_bic"`
	InstitutionName     string                       `json:"institution_name"`
	Balances            map[string]FXCurrencyBalance `json:"balances"`
	SettledPvPCount     int                          `json:"settled_pvp_count"`
	AbortedPvPCount     int                          `json:"aborted_pvp_count"`
	ActiveQuoteCount    int                          `json:"active_quote_count"`
	ConsumedQuoteCount  int                          `json:"consumed_quote_count"`
	AllTrialBalancesOK  bool                         `json:"all_trial_balances_ok"`
}

// FXTreasuryDesk coordinates isolated per-currency double-entry Ledgers, single-use FX quotes,
// atomic CLS-style Payment-versus-Payment (PvP) settlements with ISO 20022 pacs.009.001.08 messaging,
// multilateral FX netting compression, segregated ISDA/CSA & UMR/SIMM collateral accounting,
// ISO 20022 camt.056 / camt.029 payment recalls, and mark-to-market revaluation.
type FXTreasuryDesk struct {
	mu                       sync.RWMutex
	cfg                      FXTreasuryConfig
	currencies               []string
	subLedgers               map[string]*Ledger
	quotes                   map[string]*FXQuote
	byUETR                   map[string]*pvpIdempotencyEntry
	bySettlementID           map[string]*pvpIdempotencyEntry
	costBasisReporting       map[string]int64
	realizedPnLReport        map[string]int64
	reconciledStmts          map[string]*nostroReconcileIdemEntry
	reconciledNostroPostings map[string]map[string]string
	reconciledNostroClosing  map[string]int64
	hasReconciledNostro      map[string]bool
	camt054ByNotif           map[string]*camt054NotifIdemEntry
	camt054Entries           map[string]*camt054StoredEntry
	nettingRuns              map[string]*nettingSettlementIdemEntry
	csaAgreements            map[string]*CSAAgreement
	csaTransfers             map[string]*csaTransferIdemEntry
	csaBalances              map[string]int64
	csaAccountBuckets        map[string]map[string]int64
	umrAgreements            map[string]*UMRCustodianAgreement
	simmPositions            map[string]*SIMMCollateralPosition
	simmTransfers            map[string]*simmTransferIdemEntry
	simmAccountBuckets       map[string]map[string]int64
	wiresBySettlementID      map[string]*correspondentWireEntry
	wiresByUETR              map[string]*correspondentWireEntry
	recallsByID              map[string]*paymentRecallEntry
	activeRecallByUETR       map[string]string
	returnedWireUETRs        map[string]string
	recallOrder              []string
	pacs004ReturnsByID       map[string]*correspondentPacs004ReturnEntry
	pacs004ReturnOrder       []string
	returnedPrincipalByUETR  map[string]int64
	sweepPolicies            map[string]*LiquiditySweepPolicy
	sweepRuns                map[string]*liquiditySweepIdemEntry
	camt052Seq               map[string]int64
	fundSeq                  uint64
	custodyFundSeq           uint64
	settledPvPCount          int
	abortedPvPCount          int
}

// NewFXTreasuryDesk constructs an isolated per-currency double-entry FXTreasuryDesk and registers
// Nostro Reserve, Nostro PvP Hold, Client Clearing / Counterparty Payable, and FX Position accounts in every currency book.
func NewFXTreasuryDesk(cfg FXTreasuryConfig) (*FXTreasuryDesk, error) {
	deskID := strings.TrimSpace(cfg.DeskID)
	if deskID == "" {
		deskID = "FX-DESK-01"
	}
	repCur := strings.ToUpper(strings.TrimSpace(cfg.ReportingCurrency))
	if repCur == "" {
		repCur = "USD"
	}
	if _, err := CurrencyMinorDigits(repCur); err != nil {
		return nil, fmt.Errorf("%w: reporting_currency: %w", ErrInvalidFXTreasuryConfig, err)
	}

	instBIC := strings.TrimSpace(cfg.InstitutionBIC)
	if err := ValidateBICFI(instBIC); err != nil {
		return nil, fmt.Errorf("%w: institution_bic: %w", ErrInvalidFXTreasuryConfig, err)
	}
	instName := strings.TrimSpace(cfg.InstitutionName)
	if instName == "" {
		instName = instBIC
	}

	rawCurrencies := cfg.SupportedCurrencies
	if len(rawCurrencies) == 0 {
		rawCurrencies = []string{repCur, "EUR", "GBP", "JPY"}
	}

	seen := make(map[string]struct{}, len(rawCurrencies)+1)
	currencies := make([]string, 0, len(rawCurrencies)+1)
	addCur := func(raw string) error {
		c := strings.ToUpper(strings.TrimSpace(raw))
		if _, err := CurrencyMinorDigits(c); err != nil {
			return fmt.Errorf("%w: supported_currencies: %w", ErrInvalidFXTreasuryConfig, err)
		}
		if _, exists := seen[c]; !exists {
			seen[c] = struct{}{}
			currencies = append(currencies, c)
		}
		return nil
	}
	for _, rc := range rawCurrencies {
		if err := addCur(rc); err != nil {
			return nil, err
		}
	}
	if err := addCur(repCur); err != nil {
		return nil, err
	}
	if len(currencies) < 2 {
		return nil, fmt.Errorf("%w: at least 2 distinct supported currencies are required", ErrInvalidFXTreasuryConfig)
	}

	subLedgers := make(map[string]*Ledger, len(currencies))
	for _, ccy := range currencies {
		sub := NewLedger()
		specs := []AccountSpec{
			{
				ID:                 FXNostroReserveAccountID(ccy),
				Name:               ccy + " Nostro Reserve",
				Type:               AccountAsset,
				Currency:           ccy,
				EnforceNonNegative: true,
			},
			{
				ID:                 FXNostroPvPHoldAccountID(ccy),
				Name:               ccy + " Nostro PvP Hold",
				Type:               AccountAsset,
				Currency:           ccy,
				EnforceNonNegative: true,
			},
			{
				ID:                 FXCounterpartyClearingAccountID(ccy),
				Name:               ccy + " Client Clearing & Counterparty Payable",
				Type:               AccountLiability,
				Currency:           ccy,
				EnforceNonNegative: false,
			},
			{
				ID:                 FXPositionAccountID(ccy),
				Name:               ccy + " FX Position",
				Type:               AccountEquity,
				Currency:           ccy,
				EnforceNonNegative: false,
			},
			{
				ID:                 FXNostroSuspenseAccountID(ccy),
				Name:               ccy + " Nostro Reconciliation Suspense",
				Type:               AccountLiability,
				Currency:           ccy,
				EnforceNonNegative: false,
			},
			{
				ID:                 FXCorrespondentFeeAccountID(ccy),
				Name:               ccy + " Correspondent Bank Wire & Settlement Fees",
				Type:               AccountExpense,
				Currency:           ccy,
				EnforceNonNegative: false,
			},
			{
				ID:                 FXCorrespondentInterestAccountID(ccy),
				Name:               ccy + " Correspondent Nostro Interest Income",
				Type:               AccountRevenue,
				Currency:           ccy,
				EnforceNonNegative: false,
			},
			{
				ID:                 FXCSAMarginPostedAccountID(ccy),
				Name:               ccy + " Segregated CSA Variation Margin Posted",
				Type:               AccountAsset,
				Currency:           ccy,
				EnforceNonNegative: true,
			},
			{
				ID:                 FXCSAMarginHeldAccountID(ccy),
				Name:               ccy + " Segregated CSA Variation Margin Held",
				Type:               AccountLiability,
				Currency:           ccy,
				EnforceNonNegative: true,
			},
			{
				ID:                 FXCSACustodyAccountID(ccy),
				Name:               ccy + " Segregated CSA Securities Custody",
				Type:               AccountAsset,
				Currency:           ccy,
				EnforceNonNegative: true,
			},
			{
				ID:                 FXSIMMCustodianPostedAccountID(ccy),
				Name:               ccy + " Segregated UMR SIMM Custodian Posted IM",
				Type:               AccountAsset,
				Currency:           ccy,
				EnforceNonNegative: true,
			},
			{
				ID:                 FXSIMMPledgedNostroReserveAccountID(ccy),
				Name:               ccy + " Segregated UMR SIMM Pledged Nostro Reserve",
				Type:               AccountAsset,
				Currency:           ccy,
				EnforceNonNegative: true,
			},
			{
				ID:                 FXSIMMThirdPartyCustodyAccountID(ccy),
				Name:               ccy + " Segregated UMR SIMM Third-Party Custody Held IM",
				Type:               AccountAsset,
				Currency:           ccy,
				EnforceNonNegative: true,
			},
			{
				ID:                 FXSIMMSegregatedObligationAccountID(ccy),
				Name:               ccy + " Segregated UMR SIMM Custodian Return Obligation",
				Type:               AccountLiability,
				Currency:           ccy,
				EnforceNonNegative: true,
			},
			{
				ID:                 FXRecallClaimPendingAccountID(ccy),
				Name:               ccy + " Pending Payment Recall Claim Suspense",
				Type:               AccountAsset,
				Currency:           ccy,
				EnforceNonNegative: true,
			},
			{
				ID:                 FXRecallReturnFeeAccountID(ccy),
				Name:               ccy + " Payment Recall Correspondent Return Fee Expense",
				Type:               AccountExpense,
				Currency:           ccy,
				EnforceNonNegative: false,
			},
			{
				ID:                 FXCentralBankFacilityAccountID(ccy),
				Name:               ccy + " Central Bank Reserve Facility",
				Type:               AccountAsset,
				Currency:           ccy,
				EnforceNonNegative: true,
			},
			{
				ID:                 FXIntradayRepoLiabilityAccountID(ccy),
				Name:               ccy + " Intraday Central Bank Repo Facility Liability",
				Type:               AccountLiability,
				Currency:           ccy,
				EnforceNonNegative: true,
			},
		}
		for _, sp := range specs {
			if err := sub.RegisterAccount(sp); err != nil {
				return nil, err
			}
		}
		sub.SetAllowOverdraft(FXCounterpartyClearingAccountID(ccy), true)
		sub.SetAllowOverdraft(FXPositionAccountID(ccy), true)
		sub.SetAllowOverdraft(FXNostroSuspenseAccountID(ccy), true)
		sub.SetAllowOverdraft(FXCorrespondentFeeAccountID(ccy), true)
		sub.SetAllowOverdraft(FXCorrespondentInterestAccountID(ccy), true)
		sub.SetAllowOverdraft(FXRecallReturnFeeAccountID(ccy), true)
		subLedgers[ccy] = sub
	}

	normCfg := FXTreasuryConfig{
		DeskID:              deskID,
		ReportingCurrency:   repCur,
		SupportedCurrencies: append([]string(nil), currencies...),
		InstitutionBIC:      instBIC,
		InstitutionName:     instName,
	}

	return &FXTreasuryDesk{
		cfg:                      normCfg,
		currencies:               currencies,
		subLedgers:               subLedgers,
		quotes:                   make(map[string]*FXQuote),
		byUETR:                   make(map[string]*pvpIdempotencyEntry),
		bySettlementID:           make(map[string]*pvpIdempotencyEntry),
		costBasisReporting:       make(map[string]int64, len(currencies)),
		realizedPnLReport:        make(map[string]int64, len(currencies)),
		reconciledStmts:          make(map[string]*nostroReconcileIdemEntry),
		reconciledNostroPostings: make(map[string]map[string]string, len(currencies)),
		reconciledNostroClosing:  make(map[string]int64, len(currencies)),
		hasReconciledNostro:      make(map[string]bool, len(currencies)),
		camt054ByNotif:           make(map[string]*camt054NotifIdemEntry),
		camt054Entries:           make(map[string]*camt054StoredEntry),
		nettingRuns:              make(map[string]*nettingSettlementIdemEntry),
		csaAgreements:            make(map[string]*CSAAgreement),
		csaTransfers:             make(map[string]*csaTransferIdemEntry),
		csaBalances:              make(map[string]int64),
		csaAccountBuckets:        make(map[string]map[string]int64),
		umrAgreements:            make(map[string]*UMRCustodianAgreement),
		simmPositions:            make(map[string]*SIMMCollateralPosition),
		simmTransfers:            make(map[string]*simmTransferIdemEntry),
		simmAccountBuckets:       make(map[string]map[string]int64),
		wiresBySettlementID:      make(map[string]*correspondentWireEntry),
		wiresByUETR:              make(map[string]*correspondentWireEntry),
		recallsByID:              make(map[string]*paymentRecallEntry),
		activeRecallByUETR:       make(map[string]string),
		returnedWireUETRs:        make(map[string]string),
		pacs004ReturnsByID:       make(map[string]*correspondentPacs004ReturnEntry),
		returnedPrincipalByUETR:  make(map[string]int64),
		sweepPolicies:            make(map[string]*LiquiditySweepPolicy, len(currencies)),
		sweepRuns:                make(map[string]*liquiditySweepIdemEntry),
		camt052Seq:               make(map[string]int64, len(currencies)),
	}, nil
}

// SubLedger returns the isolated double-entry Ledger for currency, or nil if currency is not configured on the desk.
func (d *FXTreasuryDesk) SubLedger(currency string) *Ledger {
	c := strings.ToUpper(strings.TrimSpace(currency))
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.subLedgers[c]
}

// FundNostro credits Nostro liquidity into currency's isolated subledger (Dr Nostro Reserve / Cr Counterparty Clearing).
func (d *FXTreasuryDesk) FundNostro(currency string, amountMinor int64, ref string, at time.Time) error {
	ccy := strings.ToUpper(strings.TrimSpace(currency))
	if amountMinor <= 0 {
		return fmt.Errorf("%w: FundNostro amountMinor (%d) must be > 0", ErrUnbalancedPostings, amountMinor)
	}
	if at.IsZero() {
		at = time.Now().UTC()
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	sub, ok := d.subLedgers[ccy]
	if !ok {
		return fmt.Errorf("%w: %q is not configured on desk %s", ErrUnsupportedCurrency, currency, d.cfg.DeskID)
	}

	cleanRef := strings.TrimSpace(ref)
	var txID, idemKey string
	if cleanRef != "" {
		txID = fmt.Sprintf("nostro-fund-%s-%s", strings.ToLower(ccy), cleanRef)
		idemKey = txID
	} else {
		d.fundSeq++
		txID = fmt.Sprintf("nostro-fund-%s-seq-%d", strings.ToLower(ccy), d.fundSeq)
	}

	_, err := sub.CommitTransaction(Transaction{
		TxID:           txID,
		IdempotencyKey: idemKey,
		ExternalRef:    cleanRef,
		Description:    fmt.Sprintf("Fund %s Nostro reserve (%s)", ccy, cleanRef),
		Timestamp:      at,
		Postings: []Posting{
			{
				AccountID:   FXNostroReserveAccountID(ccy),
				Type:        EntryDebit,
				AmountCents: amountMinor,
				AmountMinor: amountMinor,
				Currency:    ccy,
				Memo:        "nostro liquidity funding " + cleanRef,
			},
			{
				AccountID:   FXCounterpartyClearingAccountID(ccy),
				Type:        EntryCredit,
				AmountCents: amountMinor,
				AmountMinor: amountMinor,
				Currency:    ccy,
				Memo:        "treasury funding source " + cleanRef,
			},
		},
	})
	return err
}

// CreateQuote validates and registers a time-bounded, single-use FXQuote on FXTreasuryDesk.
func (d *FXTreasuryDesk) CreateQuote(quote FXQuote) (*FXQuote, error) {
	qID := strings.TrimSpace(quote.QuoteID)
	if qID == "" {
		return nil, fmt.Errorf("%w: quote_id is required", ErrInvalidFXQuote)
	}
	baseCur := strings.ToUpper(strings.TrimSpace(quote.BaseCurrency))
	quoteCur := strings.ToUpper(strings.TrimSpace(quote.QuoteCurrency))
	if _, err := CurrencyMinorDigits(baseCur); err != nil {
		return nil, fmt.Errorf("%w: base_currency: %w", ErrInvalidFXQuote, err)
	}
	if _, err := CurrencyMinorDigits(quoteCur); err != nil {
		return nil, fmt.Errorf("%w: quote_currency: %w", ErrInvalidFXQuote, err)
	}
	if baseCur == quoteCur {
		return nil, fmt.Errorf("%w: base_currency and quote_currency must differ (%s)", ErrInvalidFXQuote, baseCur)
	}
	if quote.SpreadBps < 0 {
		return nil, fmt.Errorf("%w: spread_bps (%d) cannot be negative", ErrInvalidFXQuote, quote.SpreadBps)
	}

	bid := quote.BidScaled
	mid := quote.MidScaled
	ask := quote.AskScaled
	spread := quote.SpreadBps

	if bid == 0 && ask == 0 && mid > 0 {
		// Derive bid/ask symmetrically around mid from SpreadBps
		halfSpread := RoundBigQuoRem(
			new(big.Int).Mul(big.NewInt(mid), big.NewInt(spread)),
			big.NewInt(20_000),
			RoundHalfEven,
		).Int64()
		bid = mid - halfSpread
		ask = mid + halfSpread
	} else if mid == 0 && bid > 0 && ask >= bid {
		mid = RoundBigQuoRem(
			new(big.Int).Add(big.NewInt(bid), big.NewInt(ask)),
			big.NewInt(2),
			RoundHalfEven,
		).Int64()
	}

	if bid <= 0 || mid <= 0 || ask <= 0 {
		return nil, fmt.Errorf("%w: bid (%d), mid (%d), and ask (%d) scaled rates must be > 0",
			ErrInvalidFXQuote, bid, mid, ask)
	}
	if bid > mid || mid > ask {
		return nil, fmt.Errorf("%w: require BidScaled (%d) <= MidScaled (%d) <= AskScaled (%d)",
			ErrInvalidFXQuote, bid, mid, ask)
	}
	if spread == 0 && ask > bid {
		spread = RoundBigQuoRem(
			new(big.Int).Mul(big.NewInt(ask-bid), big.NewInt(10_000)),
			big.NewInt(mid),
			RoundHalfEven,
		).Int64()
	}

	issued := quote.IssuedAt
	expires := quote.ExpiresAt
	if expires.IsZero() {
		if issued.IsZero() {
			issued = time.Now().UTC()
		}
		expires = issued.Add(30 * time.Second)
	} else if issued.IsZero() {
		now := time.Now().UTC()
		if now.Before(expires) {
			issued = now
		} else {
			issued = expires.Add(-30 * time.Second)
		}
	}
	if !expires.After(issued) {
		return nil, fmt.Errorf("%w: expires_at (%s) must be strictly after issued_at (%s)",
			ErrInvalidFXQuote, expires.UTC().Format(time.RFC3339), issued.UTC().Format(time.RFC3339))
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if _, ok := d.subLedgers[baseCur]; !ok {
		return nil, fmt.Errorf("%w: base_currency %s is not configured on desk %s",
			ErrInvalidFXQuote, baseCur, d.cfg.DeskID)
	}
	if _, ok := d.subLedgers[quoteCur]; !ok {
		return nil, fmt.Errorf("%w: quote_currency %s is not configured on desk %s",
			ErrInvalidFXQuote, quoteCur, d.cfg.DeskID)
	}
	if existing, exists := d.quotes[qID]; exists {
		if existing.BaseCurrency == baseCur &&
			existing.QuoteCurrency == quoteCur &&
			existing.BidScaled == bid &&
			existing.MidScaled == mid &&
			existing.AskScaled == ask &&
			existing.ExpiresAt.Equal(expires) &&
			!existing.Consumed && !quote.Consumed {
			return cloneFXQuote(existing), nil
		}
		return nil, fmt.Errorf("%w: duplicate quote_id %q", ErrInvalidFXQuote, qID)
	}

	stored := &FXQuote{
		QuoteID:       qID,
		BaseCurrency:  baseCur,
		QuoteCurrency: quoteCur,
		BidScaled:     bid,
		MidScaled:     mid,
		AskScaled:     ask,
		SpreadBps:     spread,
		IssuedAt:      issued,
		ExpiresAt:     expires,
		Consumed:      quote.Consumed,
	}
	d.quotes[qID] = stored
	return cloneFXQuote(stored), nil
}

// GetQuote retrieves a snapshot copy of an FXQuote by quoteID.
func (d *FXTreasuryDesk) GetQuote(quoteID string) (*FXQuote, bool) {
	qID := strings.TrimSpace(quoteID)
	d.mu.RLock()
	defer d.mu.RUnlock()
	q, ok := d.quotes[qID]
	if !ok {
		return nil, false
	}
	return cloneFXQuote(q), true
}

func computePvPFingerprint(req PvPSettlementRequest) string {
	return strings.Join([]string{
		strings.TrimSpace(req.SettlementID),
		strings.TrimSpace(req.UETR),
		strings.TrimSpace(req.QuoteID),
		strings.ToUpper(strings.TrimSpace(req.SellCurrency)),
		strconv.FormatInt(req.SellAmountMinor, 10),
		strings.ToUpper(strings.TrimSpace(req.BuyCurrency)),
		strconv.FormatInt(req.ExpectedBuyMinMinor, 10),
		strings.TrimSpace(req.CounterpartyBIC),
		strings.TrimSpace(req.CounterpartyName),
		strings.TrimSpace(req.CounterpartyFailReason),
	}, "|")
}

// priceQuoteForPair resolves the execution rate (scaled 10^8 in SellCurrency->BuyCurrency orientation)
// and exact banker's-rounded buyAmountMinor for (sellCur, buyCur) against quote.
func priceQuoteForPair(quote *FXQuote, sellCur, buyCur string, sellAmountMinor int64) (rateScaled int64, buyAmountMinor int64, err error) {
	if sellCur == quote.BaseCurrency && buyCur == quote.QuoteCurrency {
		// Selling BaseCurrency into QuoteCurrency executes at BidScaled
		rateScaled = quote.BidScaled
		buyAmountMinor, err = ConvertMinorUnitsBankers(sellAmountMinor, sellCur, buyCur, rateScaled)
		return rateScaled, buyAmountMinor, err
	}
	if sellCur == quote.QuoteCurrency && buyCur == quote.BaseCurrency {
		// Selling QuoteCurrency to buy BaseCurrency executes at 1 / AskScaled
		sellDigits, err := CurrencyMinorDigits(sellCur)
		if err != nil {
			return 0, 0, err
		}
		buyDigits, err := CurrencyMinorDigits(buyCur)
		if err != nil {
			return 0, 0, err
		}
		buyAmountMinor, err = convertInverseMinorUnitsBankers(sellAmountMinor, sellDigits, buyDigits, quote.AskScaled)
		if err != nil {
			return 0, 0, err
		}
		invRate := RoundBigQuoRem(
			new(big.Int).Mul(fxBigRateScale, fxBigRateScale),
			big.NewInt(quote.AskScaled),
			RoundHalfEven,
		)
		if !invRate.IsInt64() {
			return 0, 0, ErrArithmeticOverflow
		}
		return invRate.Int64(), buyAmountMinor, nil
	}
	return 0, 0, fmt.Errorf("%w: settlement %s->%s incompatible with quote %s (%s/%s)",
		ErrFXCurrencyPairMismatch, sellCur, buyCur, quote.QuoteID, quote.BaseCurrency, quote.QuoteCurrency)
}

// applySignedPositionTrade updates weighted-average CostBasisReportingMinor and RealizedPnLReportingMinor
// for a single non-reporting currency when its FX position changes by deltaMinor with reporting-currency value reportingValMinor
// (positive reportingValMinor = reporting cost paid for +deltaMinor long; negative reportingValMinor = -reporting proceeds received for -deltaMinor short).
func (d *FXTreasuryDesk) applySignedPositionTradeLocked(ccy string, prevPosMinor, deltaMinor, reportingValMinor int64) {
	if ccy == d.cfg.ReportingCurrency || deltaMinor == 0 {
		return
	}
	curCost := d.costBasisReporting[ccy]

	// Same direction as existing position (or opening from flat 0): accumulate cost basis directly.
	if prevPosMinor == 0 || (prevPosMinor > 0 && deltaMinor > 0) || (prevPosMinor < 0 && deltaMinor < 0) {
		d.costBasisReporting[ccy] = curCost + reportingValMinor
		return
	}

	// Opposite direction: close up to |prevPosMinor| at weighted-average cost, then open any remainder.
	absPrev := prevPosMinor
	if absPrev < 0 {
		absPrev = -absPrev
	}
	absDelta := deltaMinor
	if absDelta < 0 {
		absDelta = -absDelta
	}

	if absDelta <= absPrev {
		relievedCost := RoundBigQuoRem(
			new(big.Int).Mul(big.NewInt(curCost), big.NewInt(absDelta)),
			big.NewInt(absPrev),
			RoundHalfEven,
		).Int64()
		if absDelta == absPrev {
			relievedCost = curCost
		}
		// Cash proceeds in reporting currency from closing leg = -reportingValMinor
		proceedsReporting := -reportingValMinor
		d.realizedPnLReport[ccy] += proceedsReporting - relievedCost
		d.costBasisReporting[ccy] = curCost - relievedCost
		return
	}

	// Full close of prevPosMinor + flip to opposite side for remMinor = absDelta - absPrev
	closedReporting := RoundBigQuoRem(
		new(big.Int).Mul(big.NewInt(reportingValMinor), big.NewInt(absPrev)),
		big.NewInt(absDelta),
		RoundHalfEven,
	).Int64()
	remReporting := reportingValMinor - closedReporting
	proceedsClosed := -closedReporting
	d.realizedPnLReport[ccy] += proceedsClosed - curCost
	d.costBasisReporting[ccy] = remReporting
}

func (d *FXTreasuryDesk) recordPvPCostBasisLocked(sellCur string, prevSellPos, sellAmt int64, buyCur string, prevBuyPos, buyAmt int64) {
	repCur := d.cfg.ReportingCurrency
	switch {
	case sellCur == repCur:
		// Paid sellAmt in ReportingCurrency to acquire +buyAmt of buyCur
		d.applySignedPositionTradeLocked(buyCur, prevBuyPos, buyAmt, sellAmt)
	case buyCur == repCur:
		// Sold -sellAmt of sellCur to receive buyAmt in ReportingCurrency
		d.applySignedPositionTradeLocked(sellCur, prevSellPos, -sellAmt, -buyAmt)
	default:
		// Cross-currency trade between two non-reporting currencies: conserve historical cost basis
		var transferredReporting int64
		if prevSellPos > 0 && d.costBasisReporting[sellCur] != 0 {
			closed := sellAmt
			if closed > prevSellPos {
				closed = prevSellPos
			}
			transferredReporting = RoundBigQuoRem(
				new(big.Int).Mul(big.NewInt(d.costBasisReporting[sellCur]), big.NewInt(closed)),
				big.NewInt(prevSellPos),
				RoundHalfEven,
			).Int64()
		} else {
			// Estimate reporting value from any active/historical desk quote against repCur if available
			for _, q := range d.quotes {
				if q.BaseCurrency == sellCur && q.QuoteCurrency == repCur {
					if v, err := ConvertMinorUnitsBankers(sellAmt, sellCur, repCur, q.MidScaled); err == nil {
						transferredReporting = v
						break
					}
				} else if q.BaseCurrency == repCur && q.QuoteCurrency == sellCur {
					sDig, _ := CurrencyMinorDigits(sellCur)
					rDig, _ := CurrencyMinorDigits(repCur)
					if v, err := convertInverseMinorUnitsBankers(sellAmt, sDig, rDig, q.MidScaled); err == nil {
						transferredReporting = v
						break
					}
				}
			}
		}
		d.applySignedPositionTradeLocked(sellCur, prevSellPos, -sellAmt, -transferredReporting)
		d.applySignedPositionTradeLocked(buyCur, prevBuyPos, buyAmt, transferredReporting)
	}
}

// ExecutePvPSettlement executes an atomic CLS-style Payment-versus-Payment dual-currency settlement:
//   - Enforces UETR & SettlementID idempotency (returning IdempotentReplay: true on identical retry or ErrPvPIdempotencyConflict on mutation).
//   - Enforces quote non-expiry, single-use quote lock, slippage guard (BuyAmountMinor >= ExpectedBuyMinMinor), and SellCurrency Nostro liquidity.
//   - Stages dual-leg PvP holds across both isolated currency subledgers; if CounterpartyFailReason != "", atomically releases all holds
//     with zero Nostro debit, HerstattExposureMinor == 0, and quote left unconsumed.
//   - On atomic dual-leg commit: settles SellCurrency Nostro -> FX Position and BuyCurrency Nostro -> FX Position, emits both outbound and inbound
//     ISO 20022 pacs.009.001.08 FI credit transfers, marks the quote consumed, and preserves TrialBalance == OK across every currency book.
func (d *FXTreasuryDesk) ExecutePvPSettlement(req PvPSettlementRequest) (*PvPSettlementResult, error) {
	settleID := strings.TrimSpace(req.SettlementID)
	if settleID == "" {
		return nil, fmt.Errorf("%w: settlement_id is required", ErrInvalidTxID)
	}
	uetr := strings.TrimSpace(req.UETR)
	if err := ValidateUETR(uetr); err != nil {
		return nil, err
	}
	cptyBIC := strings.TrimSpace(req.CounterpartyBIC)
	if err := ValidateBICFI(cptyBIC); err != nil {
		return nil, err
	}
	cptyName := strings.TrimSpace(req.CounterpartyName)
	if cptyName == "" {
		cptyName = cptyBIC
	}

	fingerprint := computePvPFingerprint(req)

	d.mu.Lock()
	defer d.mu.Unlock()

	// 1. Check UETR / SettlementID idempotency BEFORE quote consumption/expiry checks
	existingByUETR, hasUETR := d.byUETR[uetr]
	existingByID, hasID := d.bySettlementID[settleID]
	if hasUETR || hasID {
		if hasUETR != hasID || existingByUETR != existingByID {
			return nil, fmt.Errorf("%w: settlement_id=%q uetr=%s", ErrPvPIdempotencyConflict, settleID, uetr)
		}
		if existingByUETR.fingerprint != fingerprint {
			return nil, fmt.Errorf("%w: uetr=%s reused with mutated parameters", ErrPvPIdempotencyConflict, uetr)
		}
		return clonePvPResult(existingByUETR.result, true), nil
	}

	// 2. Validate currencies, positive notional, and quote state
	sellCur := strings.ToUpper(strings.TrimSpace(req.SellCurrency))
	buyCur := strings.ToUpper(strings.TrimSpace(req.BuyCurrency))
	if sellCur == buyCur {
		return nil, fmt.Errorf("%w: sell_currency and buy_currency must differ (%s)", ErrFXCurrencyPairMismatch, sellCur)
	}
	sellLedger, ok := d.subLedgers[sellCur]
	if !ok {
		return nil, fmt.Errorf("%w: sell_currency %q is not supported on desk %s", ErrUnsupportedCurrency, req.SellCurrency, d.cfg.DeskID)
	}
	buyLedger, ok := d.subLedgers[buyCur]
	if !ok {
		return nil, fmt.Errorf("%w: buy_currency %q is not supported on desk %s", ErrUnsupportedCurrency, req.BuyCurrency, d.cfg.DeskID)
	}
	if req.SellAmountMinor <= 0 {
		return nil, fmt.Errorf("%w: sell_amount_minor (%d) must be > 0", ErrUnbalancedPostings, req.SellAmountMinor)
	}
	if req.ExpectedBuyMinMinor < 0 {
		return nil, fmt.Errorf("%w: expected_buy_min_minor (%d) cannot be negative", ErrFXSlippageExceeded, req.ExpectedBuyMinMinor)
	}

	qID := strings.TrimSpace(req.QuoteID)
	quote, ok := d.quotes[qID]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrFXQuoteNotFound, qID)
	}
	if quote.Consumed {
		return nil, fmt.Errorf("%w: %q", ErrFXQuoteConsumed, qID)
	}

	settledAt := req.SettledAt
	if settledAt.IsZero() {
		settledAt = time.Now().UTC()
	}
	if settledAt.After(quote.ExpiresAt) {
		return nil, fmt.Errorf("%w: quote %q expired at %s (settlement at %s)",
			ErrFXQuoteExpired, qID, quote.ExpiresAt.UTC().Format(time.RFC3339), settledAt.UTC().Format(time.RFC3339))
	}

	rateScaled, buyAmountMinor, err := priceQuoteForPair(quote, sellCur, buyCur, req.SellAmountMinor)
	if err != nil {
		return nil, err
	}
	if buyAmountMinor <= 0 {
		return nil, fmt.Errorf("%w: converted buy_amount_minor (%d) must be > 0", ErrFXSlippageExceeded, buyAmountMinor)
	}
	if req.ExpectedBuyMinMinor > 0 && buyAmountMinor < req.ExpectedBuyMinMinor {
		return nil, fmt.Errorf("%w: got %d %s < minimum %d %s",
			ErrFXSlippageExceeded, buyAmountMinor, buyCur, req.ExpectedBuyMinMinor, buyCur)
	}

	// 3. Enforce sufficient SellCurrency Nostro liquidity before staging holds
	sellNostroID := FXNostroReserveAccountID(sellCur)
	availSellMinor := sellLedger.Balance(sellNostroID)
	if availSellMinor < req.SellAmountMinor {
		return nil, fmt.Errorf("%w: %s available Nostro %d < required %d",
			ErrInsufficientNostroLiquidity, sellCur, availSellMinor, req.SellAmountMinor)
	}

	// Pre-build both ISO 20022 pacs.009.001.08 messages when counterparty is expected to settle
	failReason := strings.TrimSpace(req.CounterpartyFailReason)
	var outboundXML, inboundXML []byte
	if failReason == "" {
		sttlmDate := settledAt.UTC().Format("2006-01-02")
		outboundXML, err = EncodeISO20022Pacs009(ISO20022Pacs009Message{
			MsgID:               "PACS009-OUT-" + settleID,
			CreationDateTime:    settledAt,
			SettlementDate:      sttlmDate,
			SettlementMethod:    "CLRG",
			ClearingSystem:      "CLS",
			InstructingAgentBIC: d.cfg.InstitutionBIC,
			InstructedAgentBIC:  cptyBIC,
			Transactions: []ISO20022Pacs009Tx{{
				InstructionID:  "INSTR-OUT-" + settleID,
				EndToEndID:     "E2E-SELL-" + settleID,
				TxID:           "TX-SELL-" + settleID,
				UETR:           uetr,
				AmountMinor:    req.SellAmountMinor,
				Currency:       sellCur,
				DebtorFIBIC:    d.cfg.InstitutionBIC,
				DebtorFIName:   d.cfg.InstitutionName,
				CreditorFIBIC:  cptyBIC,
				CreditorFIName: cptyName,
				RemittanceInfo: fmt.Sprintf("FX PvP Sell Leg %s/%s Quote %s", sellCur, buyCur, quote.QuoteID),
			}},
		})
		if err != nil {
			return nil, err
		}

		inboundXML, err = EncodeISO20022Pacs009(ISO20022Pacs009Message{
			MsgID:               "PACS009-IN-" + settleID,
			CreationDateTime:    settledAt,
			SettlementDate:      sttlmDate,
			SettlementMethod:    "CLRG",
			ClearingSystem:      "CLS",
			InstructingAgentBIC: cptyBIC,
			InstructedAgentBIC:  d.cfg.InstitutionBIC,
			Transactions: []ISO20022Pacs009Tx{{
				InstructionID:  "INSTR-IN-" + settleID,
				EndToEndID:     "E2E-BUY-" + settleID,
				TxID:           "TX-BUY-" + settleID,
				UETR:           uetr,
				AmountMinor:    buyAmountMinor,
				Currency:       buyCur,
				DebtorFIBIC:    cptyBIC,
				DebtorFIName:   cptyName,
				CreditorFIBIC:  d.cfg.InstitutionBIC,
				CreditorFIName: d.cfg.InstitutionName,
				RemittanceInfo: fmt.Sprintf("FX PvP Buy Leg %s/%s Quote %s", sellCur, buyCur, quote.QuoteID),
			}},
		})
		if err != nil {
			return nil, err
		}
	}

	// 4. Stage dual-leg PvP hold across SellCurrency & BuyCurrency subledgers
	sellHoldID := FXNostroPvPHoldAccountID(sellCur)
	buyHoldID := FXNostroPvPHoldAccountID(buyCur)
	buyClearingID := FXCounterpartyClearingAccountID(buyCur)

	holdSellTxID := "pvp-hold-sell-" + uetr
	if _, err := sellLedger.CommitTransaction(Transaction{
		TxID:           holdSellTxID,
		IdempotencyKey: holdSellTxID,
		ExternalRef:    uetr,
		Description:    fmt.Sprintf("Stage FX PvP %s sell hold (%s)", sellCur, settleID),
		Timestamp:      settledAt,
		Postings: []Posting{
			{
				AccountID:   sellHoldID,
				Type:        EntryDebit,
				AmountCents: req.SellAmountMinor,
				AmountMinor: req.SellAmountMinor,
				Currency:    sellCur,
				Memo:        "pvp sell hold " + settleID,
			},
			{
				AccountID:   sellNostroID,
				Type:        EntryCredit,
				AmountCents: req.SellAmountMinor,
				AmountMinor: req.SellAmountMinor,
				Currency:    sellCur,
				Memo:        "encumber nostro for pvp " + settleID,
			},
		},
	}); err != nil {
		return nil, err
	}

	holdBuyTxID := "pvp-hold-buy-" + uetr
	if _, err := buyLedger.CommitTransaction(Transaction{
		TxID:           holdBuyTxID,
		IdempotencyKey: holdBuyTxID,
		ExternalRef:    uetr,
		Description:    fmt.Sprintf("Stage FX PvP %s buy escrow (%s)", buyCur, settleID),
		Timestamp:      settledAt,
		Postings: []Posting{
			{
				AccountID:   buyHoldID,
				Type:        EntryDebit,
				AmountCents: buyAmountMinor,
				AmountMinor: buyAmountMinor,
				Currency:    buyCur,
				Memo:        "pvp buy escrow " + settleID,
			},
			{
				AccountID:   buyClearingID,
				Type:        EntryCredit,
				AmountCents: buyAmountMinor,
				AmountMinor: buyAmountMinor,
				Currency:    buyCur,
				Memo:        "expected counterparty leg " + settleID,
			},
		},
	}); err != nil {
		// Release sell hold if buy hold failed unexpectedly
		_, _ = sellLedger.ReverseTransaction(holdSellTxID, "pvp-rollback-sell-"+uetr, "buy hold staging error", settledAt)
		return nil, err
	}

	// 5. Evaluate Counterparty PvP synchronization (Herstatt risk guard)
	if failReason != "" {
		abortSellTxID := "pvp-abort-sell-" + uetr
		if _, err := sellLedger.CommitTransaction(Transaction{
			TxID:           abortSellTxID,
			IdempotencyKey: abortSellTxID,
			ExternalRef:    uetr,
			Description:    fmt.Sprintf("Release FX PvP %s sell hold on counterparty abort (%s)", sellCur, failReason),
			Timestamp:      settledAt,
			Postings: []Posting{
				{
					AccountID:   sellNostroID,
					Type:        EntryDebit,
					AmountCents: req.SellAmountMinor,
					AmountMinor: req.SellAmountMinor,
					Currency:    sellCur,
					Memo:        "restore nostro after pvp abort " + failReason,
				},
				{
					AccountID:   sellHoldID,
					Type:        EntryCredit,
					AmountCents: req.SellAmountMinor,
					AmountMinor: req.SellAmountMinor,
					Currency:    sellCur,
					Memo:        "release pvp sell hold " + settleID,
				},
			},
		}); err != nil {
			return nil, err
		}

		abortBuyTxID := "pvp-abort-buy-" + uetr
		if _, err := buyLedger.CommitTransaction(Transaction{
			TxID:           abortBuyTxID,
			IdempotencyKey: abortBuyTxID,
			ExternalRef:    uetr,
			Description:    fmt.Sprintf("Release FX PvP %s buy escrow on counterparty abort (%s)", buyCur, failReason),
			Timestamp:      settledAt,
			Postings: []Posting{
				{
					AccountID:   buyClearingID,
					Type:        EntryDebit,
					AmountCents: buyAmountMinor,
					AmountMinor: buyAmountMinor,
					Currency:    buyCur,
					Memo:        "cancel expected counterparty leg " + failReason,
				},
				{
					AccountID:   buyHoldID,
					Type:        EntryCredit,
					AmountCents: buyAmountMinor,
					AmountMinor: buyAmountMinor,
					Currency:    buyCur,
					Memo:        "release pvp buy escrow " + settleID,
				},
			},
		}); err != nil {
			return nil, err
		}

		// Quote remains unconsumed (quote.Consumed == false), HerstattExposureMinor == 0
		d.abortedPvPCount++
		abortedRes := &PvPSettlementResult{
			SettlementID:          settleID,
			UETR:                  uetr,
			Status:                PvPStatusAborted,
			AbortReason:           failReason,
			SellCurrency:          sellCur,
			SellAmountMinor:       req.SellAmountMinor,
			BuyCurrency:           buyCur,
			BuyAmountMinor:        buyAmountMinor,
			RateScaled:            rateScaled,
			HerstattExposureMinor: 0,
			IdempotentReplay:      false,
		}
		idem := &pvpIdempotencyEntry{
			fingerprint: fingerprint,
			settlement:  settleID,
			uetr:        uetr,
			result:      abortedRes,
		}
		d.byUETR[uetr] = idem
		d.bySettlementID[settleID] = idem
		return clonePvPResult(abortedRes, false), nil
	}

	// 6. Atomic Dual-Leg Commit across SellCurrency & BuyCurrency subledgers
	sellFXPosID := FXPositionAccountID(sellCur)
	buyFXPosID := FXPositionAccountID(buyCur)
	buyNostroID := FXNostroReserveAccountID(buyCur)

	prevSellPos := sellLedger.Balance(sellFXPosID)
	prevBuyPos := buyLedger.Balance(buyFXPosID)

	settleSellTxID := "pvp-settle-sell-" + uetr
	if _, err := sellLedger.CommitTransaction(Transaction{
		TxID:           settleSellTxID,
		IdempotencyKey: settleSellTxID,
		ExternalRef:    uetr,
		Description:    fmt.Sprintf("Settle FX PvP %s outbound leg (%s)", sellCur, settleID),
		Timestamp:      settledAt,
		Postings: []Posting{
			{
				AccountID:   sellFXPosID,
				Type:        EntryDebit,
				AmountCents: req.SellAmountMinor,
				AmountMinor: req.SellAmountMinor,
				Currency:    sellCur,
				Memo:        "fx position sell outflow " + settleID,
			},
			{
				AccountID:   sellHoldID,
				Type:        EntryCredit,
				AmountCents: req.SellAmountMinor,
				AmountMinor: req.SellAmountMinor,
				Currency:    sellCur,
				Memo:        "clear pvp sell hold " + settleID,
			},
		},
	}); err != nil {
		return nil, err
	}

	settleBuyTxID := "pvp-settle-buy-" + uetr
	if _, err := buyLedger.CommitTransaction(Transaction{
		TxID:           settleBuyTxID,
		IdempotencyKey: settleBuyTxID,
		ExternalRef:    uetr,
		Description:    fmt.Sprintf("Settle FX PvP %s inbound leg (%s)", buyCur, settleID),
		Timestamp:      settledAt,
		Postings: []Posting{
			{
				AccountID:   buyClearingID,
				Type:        EntryDebit,
				AmountCents: buyAmountMinor,
				AmountMinor: buyAmountMinor,
				Currency:    buyCur,
				Memo:        "clear pvp counterparty payable " + settleID,
			},
			{
				AccountID:   buyHoldID,
				Type:        EntryCredit,
				AmountCents: buyAmountMinor,
				AmountMinor: buyAmountMinor,
				Currency:    buyCur,
				Memo:        "clear pvp buy escrow " + settleID,
			},
			{
				AccountID:   buyNostroID,
				Type:        EntryDebit,
				AmountCents: buyAmountMinor,
				AmountMinor: buyAmountMinor,
				Currency:    buyCur,
				Memo:        "inbound pvp nostro receipt " + settleID,
			},
			{
				AccountID:   buyFXPosID,
				Type:        EntryCredit,
				AmountCents: buyAmountMinor,
				AmountMinor: buyAmountMinor,
				Currency:    buyCur,
				Memo:        "fx position buy inflow " + settleID,
			},
		},
	}); err != nil {
		return nil, err
	}

	quote.Consumed = true
	d.settledPvPCount++
	d.recordPvPCostBasisLocked(sellCur, prevSellPos, req.SellAmountMinor, buyCur, prevBuyPos, buyAmountMinor)

	settledRes := &PvPSettlementResult{
		SettlementID:          settleID,
		UETR:                  uetr,
		Status:                PvPStatusSettled,
		SellCurrency:          sellCur,
		SellAmountMinor:       req.SellAmountMinor,
		BuyCurrency:           buyCur,
		BuyAmountMinor:        buyAmountMinor,
		RateScaled:            rateScaled,
		OutboundPacs009XML:    outboundXML,
		InboundPacs009XML:     inboundXML,
		HerstattExposureMinor: 0,
		IdempotentReplay:      false,
	}
	idem := &pvpIdempotencyEntry{
		fingerprint: fingerprint,
		settlement:  settleID,
		uetr:        uetr,
		result:      settledRes,
	}
	d.byUETR[uetr] = idem
	d.bySettlementID[settleID] = idem
	return clonePvPResult(settledRes, false), nil
}

// RevaluePositions marks all per-currency Nostro and FX Position balances to market in ReportingCurrency
// using ConvertMinorUnitsBankers (1 unit of currency == ratesToReporting[currency] / FXRateScale units of ReportingCurrency).
func (d *FXTreasuryDesk) RevaluePositions(ratesToReporting map[string]int64, at time.Time) (*FXRevaluationReport, error) {
	if at.IsZero() {
		at = time.Now().UTC()
	}

	normRates := make(map[string]int64, len(ratesToReporting)+1)
	for rawCur, rate := range ratesToReporting {
		c := strings.ToUpper(strings.TrimSpace(rawCur))
		if _, err := CurrencyMinorDigits(c); err != nil {
			return nil, err
		}
		if rate <= 0 {
			return nil, fmt.Errorf("%w: %s -> %s got %d", ErrInvalidFXRate, c, d.cfg.ReportingCurrency, rate)
		}
		normRates[c] = rate
	}

	d.mu.RLock()
	defer d.mu.RUnlock()

	repCur := d.cfg.ReportingCurrency
	if r, specified := normRates[repCur]; specified && r != FXRateScale {
		return nil, fmt.Errorf("%w: reporting currency %s rate to itself must be %d (got %d)",
			ErrInvalidFXRate, repCur, FXRateScale, r)
	}
	normRates[repCur] = FXRateScale

	sortedCurrencies := append([]string(nil), d.currencies...)
	sort.Strings(sortedCurrencies)

	positions := make([]FXPositionRevaluation, 0, len(sortedCurrencies))
	byCurrency := make(map[string]FXPositionRevaluation, len(sortedCurrencies))

	var totNostroRep, totPosRep, totCostRep, totUnrealPnL, totRealPnL int64

	for _, ccy := range sortedCurrencies {
		sub := d.subLedgers[ccy]
		digits, _ := CurrencyMinorDigits(ccy)
		nostroMinor := sub.Balance(FXNostroReserveAccountID(ccy)) + sub.Balance(FXNostroPvPHoldAccountID(ccy))
		netPosMinor := sub.Balance(FXPositionAccountID(ccy))

		rate, hasRate := normRates[ccy]
		if !hasRate {
			if nostroMinor != 0 || netPosMinor != 0 {
				return nil, fmt.Errorf("%w: missing revaluation rate for %s -> %s", ErrInvalidFXRate, ccy, repCur)
			}
			rate = FXRateScale
		}

		var nostroRepMinor, posRepMinor, costBasisMinor, unrealPnLMinor int64
		realPnLMinor := d.realizedPnLReport[ccy]

		if ccy == repCur {
			nostroRepMinor = nostroMinor
			posRepMinor = netPosMinor
			costBasisMinor = netPosMinor
			unrealPnLMinor = 0
		} else {
			var err error
			if nostroMinor != 0 {
				nostroRepMinor, err = ConvertMinorUnitsBankers(nostroMinor, ccy, repCur, rate)
				if err != nil {
					return nil, err
				}
			}
			if netPosMinor != 0 {
				posRepMinor, err = ConvertMinorUnitsBankers(netPosMinor, ccy, repCur, rate)
				if err != nil {
					return nil, err
				}
			}
			costBasisMinor = d.costBasisReporting[ccy]
			unrealPnLMinor = posRepMinor - costBasisMinor
		}

		var ok bool
		if totNostroRep, ok = safeAddInt64(totNostroRep, nostroRepMinor); !ok {
			return nil, ErrArithmeticOverflow
		}
		if totPosRep, ok = safeAddInt64(totPosRep, posRepMinor); !ok {
			return nil, ErrArithmeticOverflow
		}
		if totCostRep, ok = safeAddInt64(totCostRep, costBasisMinor); !ok {
			return nil, ErrArithmeticOverflow
		}
		if totUnrealPnL, ok = safeAddInt64(totUnrealPnL, unrealPnLMinor); !ok {
			return nil, ErrArithmeticOverflow
		}
		if totRealPnL, ok = safeAddInt64(totRealPnL, realPnLMinor); !ok {
			return nil, ErrArithmeticOverflow
		}

		line := FXPositionRevaluation{
			Currency:                    ccy,
			MinorDigits:                 digits,
			RateToReportingScaled:       rate,
			NostroBalanceMinor:          nostroMinor,
			NostroReportingMinor:        nostroRepMinor,
			NetPositionMinor:            netPosMinor,
			ReportingEquivalentMinor:    posRepMinor,
			CostBasisReportingMinor:     costBasisMinor,
			UnrealizedPnLReportingMinor: unrealPnLMinor,
			RealizedPnLReportingMinor:   realPnLMinor,
		}
		positions = append(positions, line)
		byCurrency[ccy] = line
	}

	return &FXRevaluationReport{
		DeskID:                           d.cfg.DeskID,
		ReportingCurrency:                repCur,
		RevaluedAt:                       at,
		Positions:                        positions,
		ByCurrency:                       byCurrency,
		TotalNostroReportingMinor:        totNostroRep,
		TotalReportingEquivalentMinor:    totPosRep,
		TotalCostBasisReportingMinor:     totCostRep,
		TotalUnrealizedPnLReportingMinor: totUnrealPnL,
		TotalRealizedPnLReportingMinor:   totRealPnL,
	}, nil
}

// Snapshot returns an atomic multi-currency balance, PvP settlement counter, and TrialBalance health snapshot.
func (d *FXTreasuryDesk) Snapshot() FXTreasurySnapshot {
	d.mu.RLock()
	defer d.mu.RUnlock()

	balances := make(map[string]FXCurrencyBalance, len(d.currencies))
	allOK := true

	for _, ccy := range d.currencies {
		sub := d.subLedgers[ccy]
		digits, _ := CurrencyMinorDigits(ccy)
		tb, err := sub.TrialBalance(ccy)
		tbOK := err == nil && tb.Balanced && tb.TotalDebitMinor == tb.TotalCreditMinor
		var totDeb, totCred int64
		if tb != nil {
			totDeb = tb.TotalGrossDebitMinor
			totCred = tb.TotalGrossCreditMinor
		}
		// Verify zero leaked PvP holds at rest as part of subledger health
		holdBal := sub.Balance(FXNostroPvPHoldAccountID(ccy))
		if !tbOK || holdBal != 0 {
			allOK = false
		}
		balances[ccy] = FXCurrencyBalance{
			Currency:                      ccy,
			MinorDigits:                   digits,
			NostroReserveMinor:            sub.Balance(FXNostroReserveAccountID(ccy)),
			NostroPvPHoldMinor:            holdBal,
			CounterpartyClearingMinor:     sub.Balance(FXCounterpartyClearingAccountID(ccy)),
			FXPositionMinor:               sub.Balance(FXPositionAccountID(ccy)),
			CSAMarginPostedMinor:          sub.Balance(FXCSAMarginPostedAccountID(ccy)),
			CSAMarginHeldMinor:            sub.Balance(FXCSAMarginHeldAccountID(ccy)),
			CSACustodyMinor:               sub.Balance(FXCSACustodyAccountID(ccy)),
			SIMMCustodianPostedMinor:      sub.Balance(FXSIMMCustodianPostedAccountID(ccy)),
			SIMMPledgedReserveMinor:       sub.Balance(FXSIMMPledgedNostroReserveAccountID(ccy)),
			SIMMThirdPartyCustodyMinor:    sub.Balance(FXSIMMThirdPartyCustodyAccountID(ccy)),
			SIMMSegregatedObligationMinor: sub.Balance(FXSIMMSegregatedObligationAccountID(ccy)),
			RecallClaimPendingMinor:       sub.Balance(FXRecallClaimPendingAccountID(ccy)),
			RecallReturnFeeMinor:          sub.Balance(FXRecallReturnFeeAccountID(ccy)),
			CentralBankFacilityMinor:      sub.Balance(FXCentralBankFacilityAccountID(ccy)),
			IntradayRepoLiabilityMinor:    sub.Balance(FXIntradayRepoLiabilityAccountID(ccy)),
			TotalDebitsMinor:              totDeb,
			TotalCreditsMinor:             totCred,
			TrialBalanceOK:                tbOK,
		}
	}

	activeQuotes := 0
	consumedQuotes := 0
	for _, q := range d.quotes {
		if q.Consumed {
			consumedQuotes++
		} else {
			activeQuotes++
		}
	}

	return FXTreasurySnapshot{
		DeskID:             d.cfg.DeskID,
		ReportingCurrency:  d.cfg.ReportingCurrency,
		InstitutionBIC:     d.cfg.InstitutionBIC,
		InstitutionName:    d.cfg.InstitutionName,
		Balances:           balances,
		SettledPvPCount:    d.settledPvPCount,
		AbortedPvPCount:    d.abortedPvPCount,
		ActiveQuoteCount:   activeQuotes,
		ConsumedQuoteCount: consumedQuotes,
		AllTrialBalancesOK: allOK,
	}
}
