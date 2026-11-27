// Provenance: First-party RawGo BSON 1.1 implementation incorporated from primitives/bson/decimal128.go
// and maintained independently within github.com/ericsonweah/rawgo/primitives/rawmongo per AGENTS.md.
package rawmongo

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"math/big"
	"math/bits"
	"strconv"
	"strings"
)

// IEEE 754-2008 binary integer significand (BID) constants for decimal128.
const (
	d128SignBit         uint64 = 1 << 63
	d128CombMask        uint64 = 0x1F << 58 // Bits 62..58 (5 bits)
	d128CombInf         uint64 = 0x1E << 58 // 11110 -> ±Infinity
	d128CombNaN         uint64 = 0x1F << 58 // 11111 -> quiet/signaling NaN
	d128SignalingNaNBit uint64 = 1 << 57    // Bit 57 distinguishes sNaN from qNaN
	d128LargeCombMask   uint64 = 0x3 << 61  // Bits 62..61 == 11

	d128ExpBias   = 6176
	d128MinExp    = -6176
	d128MaxExp    = 6111
	d128MaxAdjExp = 6144
	d128MaxDigits = 34

	// 10^34 - 1 = 0x0001ed09bead87c0_378d8e63ffffffff
	d128MaxSigHi uint64 = 0x0001ed09bead87c0
	d128MaxSigLo uint64 = 0x378d8e63ffffffff

	// 10^33 = 0x0000314dc6448d93_38c15b0a00000000
	d128Pow33Hi uint64 = 0x0000314dc6448d93
	d128Pow33Lo uint64 = 0x38c15b0a00000000
)

// Canonical IEEE 754-2008 Decimal128 constants.
var (
	Decimal128Zero   = Decimal128{high: uint64(d128ExpBias) << 49, low: 0}
	Decimal128NaN    = Decimal128{high: d128CombNaN, low: 0}
	Decimal128PosInf = Decimal128{high: d128CombInf, low: 0}
	Decimal128NegInf = Decimal128{high: d128SignBit | d128CombInf, low: 0}
)

// Decimal128 represents an IEEE 754-2008 128-bit decimal floating-point value (BSON type 0x13)
// encoded using Binary Integer Decimal (BID) representation.
// It provides 34 decimal digits of significand precision and an exponent range of 10^-6143 to 10^+6144.
type Decimal128 struct {
	high uint64
	low  uint64
}

// NewDecimal128 constructs a Decimal128 from its high (bits 127..64) and low (bits 63..0) 64-bit words.
func NewDecimal128(high, low uint64) Decimal128 {
	return Decimal128{high: high, low: low}
}

// Decimal128FromWireBytes decodes a 16-byte little-endian BSON Decimal128 wire payload.
func Decimal128FromWireBytes(b [16]byte) Decimal128 {
	low := binary.LittleEndian.Uint64(b[0:8])
	high := binary.LittleEndian.Uint64(b[8:16])
	return Decimal128{high: high, low: low}
}

// GetBytes returns the high (bits 127..64) and low (bits 63..0) 64-bit words of d.
func (d Decimal128) GetBytes() (high, low uint64) {
	return d.high, d.low
}

// WireBytes encodes d into its 16-byte little-endian BSON wire representation.
func (d Decimal128) WireBytes() [16]byte {
	var b [16]byte
	binary.LittleEndian.PutUint64(b[0:8], d.low)
	binary.LittleEndian.PutUint64(b[8:16], d.high)
	return b
}

// IsNaN reports whether d is quiet or signaling NaN.
func (d Decimal128) IsNaN() bool {
	return (d.high & d128CombMask) == d128CombNaN
}

// IsSignalingNaN reports whether d is a signaling NaN (sNaN).
func (d Decimal128) IsSignalingNaN() bool {
	return d.IsNaN() && (d.high&d128SignalingNaNBit) != 0
}

// IsInf reports whether d is infinity: +1 for +Infinity, -1 for -Infinity, or 0 otherwise.
func (d Decimal128) IsInf() int {
	if (d.high & d128CombMask) != d128CombInf {
		return 0
	}
	if (d.high & d128SignBit) != 0 {
		return -1
	}
	return 1
}

// IsNegative reports whether the sign bit (bit 127) of d is set (including -0, -Infinity, and -NaN).
func (d Decimal128) IsNegative() bool {
	return (d.high & d128SignBit) != 0
}

type u128 struct {
	hi uint64
	lo uint64
}

var d128MaxSig = u128{hi: d128MaxSigHi, lo: d128MaxSigLo}

func u128Cmp(a, b u128) int {
	if a.hi != b.hi {
		if a.hi < b.hi {
			return -1
		}
		return 1
	}
	if a.lo != b.lo {
		if a.lo < b.lo {
			return -1
		}
		return 1
	}
	return 0
}

func (u u128) isZero() bool {
	return u.hi == 0 && u.lo == 0
}

func u128Mul10Add(u u128, digit uint64) (u128, bool) {
	pLoHi, pLoLo := bits.Mul64(u.lo, 10)
	pHiHi, pHiLo := bits.Mul64(u.hi, 10)
	if pHiHi != 0 {
		return u128{}, false
	}
	lo, carry1 := bits.Add64(pLoLo, digit, 0)
	hi, carry2 := bits.Add64(pHiLo, pLoHi, carry1)
	if carry2 != 0 {
		return u128{}, false
	}
	return u128{hi: hi, lo: lo}, true
}

func u128DivRem10(u u128) (u128, uint64) {
	qHi := u.hi / 10
	rHi := u.hi % 10
	qLo, rem := bits.Div64(rHi, u.lo, 10)
	return u128{hi: qHi, lo: qLo}, rem
}

func (d Decimal128) unpack() (neg bool, sig u128, exp int, isInf bool, isNaN bool) {
	neg = (d.high & d128SignBit) != 0
	comb := d.high & d128CombMask
	if comb == d128CombNaN {
		return neg, u128{}, 0, false, true
	}
	if comb == d128CombInf {
		return neg, u128{}, 0, true, false
	}
	if (d.high & d128LargeCombMask) == d128LargeCombMask {
		// Case 2: combination bits 62..61 == 11 (and bits 60..59 != 11).
		// Biased exponent is bits 60..47 (14 bits).
		// Significand is 100 || G16 || T >= 2^113 > 10^34 - 1, which IEEE 754-2008 §3.5.2
		// mandates treating as non-canonical zero significand with preserved sign & exponent.
		biasedExp := int((d.high >> 47) & 0x3FFF)
		return neg, u128{}, biasedExp - d128ExpBias, false, false
	}
	// Case 1: combination bits 62..61 != 11.
	// Biased exponent is bits 62..49 (14 bits); significand is bits 48..0 of high + low (113 bits).
	biasedExp := int((d.high >> 49) & 0x3FFF)
	sig = u128{
		hi: d.high & 0x0001_FFFF_FFFF_FFFF,
		lo: d.low,
	}
	if u128Cmp(sig, d128MaxSig) > 0 {
		// Non-canonical BID significand > 10^34 - 1 evaluates to 0 with preserved sign & quantum.
		sig = u128{}
	}
	return neg, sig, biasedExp - d128ExpBias, false, false
}

func packDecimal128(neg bool, sig u128, exp int) Decimal128 {
	biasedExp := uint64(exp + d128ExpBias)
	high := (biasedExp << 49) | (sig.hi & 0x0001_FFFF_FFFF_FFFF)
	if neg {
		high |= d128SignBit
	}
	return Decimal128{high: high, low: sig.lo}
}

// IsZero reports whether d represents a finite zero value (regardless of sign or exponent quantum).
func (d Decimal128) IsZero() bool {
	_, sig, _, isInf, isNaN := d.unpack()
	return !isInf && !isNaN && sig.isZero()
}

// String formats d according to IEEE 754-2008 to-scientific-string and the MongoDB BSON Decimal128 specification.
func (d Decimal128) String() string {
	neg, sig, exp, isInf, isNaN := d.unpack()
	if isNaN {
		return "NaN"
	}
	if isInf {
		if neg {
			return "-Infinity"
		}
		return "Infinity"
	}

	var digitsBuf [34]byte
	n := 0
	if sig.isZero() {
		digitsBuf[33] = '0'
		n = 1
	} else {
		cur := sig
		for !cur.isZero() {
			var rem uint64
			cur, rem = u128DivRem10(cur)
			digitsBuf[33-n] = byte('0' + rem)
			n++
		}
	}
	digits := digitsBuf[34-n:]
	adjExp := exp + (n - 1)

	var out [52]byte
	pos := 0
	if neg {
		out[pos] = '-'
		pos++
	}

	if exp <= 0 && adjExp >= -6 {
		if exp == 0 {
			copy(out[pos:], digits)
			pos += n
			return string(out[:pos])
		}
		intDigits := n + exp
		if intDigits > 0 {
			copy(out[pos:], digits[:intDigits])
			pos += intDigits
			out[pos] = '.'
			pos++
			copy(out[pos:], digits[intDigits:])
			pos += n - intDigits
			return string(out[:pos])
		}
		out[pos] = '0'
		pos++
		out[pos] = '.'
		pos++
		leadingZeros := -intDigits
		for i := 0; i < leadingZeros; i++ {
			out[pos] = '0'
			pos++
		}
		copy(out[pos:], digits)
		pos += n
		return string(out[:pos])
	}

	// Scientific notation: d[.ddd]E(+|-)exp
	out[pos] = digits[0]
	pos++
	if n > 1 {
		out[pos] = '.'
		pos++
		copy(out[pos:], digits[1:])
		pos += n - 1
	}
	out[pos] = 'E'
	pos++
	if adjExp >= 0 {
		out[pos] = '+'
		pos++
	} else {
		out[pos] = '-'
		pos++
		adjExp = -adjExp
	}
	b := strconv.AppendInt(out[:pos], int64(adjExp), 10)
	return string(b)
}

// ParseDecimal128 parses s into an IEEE 754-2008 Decimal128 strictly per the MongoDB BSON
// Decimal128 specification, rejecting syntax errors, exponent overflow/underflow, and strings
// whose non-zero precision cannot be represented exactly in 34 decimal digits.
func ParseDecimal128(s string) (Decimal128, error) {
	return parseDecimal128(s, false)
}

// ParseDecimal128Rounded parses s into a Decimal128 using IEEE 754-2008 round-ties-to-even
// when s has more than 34 significant digits or requires subnormal rounding.
func ParseDecimal128Rounded(s string) (Decimal128, error) {
	return parseDecimal128(s, true)
}

// MustParseDecimal128 parses s via ParseDecimal128 and panics if s is invalid.
func MustParseDecimal128(s string) Decimal128 {
	d, err := ParseDecimal128(s)
	if err != nil {
		panic(err)
	}
	return d
}

func parseDecimal128(s string, allowRounding bool) (Decimal128, error) {
	if len(s) == 0 {
		return Decimal128{}, ErrDecimal128Syntax
	}

	idx := 0
	neg := false
	switch s[0] {
	case '+':
		idx++
	case '-':
		neg = true
		idx++
	}
	if idx >= len(s) {
		return Decimal128{}, ErrDecimal128Syntax
	}

	rest := s[idx:]
	if len(rest) >= 3 && ( rest[0] == 'n' || rest[0] == 'N' || rest[0] == 's' || rest[0] == 'S' || rest[0] == 'i' || rest[0] == 'I') {
		switch {
		case strings.EqualFold(rest, "nan") || strings.EqualFold(rest, "snan"):
			return Decimal128NaN, nil
		case strings.EqualFold(rest, "inf") || strings.EqualFold(rest, "infinity"):
			if neg {
				return Decimal128NegInf, nil
			}
			return Decimal128PosInf, nil
		default:
			return Decimal128{}, ErrDecimal128Syntax
		}
	}

	// Scan significand digits and optional single decimal point.
	var sigBuf [64]byte
	var extraNonZero bool
	var roundDigit byte
	sigLen := 0
	totalSigDigits := 0 // Digits starting from first non-zero digit
	seenDigit := false
	seenDot := false
	fracDigits := 0

	for idx < len(s) {
		ch := s[idx]
		if ch >= '0' && ch <= '9' {
			seenDigit = true
			if seenDot {
				fracDigits++
			}
			if totalSigDigits > 0 || ch != '0' {
				totalSigDigits++
				if sigLen < len(sigBuf) {
					sigBuf[sigLen] = ch - '0'
					sigLen++
				} else if ch != '0' {
					extraNonZero = true
				}
			}
			idx++
			continue
		}
		if ch == '.' {
			if seenDot {
				return Decimal128{}, ErrDecimal128Syntax
			}
			seenDot = true
			idx++
			continue
		}
		break
	}

	if !seenDigit {
		return Decimal128{}, ErrDecimal128Syntax
	}

	// Optional exponent ('e' or 'E')
	parsedExp := 0
	if idx < len(s) {
		if s[idx] != 'e' && s[idx] != 'E' {
			return Decimal128{}, ErrDecimal128Syntax
		}
		idx++
		if idx >= len(s) {
			return Decimal128{}, ErrDecimal128Syntax
		}
		expNeg := false
		if s[idx] == '+' {
			idx++
		} else if s[idx] == '-' {
			expNeg = true
			idx++
		}
		if idx >= len(s) {
			return Decimal128{}, ErrDecimal128Syntax
		}
		for idx < len(s) {
			ch := s[idx]
			if ch < '0' || ch > '9' {
				return Decimal128{}, ErrDecimal128Syntax
			}
			if parsedExp < 10_000_000 {
				parsedExp = parsedExp*10 + int(ch-'0')
			}
			idx++
		}
		if expNeg {
			parsedExp = -parsedExp
		}
	}

	exp := parsedExp - fracDigits

	// Handle zero significand.
	if totalSigDigits == 0 {
		if exp > d128MaxExp {
			exp = d128MaxExp
		} else if exp < d128MinExp {
			exp = d128MinExp
		}
		return packDecimal128(neg, u128{}, exp), nil
	}

	// Handle > 34 digits starting at first non-zero digit.
	if totalSigDigits > d128MaxDigits {
		droppedCount := totalSigDigits - d128MaxDigits
		exp += droppedCount
		if sigLen > d128MaxDigits {
			roundDigit = sigBuf[d128MaxDigits]
			for i := d128MaxDigits + 1; i < sigLen; i++ {
				if sigBuf[i] != 0 {
					extraNonZero = true
					break
				}
			}
		}
		hasLostNonZero := roundDigit != 0 || extraNonZero
		if hasLostNonZero && !allowRounding {
			return Decimal128{}, ErrDecimal128Inexact
		}
		sigLen = d128MaxDigits
	}

	// Build 34-digit u128 significand.
	var sig u128
	for i := 0; i < sigLen; i++ {
		sig, _ = u128Mul10Add(sig, uint64(sigBuf[i]))
	}

	if allowRounding && (roundDigit > 5 || (roundDigit == 5 && (extraNonZero || (sig.lo&1) == 1))) {
		lo, carry := bits.Add64(sig.lo, 1, 0)
		hi, _ := bits.Add64(sig.hi, 0, carry)
		sig = u128{hi: hi, lo: lo}
		if u128Cmp(sig, d128MaxSig) > 0 {
			sig = u128{hi: d128Pow33Hi, lo: d128Pow33Lo}
			exp++
		}
	} else {
		roundDigit = 0
		extraNonZero = false
	}

	adjExp := exp + (sigLen - 1)
	if adjExp > d128MaxAdjExp {
		return Decimal128{}, ErrDecimal128Range
	}

	// Clamp large exponents (exp > 6111 while adjExp <= 6144) by shifting trailing zeros into sig.
	for exp > d128MaxExp {
		var ok bool
		sig, ok = u128Mul10Add(sig, 0)
		if !ok || u128Cmp(sig, d128MaxSig) > 0 {
			return Decimal128{}, ErrDecimal128Range
		}
		exp--
		sigLen++
	}

	// Subnormal / tiny exponent clamping (exp < -6176).
	if exp < d128MinExp {
		shift := d128MinExp - exp
		if shift > d128MaxDigits+1 {
			if !allowRounding {
				return Decimal128{}, ErrDecimal128Range
			}
			return packDecimal128(neg, u128{}, d128MinExp), nil
		}
		var lastRem uint64
		var sticky bool
		for i := 0; i < shift; i++ {
			if lastRem != 0 {
				sticky = true
			}
			sig, lastRem = u128DivRem10(sig)
		}
		if (lastRem != 0 || sticky) && !allowRounding {
			return Decimal128{}, ErrDecimal128Range
		}
		if allowRounding && (lastRem > 5 || (lastRem == 5 && (sticky || (sig.lo&1) == 1))) {
			lo, carry := bits.Add64(sig.lo, 1, 0)
			hi, _ := bits.Add64(sig.hi, 0, carry)
			sig = u128{hi: hi, lo: lo}
		}
		exp = d128MinExp
	}

	return packDecimal128(neg, sig, exp), nil
}

// Decimal128FromInt64 converts a signed 64-bit integer to an exact Decimal128 with exponent 0.
func Decimal128FromInt64(v int64) Decimal128 {
	neg := v < 0
	var mag uint64
	if neg {
		mag = uint64(^v) + 1
	} else {
		mag = uint64(v)
	}
	return packDecimal128(neg, u128{hi: 0, lo: mag}, 0)
}

// Decimal128FromFloat64 converts a float64 to a Decimal128 via its shortest exact decimal representation.
func Decimal128FromFloat64(v float64) (Decimal128, error) {
	if math.IsNaN(v) {
		return Decimal128NaN, nil
	}
	if math.IsInf(v, 1) {
		return Decimal128PosInf, nil
	}
	if math.IsInf(v, -1) {
		return Decimal128NegInf, nil
	}
	if v == 0 {
		return packDecimal128(math.Signbit(v), u128{}, 0), nil
	}
	s := strconv.FormatFloat(v, 'g', -1, 64)
	return ParseDecimal128Rounded(s)
}

// Decimal128FromBigInt constructs a Decimal128 representing coeff * 10^exp.
func Decimal128FromBigInt(coeff *big.Int, exp int) (Decimal128, error) {
	if coeff == nil {
		return Decimal128Zero, nil
	}
	s := coeff.String()
	if exp != 0 {
		s = fmt.Sprintf("%sE%+d", s, exp)
	}
	return ParseDecimal128(s)
}

// BigInt decomposes a finite Decimal128 into its signed integer significand coeff and base-10
// exponent exp such that value == coeff * 10^exp. Returns an error if d is NaN or ±Infinity.
func (d Decimal128) BigInt() (coeff *big.Int, exp int, err error) {
	neg, sig, e, isInf, isNaN := d.unpack()
	if isNaN || isInf {
		return nil, 0, fmt.Errorf("bson: cannot convert %s Decimal128 to *big.Int", d.String())
	}
	var b [16]byte
	binary.BigEndian.PutUint64(b[0:8], sig.hi)
	binary.BigEndian.PutUint64(b[8:16], sig.lo)
	bi := new(big.Int).SetBytes(b[:])
	if neg && bi.Sign() > 0 {
		bi.Neg(bi)
	}
	return bi, e, nil
}

// EqualBitwise reports whether d and other have identical raw 128-bit representations.
func (d Decimal128) EqualBitwise(other Decimal128) bool {
	return d.high == other.high && d.low == other.low
}

// Cmp compares the numerical values of d and other (-1 if d < other, 0 if d == other, +1 if d > other).
// Positive and negative zero compare equal (0); different representations of the same numerical value
// (such as "1.0" and "1.00") compare equal (0). Returns ErrTypeMismatch if either operand is NaN.
func (d Decimal128) Cmp(other Decimal128) (int, error) {
	negA, sigA, _, infA, nanA := d.unpack()
	negB, sigB, _, infB, nanB := other.unpack()
	if nanA || nanB {
		return 0, fmt.Errorf("%w: cannot order NaN Decimal128", ErrTypeMismatch)
	}
	if infA || infB {
		switch {
		case infA && infB:
			if negA == negB {
				return 0, nil
			}
			if negA {
				return -1, nil
			}
			return 1, nil
		case infA:
			if negA {
				return -1, nil
			}
			return 1, nil
		default:
			if negB {
				return 1, nil
			}
			return -1, nil
		}
	}
	if sigA.isZero() && sigB.isZero() {
		return 0, nil
	}
	if sigA.isZero() {
		if negB {
			return 1, nil
		}
		return -1, nil
	}
	if sigB.isZero() {
		if negA {
			return -1, nil
		}
		return 1, nil
	}
	if negA != negB {
		if negA {
			return -1, nil
		}
		return 1, nil
	}

	// Both finite, non-zero, and have same sign.
	biA, eA, _ := d.BigInt()
	biB, eB, _ := other.BigInt()
	biA.Abs(biA)
	biB.Abs(biB)
	if eA > eB {
		diff := eA - eB
		if diff > 40 {
			if negA {
				return -1, nil
			}
			return 1, nil
		}
		pow := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(diff)), nil)
		biA.Mul(biA, pow)
	} else if eB > eA {
		diff := eB - eA
		if diff > 40 {
			if negA {
				return 1, nil
			}
			return -1, nil
		}
		pow := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(diff)), nil)
		biB.Mul(biB, pow)
	}
	c := biA.Cmp(biB)
	if negA {
		return -c, nil
	}
	return c, nil
}

// MarshalText implements encoding.TextMarshaler.
func (d Decimal128) MarshalText() ([]byte, error) {
	return []byte(d.String()), nil
}

// UnmarshalText implements encoding.TextUnmarshaler.
func (d *Decimal128) UnmarshalText(text []byte) error {
	parsed, err := ParseDecimal128(string(text))
	if err != nil {
		return err
	}
	*d = parsed
	return nil
}

// MarshalBinary implements encoding.BinaryMarshaler (16-byte little-endian IEEE 754 BID wire format).
func (d Decimal128) MarshalBinary() ([]byte, error) {
	wb := d.WireBytes()
	return wb[:], nil
}

// UnmarshalBinary implements encoding.BinaryUnmarshaler.
func (d *Decimal128) UnmarshalBinary(b []byte) error {
	if len(b) != 16 {
		return ErrDecimal128Syntax
	}
	var wb [16]byte
	copy(wb[:], b)
	*d = Decimal128FromWireBytes(wb)
	return nil
}

// MarshalJSON encodes d as a quoted JSON string to preserve all 34 digits of decimal precision.
func (d Decimal128) MarshalJSON() ([]byte, error) {
	s := d.String()
	buf := make([]byte, 0, len(s)+2)
	buf = append(buf, '"')
	buf = append(buf, s...)
	buf = append(buf, '"')
	return buf, nil
}

// UnmarshalJSON decodes either a quoted JSON string (`"123.45"`) or a bare JSON number (`123.45`) into d.
func (d *Decimal128) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return ErrDecimal128Syntax
	}
	if bytes.Equal(b, []byte("null")) {
		*d = Decimal128Zero
		return nil
	}
	if len(b) >= 2 && b[0] == '"' && b[len(b)-1] == '"' {
		parsed, err := ParseDecimal128(string(b[1 : len(b)-1]))
		if err != nil {
			return err
		}
		*d = parsed
		return nil
	}
	parsed, err := ParseDecimal128(string(b))
	if err != nil {
		return err
	}
	*d = parsed
	return nil
}
