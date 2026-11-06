package rawsql

import (
	"bytes"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
)

// MaxDecimalTextLength bounds incoming decimal string parsing to prevent pathological
// big.Int allocations on hostile input.
const MaxDecimalTextLength = 1024

// Decimal is an exact arbitrary-precision base-10 fixed-point number (coef * 10^-scale)
// designed for SQL DECIMAL / NUMERIC columns, financial amounts, and exact rates without
// binary floating-point rounding or silent truncation.
//
// The zero value of Decimal represents an exact 0 (scale 0) and is valid to use directly.
// Decimal values are immutable; arithmetic methods return new Decimal values.
type Decimal struct {
	coef  *big.Int // nil means 0
	scale int32    // >= 0; number of digits after the decimal point
}

// ZeroDecimal returns an exact zero Decimal with scale 0.
func ZeroDecimal() Decimal {
	return Decimal{}
}

// NewDecimal constructs coef * 10^-scale. Negative scales normalize by multiplying
// coef by 10^(-scale) and setting scale to 0.
func NewDecimal(coef int64, scale int32) Decimal {
	bi := big.NewInt(coef)
	if scale < 0 {
		exp := new(big.Int).Exp(big.NewInt(10), big.NewInt(-int64(scale)), nil)
		bi.Mul(bi, exp)
		scale = 0
	}
	return Decimal{coef: bi, scale: scale}
}

// NewDecimalFromBigInt constructs a Decimal from a defensive copy of coef and scale.
func NewDecimalFromBigInt(coef *big.Int, scale int32) Decimal {
	if coef == nil {
		return Decimal{scale: max(scale, 0)}
	}
	cp := new(big.Int).Set(coef)
	if scale < 0 {
		exp := new(big.Int).Exp(big.NewInt(10), big.NewInt(-int64(scale)), nil)
		cp.Mul(cp, exp)
		scale = 0
	}
	return Decimal{coef: cp, scale: scale}
}

// ParseDecimal parses an exact base-10 decimal representation (optional +/-, digits,
// optional fractional digits, optional scientific exponent e/E) without floating-point
// conversion. Leading/trailing whitespace is rejected unless trimmed by caller; SQL
// wire strings have no surrounding spaces, though ASCII space trimming is applied safely.
func ParseDecimal(s string) (Decimal, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Decimal{}, errors.New("rawsql: empty decimal string")
	}
	if len(s) > MaxDecimalTextLength {
		return Decimal{}, fmt.Errorf("rawsql: decimal string length %d exceeds limit %d", len(s), MaxDecimalTextLength)
	}

	var expVal int64
	if idx := strings.IndexAny(s, "eE"); idx >= 0 {
		expPart := s[idx+1:]
		s = s[:idx]
		if s == "" || expPart == "" {
			return Decimal{}, errors.New("rawsql: malformed decimal exponent")
		}
		expDigits := expPart
		if expDigits[0] == '+' || expDigits[0] == '-' {
			expDigits = expDigits[1:]
		}
		if expDigits == "" {
			return Decimal{}, errors.New("rawsql: malformed decimal exponent")
		}
		for i := 0; i < len(expDigits); i++ {
			if expDigits[i] < '0' || expDigits[i] > '9' {
				return Decimal{}, fmt.Errorf("rawsql: invalid decimal exponent %q", expPart)
			}
		}
		biExp, ok := new(big.Int).SetString(expPart, 10)
		if !ok || !biExp.IsInt64() {
			return Decimal{}, fmt.Errorf("rawsql: invalid decimal exponent %q", expPart)
		}
		expVal = biExp.Int64()
		if expVal > 1000 || expVal < -1000 {
			return Decimal{}, fmt.Errorf("rawsql: decimal exponent %d out of supported bounds [-1000, 1000]", expVal)
		}
	}

	if s == "" {
		return Decimal{}, errors.New("rawsql: missing digits in decimal")
	}
	neg := false
	if s[0] == '+' || s[0] == '-' {
		neg = s[0] == '-'
		s = s[1:]
	}
	if s == "" {
		return Decimal{}, errors.New("rawsql: missing digits in decimal")
	}

	dotIdx := strings.IndexByte(s, '.')
	var intPart, fracPart string
	if dotIdx < 0 {
		intPart = s
	} else {
		intPart = s[:dotIdx]
		fracPart = s[dotIdx+1:]
		if strings.IndexByte(fracPart, '.') >= 0 {
			return Decimal{}, errors.New("rawsql: multiple decimal points")
		}
	}
	if intPart == "" && fracPart == "" {
		return Decimal{}, errors.New("rawsql: decimal has no digits")
	}
	for i := 0; i < len(intPart); i++ {
		if intPart[i] < '0' || intPart[i] > '9' {
			return Decimal{}, fmt.Errorf("rawsql: invalid digit %q in decimal", intPart[i])
		}
	}
	for i := 0; i < len(fracPart); i++ {
		if fracPart[i] < '0' || fracPart[i] > '9' {
			return Decimal{}, fmt.Errorf("rawsql: invalid fractional digit %q in decimal", fracPart[i])
		}
	}

	digits := intPart + fracPart
	coef, ok := new(big.Int).SetString(digits, 10)
	if !ok {
		return Decimal{}, errors.New("rawsql: failed parsing decimal digits")
	}
	if neg && coef.Sign() != 0 {
		coef.Neg(coef)
	}

	effectiveScale := int64(len(fracPart)) - expVal
	if effectiveScale < 0 {
		mul := new(big.Int).Exp(big.NewInt(10), big.NewInt(-effectiveScale), nil)
		coef.Mul(coef, mul)
		effectiveScale = 0
	}
	return Decimal{
		coef:  coef,
		scale: int32(effectiveScale),
	}, nil
}

// MustDecimal parses s via ParseDecimal and panics if s is invalid. Intended for static constants/tests.
func MustDecimal(s string) Decimal {
	d, err := ParseDecimal(s)
	if err != nil {
		panic(err)
	}
	return d
}

// MustParseDecimal is an alias for MustDecimal.
func MustParseDecimal(s string) Decimal {
	return MustDecimal(s)
}

func (d Decimal) bigCoef() *big.Int {
	if d.coef == nil {
		return new(big.Int)
	}
	return d.coef
}

// Scale returns the number of fractional decimal places preserved in d.
func (d Decimal) Scale() int32 {
	if d.scale < 0 {
		return 0
	}
	return d.scale
}

// Sign returns -1 if d < 0, 0 if d == 0, or +1 if d > 0.
func (d Decimal) Sign() int {
	if d.coef == nil {
		return 0
	}
	return d.coef.Sign()
}

// IsZero reports whether d == 0.
func (d Decimal) IsZero() bool {
	return d.Sign() == 0
}

// String formats d as an exact base-10 string preserving Scale() fractional digits.
func (d Decimal) String() string {
	scale := int(d.Scale())
	if d.coef == nil || d.coef.Sign() == 0 {
		if scale == 0 {
			return "0"
		}
		return "0." + strings.Repeat("0", scale)
	}

	neg := d.coef.Sign() < 0
	absStr := new(big.Int).Abs(d.coef).String()

	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	if scale == 0 {
		b.WriteString(absStr)
		return b.String()
	}
	if len(absStr) <= scale {
		b.WriteString("0.")
		b.WriteString(strings.Repeat("0", scale-len(absStr)))
		b.WriteString(absStr)
		return b.String()
	}
	split := len(absStr) - scale
	b.WriteString(absStr[:split])
	b.WriteByte('.')
	b.WriteString(absStr[split:])
	return b.String()
}

// NormalizedString formats d as an exact base-10 string with trailing fractional zeros trimmed.
func (d Decimal) NormalizedString() string {
	s := d.String()
	if !strings.ContainsRune(s, '.') {
		return s
	}
	s = strings.TrimRight(s, "0")
	s = strings.TrimSuffix(s, ".")
	if s == "" || s == "-0" {
		return "0"
	}
	return s
}

func alignScales(a, b Decimal) (*big.Int, *big.Int, int32) {
	sa := a.Scale()
	sb := b.Scale()
	ca := new(big.Int).Set(a.bigCoef())
	cb := new(big.Int).Set(b.bigCoef())
	if sa == sb {
		return ca, cb, sa
	}
	if sa < sb {
		mul := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(sb-sa)), nil)
		ca.Mul(ca, mul)
		return ca, cb, sb
	}
	mul := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(sa-sb)), nil)
	cb.Mul(cb, mul)
	return ca, cb, sa
}

// Cmp compares d and other numerically (-1 if d < other, 0 if d == other, +1 if d > other).
func (d Decimal) Cmp(other Decimal) int {
	ca, cb, _ := alignScales(d, other)
	return ca.Cmp(cb)
}

// Equal reports whether d and other represent the exact same numerical value.
func (d Decimal) Equal(other Decimal) bool {
	return d.Cmp(other) == 0
}

// Add returns d + other with max(d.Scale(), other.Scale()).
func (d Decimal) Add(other Decimal) Decimal {
	ca, cb, sc := alignScales(d, other)
	ca.Add(ca, cb)
	return Decimal{coef: ca, scale: sc}
}

// Sub returns d - other with max(d.Scale(), other.Scale()).
func (d Decimal) Sub(other Decimal) Decimal {
	ca, cb, sc := alignScales(d, other)
	ca.Sub(ca, cb)
	return Decimal{coef: ca, scale: sc}
}

// Mul returns d * other with scale d.Scale() + other.Scale().
func (d Decimal) Mul(other Decimal) Decimal {
	prod := new(big.Int).Mul(d.bigCoef(), other.bigCoef())
	return Decimal{coef: prod, scale: d.Scale() + other.Scale()}
}

// RoundHalfUp rounds d to targetScale (>= 0) fractional places using standard half-away-from-zero rounding.
func (d Decimal) RoundHalfUp(targetScale int32) Decimal {
	if targetScale < 0 {
		targetScale = 0
	}
	cur := d.Scale()
	if cur == targetScale {
		return NewDecimalFromBigInt(d.coef, cur)
	}
	if cur < targetScale {
		mul := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(targetScale-cur)), nil)
		out := new(big.Int).Mul(d.bigCoef(), mul)
		return Decimal{coef: out, scale: targetScale}
	}
	diff := int64(cur - targetScale)
	div := new(big.Int).Exp(big.NewInt(10), big.NewInt(diff), nil)
	half := new(big.Int).Quo(div, big.NewInt(2))

	absCoef := new(big.Int).Abs(d.bigCoef())
	q, r := new(big.Int).QuoRem(absCoef, div, new(big.Int))
	if r.Cmp(half) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	if d.Sign() < 0 && q.Sign() != 0 {
		q.Neg(q)
	}
	return Decimal{coef: q, scale: targetScale}
}

// Int64Exact returns d as an int64 ONLY if d has zero fractional remainder and fits in int64.
func (d Decimal) Int64Exact() (int64, error) {
	if d.coef == nil || d.coef.Sign() == 0 {
		return 0, nil
	}
	sc := d.Scale()
	val := new(big.Int).Set(d.coef)
	if sc > 0 {
		div := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(sc)), nil)
		q, r := new(big.Int).QuoRem(val, div, new(big.Int))
		if r.Sign() != 0 {
			return 0, fmt.Errorf("%w: decimal %s has non-zero fractional digits", ErrPrecisionLoss, d.String())
		}
		val = q
	}
	if !val.IsInt64() {
		return 0, fmt.Errorf("%w: decimal %s exceeds int64 range", ErrOverflow, d.String())
	}
	return val.Int64(), nil
}

// Value implements database/sql/driver.Valuer by emitting the exact base-10 string
// so SQL drivers bind DECIMAL/NUMERIC parameters without float64 conversion.
func (d Decimal) Value() (driver.Value, error) {
	return d.String(), nil
}

// Scan implements database/sql.Scanner. Binary floats are rejected with ErrPrecisionLoss
// so accidental float64 driver outputs cannot silently corrupt exact decimal values.
func (d *Decimal) Scan(src any) error {
	if d == nil {
		return errors.New("rawsql: Decimal.Scan on nil pointer")
	}
	switch v := src.(type) {
	case nil:
		return fmt.Errorf("%w: use Null[Decimal] or *Decimal for nullable DECIMAL columns", ErrNullValue)
	case string:
		parsed, err := ParseDecimal(v)
		if err != nil {
			return err
		}
		*d = parsed
		return nil
	case []byte:
		parsed, err := ParseDecimal(string(v))
		if err != nil {
			return err
		}
		*d = parsed
		return nil
	case int64:
		*d = NewDecimal(v, 0)
		return nil
	case int:
		*d = NewDecimal(int64(v), 0)
		return nil
	case uint64:
		bi := new(big.Int).SetUint64(v)
		*d = Decimal{coef: bi, scale: 0}
		return nil
	case float64, float32:
		return fmt.Errorf("%w: refusing to scan %T into Decimal", ErrPrecisionLoss, src)
	default:
		return fmt.Errorf("rawsql: unsupported source type %T for Decimal", src)
	}
}

// MarshalText encodes Decimal as exact UTF-8 digits.
func (d Decimal) MarshalText() ([]byte, error) {
	return []byte(d.String()), nil
}

// UnmarshalText decodes exact UTF-8 digits into d.
func (d *Decimal) UnmarshalText(text []byte) error {
	parsed, err := ParseDecimal(string(text))
	if err != nil {
		return err
	}
	*d = parsed
	return nil
}

// MarshalJSON encodes Decimal as a JSON string literal ("123.45") to prevent IEEE-754
// JSON number precision loss in JavaScript consumers.
func (d Decimal) MarshalJSON() ([]byte, error) {
	return json.Marshal(d.String())
}

// UnmarshalJSON accepts either a JSON string ("123.45") or a raw JSON number token (123.45)
// parsed directly from its exact source digits without float64 intermediates.
func (d *Decimal) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		return fmt.Errorf("%w: JSON null into non-nullable Decimal", ErrNullValue)
	}
	if len(trimmed) >= 2 && trimmed[0] == '"' && trimmed[len(trimmed)-1] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		return d.UnmarshalText([]byte(s))
	}
	return d.UnmarshalText(trimmed)
}
