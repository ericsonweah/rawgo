package payment

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Currency is an ISO 4217 uppercase 3-letter currency code (e.g. "USD", "JPY", "KWD").
type Currency string

const (
	// 2-decimal currencies
	USD Currency = "USD"
	EUR Currency = "EUR"
	GBP Currency = "GBP"
	CAD Currency = "CAD"
	AUD Currency = "AUD"
	CHF Currency = "CHF"
	SGD Currency = "SGD"
	CNY Currency = "CNY"
	INR Currency = "INR"
	BRL Currency = "BRL"
	MXN Currency = "MXN"
	ZAR Currency = "ZAR"
	NGN Currency = "NGN"
	KES Currency = "KES"
	GHS Currency = "GHS"

	// 0-decimal currencies
	JPY Currency = "JPY"
	KRW Currency = "KRW"
	VND Currency = "VND"
	CLP Currency = "CLP"
	XOF Currency = "XOF"
	XAF Currency = "XAF"
	RWF Currency = "RWF"
	UGX Currency = "UGX"

	// 3-decimal currencies
	BHD Currency = "BHD"
	KWD Currency = "KWD"
	OMR Currency = "OMR"
	JOD Currency = "JOD"
	TND Currency = "TND"
)

// CurrencyInfo describes the precision and minor-unit bounds of an ISO 4217 currency.
type CurrencyInfo struct {
	Code           Currency `json:"code"`
	NumericCode    string   `json:"numeric_code"`
	MinorUnits     int      `json:"minor_units"` // 0, 2, or 3
	Symbol         string   `json:"symbol"`
	MinChargeMinor int64    `json:"min_charge_minor"`
	MaxChargeMinor int64    `json:"max_charge_minor"`
}

var (
	currencyMu       sync.RWMutex
	currencyRegistry = map[Currency]CurrencyInfo{
		// 2-decimal currencies
		USD: {Code: USD, NumericCode: "840", MinorUnits: 2, Symbol: "$", MinChargeMinor: 50, MaxChargeMinor: 99_999_999},
		EUR: {Code: EUR, NumericCode: "978", MinorUnits: 2, Symbol: "€", MinChargeMinor: 50, MaxChargeMinor: 99_999_999},
		GBP: {Code: GBP, NumericCode: "826", MinorUnits: 2, Symbol: "£", MinChargeMinor: 30, MaxChargeMinor: 99_999_999},
		CAD: {Code: CAD, NumericCode: "124", MinorUnits: 2, Symbol: "CA$", MinChargeMinor: 50, MaxChargeMinor: 99_999_999},
		AUD: {Code: AUD, NumericCode: "036", MinorUnits: 2, Symbol: "A$", MinChargeMinor: 50, MaxChargeMinor: 99_999_999},
		CHF: {Code: CHF, NumericCode: "756", MinorUnits: 2, Symbol: "CHF", MinChargeMinor: 50, MaxChargeMinor: 99_999_999},
		SGD: {Code: SGD, NumericCode: "702", MinorUnits: 2, Symbol: "S$", MinChargeMinor: 50, MaxChargeMinor: 99_999_999},
		CNY: {Code: CNY, NumericCode: "156", MinorUnits: 2, Symbol: "¥", MinChargeMinor: 100, MaxChargeMinor: 999_999_999},
		INR: {Code: INR, NumericCode: "356", MinorUnits: 2, Symbol: "₹", MinChargeMinor: 100, MaxChargeMinor: 999_999_999},
		BRL: {Code: BRL, NumericCode: "986", MinorUnits: 2, Symbol: "R$", MinChargeMinor: 100, MaxChargeMinor: 999_999_999},
		MXN: {Code: MXN, NumericCode: "484", MinorUnits: 2, Symbol: "MX$", MinChargeMinor: 1000, MaxChargeMinor: 999_999_999},
		ZAR: {Code: ZAR, NumericCode: "710", MinorUnits: 2, Symbol: "R", MinChargeMinor: 100, MaxChargeMinor: 999_999_999},
		NGN: {Code: NGN, NumericCode: "566", MinorUnits: 2, Symbol: "₦", MinChargeMinor: 5000, MaxChargeMinor: 9_999_999_999},
		KES: {Code: KES, NumericCode: "404", MinorUnits: 2, Symbol: "KSh", MinChargeMinor: 1000, MaxChargeMinor: 9_999_999_999},
		GHS: {Code: GHS, NumericCode: "936", MinorUnits: 2, Symbol: "GH₵", MinChargeMinor: 100, MaxChargeMinor: 999_999_999},

		// 0-decimal currencies
		JPY: {Code: JPY, NumericCode: "392", MinorUnits: 0, Symbol: "¥", MinChargeMinor: 50, MaxChargeMinor: 999_999_999},
		KRW: {Code: KRW, NumericCode: "410", MinorUnits: 0, Symbol: "₩", MinChargeMinor: 500, MaxChargeMinor: 9_999_999_999},
		VND: {Code: VND, NumericCode: "704", MinorUnits: 0, Symbol: "₫", MinChargeMinor: 1000, MaxChargeMinor: 99_999_999_999},
		CLP: {Code: CLP, NumericCode: "152", MinorUnits: 0, Symbol: "CLP$", MinChargeMinor: 500, MaxChargeMinor: 9_999_999_999},
		XOF: {Code: XOF, NumericCode: "952", MinorUnits: 0, Symbol: "CFA", MinChargeMinor: 100, MaxChargeMinor: 9_999_999_999},
		XAF: {Code: XAF, NumericCode: "950", MinorUnits: 0, Symbol: "FCFA", MinChargeMinor: 100, MaxChargeMinor: 9_999_999_999},
		RWF: {Code: RWF, NumericCode: "646", MinorUnits: 0, Symbol: "FRw", MinChargeMinor: 100, MaxChargeMinor: 9_999_999_999},
		UGX: {Code: UGX, NumericCode: "800", MinorUnits: 0, Symbol: "USh", MinChargeMinor: 500, MaxChargeMinor: 9_999_999_999},

		// 3-decimal currencies
		BHD: {Code: BHD, NumericCode: "048", MinorUnits: 3, Symbol: ".د.ب", MinChargeMinor: 100, MaxChargeMinor: 99_999_999},
		KWD: {Code: KWD, NumericCode: "414", MinorUnits: 3, Symbol: "د.ك", MinChargeMinor: 100, MaxChargeMinor: 99_999_999},
		OMR: {Code: OMR, NumericCode: "512", MinorUnits: 3, Symbol: "ر.ع.", MinChargeMinor: 100, MaxChargeMinor: 99_999_999},
		JOD: {Code: JOD, NumericCode: "400", MinorUnits: 3, Symbol: "د.ا", MinChargeMinor: 100, MaxChargeMinor: 99_999_999},
		TND: {Code: TND, NumericCode: "788", MinorUnits: 3, Symbol: "د.ت", MinChargeMinor: 100, MaxChargeMinor: 99_999_999},
	}
)

// LookupCurrency returns the CurrencyInfo for code (case-insensitive).
func LookupCurrency(code Currency) (CurrencyInfo, bool) {
	norm := Currency(strings.ToUpper(strings.TrimSpace(string(code))))
	currencyMu.RLock()
	info, ok := currencyRegistry[norm]
	currencyMu.RUnlock()
	return info, ok
}

// RegisterCurrency registers or updates a custom ISO 4217 currency definition.
func RegisterCurrency(info CurrencyInfo) error {
	code := Currency(strings.ToUpper(strings.TrimSpace(string(info.Code))))
	if len(code) != 3 || info.MinorUnits < 0 || info.MinorUnits > 6 {
		return fmt.Errorf("%w: invalid currency code %q or minor units %d", ErrUnsupportedCurrency, info.Code, info.MinorUnits)
	}
	for i := 0; i < 3; i++ {
		if code[i] < 'A' || code[i] > 'Z' {
			return fmt.Errorf("%w: currency code %q must be 3 ASCII letters", ErrUnsupportedCurrency, info.Code)
		}
	}
	info.Code = code
	if info.MaxChargeMinor <= 0 {
		info.MaxChargeMinor = 9_999_999_999
	}
	currencyMu.Lock()
	currencyRegistry[code] = info
	currencyMu.Unlock()
	return nil
}

// RoundingMode specifies deterministic rounding behavior for basis-point fees, taxes, and FX conversions.
type RoundingMode uint8

const (
	// RoundHalfEven rounds ties to the nearest even integer (banker's rounding, default).
	RoundHalfEven RoundingMode = iota
	// RoundHalfUp rounds ties away from zero.
	RoundHalfUp
	// RoundDown truncates toward zero.
	RoundDown
	// RoundUp rounds away from zero.
	RoundUp
)

// Money represents an exact monetary value in the minor unit of its ISO 4217 currency
// (e.g., 1999 USD = $19.99, 1500 JPY = ¥1500, 1250 KWD = 1.250 KWD).
// Floating-point numbers are never used for monetary storage or arithmetic.
type Money struct {
	Amount   int64    `json:"amount"`
	Currency Currency `json:"currency"`
}

// NewMoney constructs a validated Money value in minor units.
func NewMoney(amountMinor int64, currency Currency) (Money, error) {
	info, ok := LookupCurrency(currency)
	if !ok {
		return Money{}, fmt.Errorf("%w: %q", ErrUnsupportedCurrency, currency)
	}
	return Money{
		Amount:   amountMinor,
		Currency: info.Code,
	}, nil
}

// MustMoney constructs a validated Money value or panics if currency is unsupported.
func MustMoney(amountMinor int64, currency Currency) Money {
	m, err := NewMoney(amountMinor, currency)
	if err != nil {
		panic(err)
	}
	return m
}

// ZeroMoney returns 0 in the given currency.
func ZeroMoney(currency Currency) (Money, error) {
	return NewMoney(0, currency)
}

// IsZero reports whether the monetary amount is zero.
func (m Money) IsZero() bool {
	return m.Amount == 0
}

// IsPositive reports whether the monetary amount is strictly greater than zero.
func (m Money) IsPositive() bool {
	return m.Amount > 0
}

// IsNegative reports whether the monetary amount is strictly less than zero.
func (m Money) IsNegative() bool {
	return m.Amount < 0
}

// ValidatePositiveCharge checks that m has a registered currency, is strictly positive,
// and lies within the currency's configured [MinChargeMinor, MaxChargeMinor] bounds.
func (m Money) ValidatePositiveCharge() error {
	info, ok := LookupCurrency(m.Currency)
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnsupportedCurrency, m.Currency)
	}
	if m.Amount <= 0 {
		return fmt.Errorf("%w: amount must be positive (got %d %s)", ErrInvalidAmount, m.Amount, info.Code)
	}
	if info.MinChargeMinor > 0 && m.Amount < info.MinChargeMinor {
		return fmt.Errorf("%w: amount %d %s is below minimum charge %d", ErrInvalidAmount, m.Amount, info.Code, info.MinChargeMinor)
	}
	if info.MaxChargeMinor > 0 && m.Amount > info.MaxChargeMinor {
		return fmt.Errorf("%w: amount %d %s exceeds maximum charge %d", ErrInvalidAmount, m.Amount, info.Code, info.MaxChargeMinor)
	}
	return nil
}

// ParseDecimalMoney parses an exact decimal string (such as "19.99", "1500", "-4.50", or "1.250")
// into minor units for the given currency without using floating-point arithmetic.
// It rejects strings with more fractional digits than the currency's MinorUnits.
func ParseDecimalMoney(decimalStr string, currency Currency) (Money, error) {
	info, ok := LookupCurrency(currency)
	if !ok {
		return Money{}, fmt.Errorf("%w: %q", ErrUnsupportedCurrency, currency)
	}
	s := strings.TrimSpace(decimalStr)
	if s == "" {
		return Money{}, fmt.Errorf("%w: empty decimal string", ErrInvalidAmount)
	}

	neg := false
	if strings.HasPrefix(s, "-") {
		neg = true
		s = s[1:]
	} else if strings.HasPrefix(s, "+") {
		s = s[1:]
	}
	if s == "" {
		return Money{}, fmt.Errorf("%w: missing digits in %q", ErrInvalidAmount, decimalStr)
	}

	wholePart := s
	fracPart := ""
	if dot := strings.IndexByte(s, '.'); dot >= 0 {
		if strings.IndexByte(s[dot+1:], '.') >= 0 {
			return Money{}, fmt.Errorf("%w: multiple decimal points in %q", ErrInvalidAmount, decimalStr)
		}
		wholePart = s[:dot]
		fracPart = s[dot+1:]
		if info.MinorUnits == 0 && fracPart != "" {
			return Money{}, fmt.Errorf("%w: currency %s has 0 decimal places, cannot parse fractional %q", ErrInvalidAmount, info.Code, decimalStr)
		}
		if len(fracPart) > info.MinorUnits {
			return Money{}, fmt.Errorf("%w: %q exceeds %d decimal places for %s", ErrInvalidAmount, decimalStr, info.MinorUnits, info.Code)
		}
	}

	if wholePart == "" && fracPart == "" {
		return Money{}, fmt.Errorf("%w: invalid decimal %q", ErrInvalidAmount, decimalStr)
	}
	if wholePart == "" {
		wholePart = "0"
	}
	for i := 0; i < len(wholePart); i++ {
		if wholePart[i] < '0' || wholePart[i] > '9' {
			return Money{}, fmt.Errorf("%w: non-digit in whole part of %q", ErrInvalidAmount, decimalStr)
		}
	}
	for i := 0; i < len(fracPart); i++ {
		if fracPart[i] < '0' || fracPart[i] > '9' {
			return Money{}, fmt.Errorf("%w: non-digit in fractional part of %q", ErrInvalidAmount, decimalStr)
		}
	}

	for len(fracPart) < info.MinorUnits {
		fracPart += "0"
	}

	combined := wholePart + fracPart
	uval, err := strconv.ParseUint(combined, 10, 64)
	if err != nil || uval > uint64(math.MaxInt64) {
		return Money{}, fmt.Errorf("%w: decimal %q overflows int64 minor units", ErrMoneyOverflow, decimalStr)
	}
	signed := int64(uval)
	if neg {
		signed = -signed
	}
	return Money{Amount: signed, Currency: info.Code}, nil
}

// FormatDecimal returns the exact decimal representation of m without currency symbol
// (e.g., "19.99" for 1999 USD, "1500" for 1500 JPY, "1.250" for 1250 KWD).
func (m Money) FormatDecimal() string {
	info, ok := LookupCurrency(m.Currency)
	if !ok || info.MinorUnits == 0 {
		return strconv.FormatInt(m.Amount, 10)
	}

	neg := m.Amount < 0
	var abs uint64
	if m.Amount == math.MinInt64 {
		abs = uint64(math.MaxInt64) + 1
	} else if neg {
		abs = uint64(-m.Amount)
	} else {
		abs = uint64(m.Amount)
	}

	scale := uint64(1)
	for i := 0; i < info.MinorUnits; i++ {
		scale *= 10
	}
	whole := abs / scale
	frac := abs % scale
	fracStr := strconv.FormatUint(frac, 10)
	for len(fracStr) < info.MinorUnits {
		fracStr = "0" + fracStr
	}

	prefix := ""
	if neg {
		prefix = "-"
	}
	return prefix + strconv.FormatUint(whole, 10) + "." + fracStr
}

// String returns "<FormatDecimal> <Currency>", e.g. "19.99 USD".
func (m Money) String() string {
	return m.FormatDecimal() + " " + string(m.Currency)
}

// Add returns m + other, checking currency compatibility and 64-bit integer overflow.
func (m Money) Add(other Money) (Money, error) {
	if err := ensureSameCurrency(m.Currency, other.Currency); err != nil {
		return Money{}, err
	}
	if (other.Amount > 0 && m.Amount > math.MaxInt64-other.Amount) ||
		(other.Amount < 0 && m.Amount < math.MinInt64-other.Amount) {
		return Money{}, ErrMoneyOverflow
	}
	return Money{
		Amount:   m.Amount + other.Amount,
		Currency: Currency(strings.ToUpper(string(m.Currency))),
	}, nil
}

// Sub returns m - other, checking currency compatibility and 64-bit integer overflow.
func (m Money) Sub(other Money) (Money, error) {
	if err := ensureSameCurrency(m.Currency, other.Currency); err != nil {
		return Money{}, err
	}
	if (other.Amount < 0 && m.Amount > math.MaxInt64+other.Amount) ||
		(other.Amount > 0 && m.Amount < math.MinInt64+other.Amount) {
		return Money{}, ErrMoneyOverflow
	}
	return Money{
		Amount:   m.Amount - other.Amount,
		Currency: Currency(strings.ToUpper(string(m.Currency))),
	}, nil
}

// MultiplyInt multiplies m by an integer quantity/factor with overflow detection.
func (m Money) MultiplyInt(factor int64) (Money, error) {
	info, ok := LookupCurrency(m.Currency)
	if !ok {
		return Money{}, fmt.Errorf("%w: %q", ErrUnsupportedCurrency, m.Currency)
	}
	if m.Amount == 0 || factor == 0 {
		return Money{Amount: 0, Currency: info.Code}, nil
	}
	if (m.Amount == -1 && factor == math.MinInt64) || (factor == -1 && m.Amount == math.MinInt64) {
		return Money{}, ErrMoneyOverflow
	}
	res := m.Amount * factor
	if res/factor != m.Amount {
		return Money{}, ErrMoneyOverflow
	}
	return Money{Amount: res, Currency: info.Code}, nil
}

// MultiplyBasisPoints computes (m * bps) / 10000 using exact arbitrary-precision intermediate
// integers and the specified RoundingMode (10000 bps = 100.00%, 250 bps = 2.50%).
func (m Money) MultiplyBasisPoints(bps int64, mode RoundingMode) (Money, error) {
	info, ok := LookupCurrency(m.Currency)
	if !ok {
		return Money{}, fmt.Errorf("%w: %q", ErrUnsupportedCurrency, m.Currency)
	}
	if bps < 0 {
		return Money{}, fmt.Errorf("%w: basis points cannot be negative (%d)", ErrInvalidAmount, bps)
	}
	rounded, err := divideBigRational(m.Amount, bps, 10000, mode)
	if err != nil {
		return Money{}, err
	}
	return Money{Amount: rounded, Currency: info.Code}, nil
}

// Allocate splits m across positive integer weights/ratios without losing or inventing
// a single minor unit (Foemmel's conundrum). The sum of the returned slice always equals m.Amount.
func (m Money) Allocate(ratios []int64) ([]Money, error) {
	info, ok := LookupCurrency(m.Currency)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedCurrency, m.Currency)
	}
	if len(ratios) == 0 {
		return nil, fmt.Errorf("%w: Allocate requires at least one ratio", ErrInvalidAmount)
	}
	var totalWeight int64
	for _, r := range ratios {
		if r < 0 {
			return nil, fmt.Errorf("%w: Allocate ratio cannot be negative (%d)", ErrInvalidAmount, r)
		}
		if totalWeight > math.MaxInt64-r {
			return nil, ErrMoneyOverflow
		}
		totalWeight += r
	}
	if totalWeight == 0 {
		return nil, fmt.Errorf("%w: sum of Allocate ratios must be > 0", ErrInvalidAmount)
	}

	out := make([]Money, len(ratios))
	sign := int64(1)
	absAmount := m.Amount
	if absAmount < 0 {
		if absAmount == math.MinInt64 {
			return nil, ErrMoneyOverflow
		}
		sign = -1
		absAmount = -absAmount
	}

	bigAbs := big.NewInt(absAmount)
	bigTotal := big.NewInt(totalWeight)
	var distributed int64

	for i, r := range ratios {
		prod := new(big.Int).Mul(bigAbs, big.NewInt(r))
		quot := new(big.Int).Quo(prod, bigTotal)
		share := quot.Int64()
		out[i] = Money{Amount: share, Currency: info.Code}
		distributed += share
	}

	remainder := absAmount - distributed
	idx := 0
	for remainder > 0 {
		if ratios[idx] > 0 {
			out[idx].Amount++
			remainder--
		}
		idx = (idx + 1) % len(ratios)
	}

	if sign < 0 {
		for i := range out {
			out[i].Amount = -out[i].Amount
		}
	}
	return out, nil
}

func divideBigRational(value, numerator, denominator int64, mode RoundingMode) (int64, error) {
	if denominator <= 0 {
		return 0, fmt.Errorf("%w: denominator must be > 0", ErrInvalidAmount)
	}
	prod := new(big.Int).Mul(big.NewInt(value), big.NewInt(numerator))
	neg := prod.Sign() < 0
	absProd := new(big.Int).Abs(prod)
	bigDen := big.NewInt(denominator)

	quot := new(big.Int)
	rem := new(big.Int)
	quot.QuoRem(absProd, bigDen, rem)

	if rem.Sign() != 0 {
		twiceRem := new(big.Int).Mul(rem, big.NewInt(2))
		cmp := twiceRem.Cmp(bigDen)
		inc := false
		switch mode {
		case RoundDown:
			inc = false
		case RoundUp:
			inc = true
		case RoundHalfUp:
			inc = cmp >= 0
		case RoundHalfEven:
			if cmp > 0 {
				inc = true
			} else if cmp == 0 {
				// Round to even
				lastBit := quot.Bit(0)
				inc = lastBit == 1
			}
		}
		if inc {
			quot.Add(quot, big.NewInt(1))
		}
	}

	if neg {
		quot.Neg(quot)
	}
	if !quot.IsInt64() {
		return 0, ErrMoneyOverflow
	}
	return quot.Int64(), nil
}

func ensureSameCurrency(a, b Currency) error {
	ca := Currency(strings.ToUpper(strings.TrimSpace(string(a))))
	cb := Currency(strings.ToUpper(strings.TrimSpace(string(b))))
	if _, ok := LookupCurrency(ca); !ok {
		return fmt.Errorf("%w: %q", ErrUnsupportedCurrency, a)
	}
	if _, ok := LookupCurrency(cb); !ok {
		return fmt.Errorf("%w: %q", ErrUnsupportedCurrency, b)
	}
	if ca != cb {
		return fmt.Errorf("%w: cannot combine %s and %s", ErrCurrencyMismatch, ca, cb)
	}
	return nil
}

type moneyJSONWire struct {
	Amount    int64    `json:"amount"`
	Currency  Currency `json:"currency"`
	Formatted string   `json:"formatted,omitempty"`
}

// MarshalJSON serializes Money with exact integer minor units, ISO currency code, and formatted decimal string.
func (m Money) MarshalJSON() ([]byte, error) {
	if m.Currency == "" && m.Amount == 0 {
		return json.Marshal(moneyJSONWire{})
	}
	return json.Marshal(moneyJSONWire{
		Amount:    m.Amount,
		Currency:  m.Currency,
		Formatted: m.FormatDecimal(),
	})
}

// UnmarshalJSON deserializes Money and validates its currency and optional formatted representation.
func (m *Money) UnmarshalJSON(data []byte) error {
	var wire moneyJSONWire
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	if strings.TrimSpace(string(wire.Currency)) == "" && wire.Amount == 0 {
		*m = Money{}
		return nil
	}
	val, err := NewMoney(wire.Amount, wire.Currency)
	if err != nil {
		return err
	}
	if wire.Formatted != "" {
		parsed, err := ParseDecimalMoney(wire.Formatted, val.Currency)
		if err != nil || parsed.Amount != val.Amount {
			return fmt.Errorf("%w: JSON formatted value %q does not match minor unit amount %d %s", ErrInvalidAmount, wire.Formatted, val.Amount, val.Currency)
		}
	}
	*m = val
	return nil
}

// ExchangeRate represents an explicit, auditable foreign-exchange quote between two currencies.
// Numerator and Denominator express the major-unit ratio: 1 Major(SourceCurrency) = (Numerator / Denominator) Major(TargetCurrency).
type ExchangeRate struct {
	QuoteID        string    `json:"quote_id"`
	SourceCurrency Currency  `json:"source_currency"`
	TargetCurrency Currency  `json:"target_currency"`
	Numerator      int64     `json:"numerator"`
	Denominator    int64     `json:"denominator"`
	QuotedAt       time.Time `json:"quoted_at"`
	ExpiresAt      time.Time `json:"expires_at"`
}

// ConversionTrace records an immutable audit trail whenever currency conversion is performed.
type ConversionTrace struct {
	QuoteID        string       `json:"quote_id"`
	Source         Money        `json:"source"`
	Target         Money        `json:"target"`
	Numerator      int64        `json:"numerator"`
	Denominator    int64        `json:"denominator"`
	Rounding       RoundingMode `json:"rounding"`
	ConvertedAtUTC time.Time    `json:"converted_at_utc"`
}

// ConvertMoney converts src from rate.SourceCurrency into rate.TargetCurrency, accounting for
// differences in MinorUnits (e.g., USD 2 decimals -> JPY 0 decimals or KWD 3 decimals)
// using exact rational arithmetic and the specified RoundingMode.
func ConvertMoney(src Money, rate ExchangeRate, mode RoundingMode, now time.Time) (Money, ConversionTrace, error) {
	srcInfo, ok1 := LookupCurrency(src.Currency)
	if !ok1 {
		return Money{}, ConversionTrace{}, fmt.Errorf("%w: %q", ErrUnsupportedCurrency, src.Currency)
	}
	rateSrc, ok2 := LookupCurrency(rate.SourceCurrency)
	rateDst, ok3 := LookupCurrency(rate.TargetCurrency)
	if !ok2 || !ok3 {
		return Money{}, ConversionTrace{}, fmt.Errorf("%w: invalid rate currency pair %s->%s", ErrUnsupportedCurrency, rate.SourceCurrency, rate.TargetCurrency)
	}
	if srcInfo.Code != rateSrc.Code {
		return Money{}, ConversionTrace{}, fmt.Errorf("%w: source money is %s but quote expects %s", ErrCurrencyMismatch, srcInfo.Code, rateSrc.Code)
	}
	if rate.Numerator <= 0 || rate.Denominator <= 0 {
		return Money{}, ConversionTrace{}, fmt.Errorf("%w: exchange rate numerator and denominator must be > 0", ErrInvalidAmount)
	}
	if !rate.ExpiresAt.IsZero() && now.After(rate.ExpiresAt) {
		return Money{}, ConversionTrace{}, fmt.Errorf("%w: exchange rate quote %q expired at %s", ErrInvalidAmount, rate.QuoteID, rate.ExpiresAt.UTC().Format(time.RFC3339))
	}

	// Adjust numerator/denominator for minor unit exponent difference:
	// targetMinor = srcMinor * Numerator * 10^(targetMinorUnits) / (Denominator * 10^(srcMinorUnits))
	num := rate.Numerator
	den := rate.Denominator
	diff := rateDst.MinorUnits - srcInfo.MinorUnits
	if diff > 0 {
		for i := 0; i < diff; i++ {
			if num > math.MaxInt64/10 {
				return Money{}, ConversionTrace{}, ErrMoneyOverflow
			}
			num *= 10
		}
	} else if diff < 0 {
		for i := 0; i < -diff; i++ {
			if den > math.MaxInt64/10 {
				return Money{}, ConversionTrace{}, ErrMoneyOverflow
			}
			den *= 10
		}
	}

	targetMinor, err := divideBigRational(src.Amount, num, den, mode)
	if err != nil {
		return Money{}, ConversionTrace{}, err
	}
	target := Money{Amount: targetMinor, Currency: rateDst.Code}
	trace := ConversionTrace{
		QuoteID:        rate.QuoteID,
		Source:         src,
		Target:         target,
		Numerator:      rate.Numerator,
		Denominator:    rate.Denominator,
		Rounding:       mode,
		ConvertedAtUTC: now.UTC(),
	}
	return target, trace, nil
}

// LineItem represents a server-priced item on a checkout or invoice.
type LineItem struct {
	SKU         string `json:"sku"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Quantity    int64  `json:"quantity"`
	UnitPrice   Money  `json:"unit_price"`
	TaxRateBPS  int64  `json:"tax_rate_bps,omitempty"` // e.g., 825 = 8.25%
}

// OrderBreakdown contains the server-calculated subtotal, tax, discount, shipping, and payable total.
type OrderBreakdown struct {
	Subtotal Money `json:"subtotal"`
	Tax      Money `json:"tax"`
	Discount Money `json:"discount"`
	Shipping Money `json:"shipping"`
	Total    Money `json:"total"`
}

// CalculateOrderTotal computes the authoritative server-side payable amount from line items,
// tax rates, discount, and shipping, ensuring client-submitted totals are never trusted blindly.
func CalculateOrderTotal(currency Currency, items []LineItem, discount Money, shipping Money, mode RoundingMode) (OrderBreakdown, error) {
	info, ok := LookupCurrency(currency)
	if !ok {
		return OrderBreakdown{}, fmt.Errorf("%w: %q", ErrUnsupportedCurrency, currency)
	}
	if len(items) == 0 {
		return OrderBreakdown{}, fmt.Errorf("%w: order must contain at least one line item", ErrInvalidAmount)
	}

	subtotal := Money{Amount: 0, Currency: info.Code}
	totalTax := Money{Amount: 0, Currency: info.Code}

	for i, item := range items {
		if item.Quantity <= 0 {
			return OrderBreakdown{}, fmt.Errorf("%w: line item %d (%q) quantity must be > 0", ErrInvalidAmount, i, item.Name)
		}
		if item.UnitPrice.Amount < 0 {
			return OrderBreakdown{}, fmt.Errorf("%w: line item %d (%q) unit price cannot be negative", ErrInvalidAmount, i, item.Name)
		}
		lineSub, err := item.UnitPrice.MultiplyInt(item.Quantity)
		if err != nil {
			return OrderBreakdown{}, err
		}
		subtotal, err = subtotal.Add(lineSub)
		if err != nil {
			return OrderBreakdown{}, err
		}
		if item.TaxRateBPS > 0 {
			lineTax, err := lineSub.MultiplyBasisPoints(item.TaxRateBPS, mode)
			if err != nil {
				return OrderBreakdown{}, err
			}
			totalTax, err = totalTax.Add(lineTax)
			if err != nil {
				return OrderBreakdown{}, err
			}
		}
	}

	if discount.Currency == "" {
		discount.Currency = info.Code
	}
	if shipping.Currency == "" {
		shipping.Currency = info.Code
	}
	if discount.Amount < 0 || shipping.Amount < 0 {
		return OrderBreakdown{}, fmt.Errorf("%w: discount and shipping cannot be negative", ErrInvalidAmount)
	}

	total, err := subtotal.Add(totalTax)
	if err != nil {
		return OrderBreakdown{}, err
	}
	total, err = total.Add(shipping)
	if err != nil {
		return OrderBreakdown{}, err
	}
	if discount.Amount > total.Amount {
		return OrderBreakdown{}, fmt.Errorf("%w: discount %s exceeds pre-discount total %s", ErrInvalidAmount, discount, total)
	}
	total, err = total.Sub(discount)
	if err != nil {
		return OrderBreakdown{}, err
	}

	return OrderBreakdown{
		Subtotal: subtotal,
		Tax:      totalTax,
		Discount: discount,
		Shipping: shipping,
		Total:    total,
	}, nil
}
