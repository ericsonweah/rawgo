package postgres

import (
	"bytes"
	"database/sql/driver"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// PostgreSQL built-in catalog type OIDs supported natively in both binary (formatCode = 1)
// and text (formatCode = 0) wire protocols.
const (
	OIDBool        uint32 = 16
	OIDBytea       uint32 = 17
	OIDName        uint32 = 19
	OIDInt8        uint32 = 20
	OIDInt2        uint32 = 21
	OIDInt4        uint32 = 23
	OIDText        uint32 = 25
	OIDOID         uint32 = 26
	OIDJSON        uint32 = 114
	OIDFloat4      uint32 = 700
	OIDFloat8      uint32 = 701
	OIDBoolArray   uint32 = 1000
	OIDInt2Array   uint32 = 1005
	OIDInt4Array   uint32 = 1007
	OIDTextArray   uint32 = 1009
	OIDInt8Array   uint32 = 1016
	OIDFloat8Array uint32 = 1022
	OIDBpchar      uint32 = 1042
	OIDVarchar     uint32 = 1043
	OIDDate        uint32 = 1082
	OIDTimestamp   uint32 = 1114
	OIDTimestampTZ uint32 = 1184
	OIDNumeric     uint32 = 1700
	OIDUUID        uint32 = 2950
	OIDJSONB       uint32 = 3802

	// Internal aliases preserving existing package symbols.
	oidBool        = OIDBool
	oidBytea       = OIDBytea
	oidName        = OIDName
	oidInt8        = OIDInt8
	oidInt2        = OIDInt2
	oidInt4        = OIDInt4
	oidText        = OIDText
	oidOID         = OIDOID
	oidJSON        = OIDJSON
	oidFloat4      = OIDFloat4
	oidFloat8      = OIDFloat8
	oidBoolArray   = OIDBoolArray
	oidInt2Array   = OIDInt2Array
	oidInt4Array   = OIDInt4Array
	oidTextArray   = OIDTextArray
	oidInt8Array   = OIDInt8Array
	oidFloat8Array = OIDFloat8Array
	oidBpchar      = OIDBpchar
	oidVarchar     = OIDVarchar
	oidDate        = OIDDate
	oidTimestamp   = OIDTimestamp
	oidTimestampTZ = OIDTimestampTZ
	oidNumeric     = OIDNumeric
	oidUUID        = OIDUUID
	oidJSONB       = OIDJSONB
)

const (
	// pgEpochUnix is 2000-01-01 00:00:00 UTC as Unix seconds.
	pgEpochUnix int64 = 946684800

	pgNumericSignPos  uint16 = 0x0000
	pgNumericSignNeg  uint16 = 0x4000
	pgNumericSignNaN  uint16 = 0xC000
	pgNumericSignPInf uint16 = 0xD000
	pgNumericSignNInf uint16 = 0xF000

	maxPGNumericWeight = 4096  // Up to 16,384 base-10 digits
	maxPGNumericDScale = 16383 // PostgreSQL NUMERIC_DSCALE_MASK (0x3FFF)
)

// supportsBinaryDecodeOID reports whether rawgo-pg implements native network-byte-order
// binary decoding (formatCode = 1) for the given PostgreSQL type OID.
func supportsBinaryDecodeOID(oid uint32) bool {
	switch oid {
	case OIDBool, OIDBytea, OIDName, OIDInt8, OIDInt2, OIDInt4,
		OIDText, OIDOID, OIDJSON, OIDFloat4, OIDFloat8,
		OIDBoolArray, OIDInt2Array, OIDInt4Array, OIDTextArray, OIDInt8Array, OIDFloat8Array,
		OIDBpchar, OIDVarchar, OIDDate, OIDTimestamp, OIDTimestampTZ,
		OIDNumeric, OIDUUID, OIDJSONB:
		return true
	default:
		return false
	}
}

func isArrayOID(oid uint32) bool {
	switch oid {
	case OIDBoolArray, OIDInt2Array, OIDInt4Array, OIDTextArray, OIDInt8Array, OIDFloat8Array:
		return true
	default:
		return false
	}
}

func arrayElementOID(arrayOID uint32) (uint32, bool) {
	switch arrayOID {
	case OIDBoolArray:
		return OIDBool, true
	case OIDInt2Array:
		return OIDInt2, true
	case OIDInt4Array:
		return OIDInt4, true
	case OIDTextArray:
		return OIDText, true
	case OIDInt8Array:
		return OIDInt8, true
	case OIDFloat8Array:
		return OIDFloat8, true
	default:
		return 0, false
	}
}

func arrayOIDForElem(elemOID uint32) (uint32, bool) {
	switch elemOID {
	case OIDBool:
		return OIDBoolArray, true
	case OIDInt2:
		return OIDInt2Array, true
	case OIDInt4:
		return OIDInt4Array, true
	case OIDText, OIDVarchar, OIDBpchar:
		return OIDTextArray, true
	case OIDInt8:
		return OIDInt8Array, true
	case OIDFloat8:
		return OIDFloat8Array, true
	default:
		return 0, false
	}
}

func oidDatabaseTypeName(oid uint32) string {
	switch oid {
	case OIDBool:
		return "BOOL"
	case OIDBytea:
		return "BYTEA"
	case OIDName:
		return "NAME"
	case OIDInt2:
		return "INT2"
	case OIDInt4:
		return "INT4"
	case OIDInt8:
		return "INT8"
	case OIDText:
		return "TEXT"
	case OIDOID:
		return "OID"
	case OIDJSON:
		return "JSON"
	case OIDFloat4:
		return "FLOAT4"
	case OIDFloat8:
		return "FLOAT8"
	case OIDBoolArray:
		return "_BOOL"
	case OIDInt2Array:
		return "_INT2"
	case OIDInt4Array:
		return "_INT4"
	case OIDTextArray:
		return "_TEXT"
	case OIDInt8Array:
		return "_INT8"
	case OIDFloat8Array:
		return "_FLOAT8"
	case OIDBpchar:
		return "BPCHAR"
	case OIDVarchar:
		return "VARCHAR"
	case OIDDate:
		return "DATE"
	case OIDTimestamp:
		return "TIMESTAMP"
	case OIDTimestampTZ:
		return "TIMESTAMPTZ"
	case OIDNumeric:
		return "NUMERIC"
	case OIDUUID:
		return "UUID"
	case OIDJSONB:
		return "JSONB"
	default:
		return fmt.Sprintf("OID(%d)", oid)
	}
}

func oidScanType(oid uint32) reflect.Type {
	switch oid {
	case OIDBool:
		return reflect.TypeFor[bool]()
	case OIDBytea:
		return reflect.TypeFor[[]byte]()
	case OIDInt2, OIDInt4, OIDInt8, OIDOID:
		return reflect.TypeFor[int64]()
	case OIDFloat4, OIDFloat8:
		return reflect.TypeFor[float64]()
	case OIDDate, OIDTimestamp, OIDTimestampTZ:
		return reflect.TypeFor[time.Time]()
	case OIDNumeric:
		return reflect.TypeFor[[]byte]()
	default:
		return reflect.TypeFor[string]()
	}
}

// ============================================================================
// UUID (OID 2950): 16 raw bytes <-> canonical xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx
// ============================================================================

// UUID represents a 128-bit RFC 4122 / RFC 9562 UUID mapped to PostgreSQL's native UUID type (OID 2950).
type UUID [16]byte

// ParseUUID parses a canonical 36-byte UUID ("xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx"),
// braced "{...}" UUID, "urn:uuid:..." string, or compact 32-hex string into 16 bytes.
func ParseUUID(s string) (UUID, error) {
	var u UUID
	trimmed := strings.TrimSpace(s)
	if strings.HasPrefix(strings.ToLower(trimmed), "urn:uuid:") {
		trimmed = trimmed[9:]
	}
	if len(trimmed) == 38 && trimmed[0] == '{' && trimmed[37] == '}' {
		trimmed = trimmed[1:37]
	}
	switch len(trimmed) {
	case 36:
		if trimmed[8] != '-' || trimmed[13] != '-' || trimmed[18] != '-' || trimmed[23] != '-' {
			return u, fmt.Errorf("postgres: invalid UUID separator positions in %q", s)
		}
		var hexBuf [32]byte
		copy(hexBuf[0:8], trimmed[0:8])
		copy(hexBuf[8:12], trimmed[9:13])
		copy(hexBuf[12:16], trimmed[14:18])
		copy(hexBuf[16:20], trimmed[19:23])
		copy(hexBuf[20:32], trimmed[24:36])
		if _, err := hex.Decode(u[:], hexBuf[:]); err != nil {
			return u, fmt.Errorf("postgres: invalid UUID hex in %q: %w", s, err)
		}
		return u, nil
	case 32:
		if _, err := hex.Decode(u[:], []byte(trimmed)); err != nil {
			return u, fmt.Errorf("postgres: invalid compact UUID hex in %q: %w", s, err)
		}
		return u, nil
	default:
		return u, fmt.Errorf("postgres: invalid UUID length %d in %q", len(trimmed), s)
	}
}

// FormatUUID formats 16 raw UUID bytes as canonical lowercase "xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx".
func FormatUUID(b [16]byte) string {
	var buf [36]byte
	hex.Encode(buf[0:8], b[0:4])
	buf[8] = '-'
	hex.Encode(buf[9:13], b[4:6])
	buf[13] = '-'
	hex.Encode(buf[14:18], b[6:8])
	buf[18] = '-'
	hex.Encode(buf[19:23], b[8:10])
	buf[23] = '-'
	hex.Encode(buf[24:36], b[10:16])
	return string(buf[:])
}

// String returns the canonical 36-character lowercase UUID representation.
func (u UUID) String() string { return FormatUUID([16]byte(u)) }

// Bytes returns a 16-byte slice copy of u.
func (u UUID) Bytes() []byte {
	cp := make([]byte, 16)
	copy(cp, u[:])
	return cp
}

// Value implements driver.Valuer.
func (u UUID) Value() (driver.Value, error) {
	return u.String(), nil
}

// Scan implements sql.Scanner for string, []byte (16 raw bytes or ASCII UUID), or [16]byte.
func (u *UUID) Scan(src any) error {
	if u == nil {
		return errors.New("postgres: UUID.Scan on nil pointer")
	}
	switch v := src.(type) {
	case string:
		parsed, err := ParseUUID(v)
		if err != nil {
			return err
		}
		*u = parsed
		return nil
	case []byte:
		if len(v) == 16 {
			copy(u[:], v)
			return nil
		}
		parsed, err := ParseUUID(string(v))
		if err != nil {
			return err
		}
		*u = parsed
		return nil
	case [16]byte:
		*u = UUID(v)
		return nil
	default:
		return fmt.Errorf("postgres: cannot scan %T into UUID", src)
	}
}

// MarshalText implements encoding.TextMarshaler.
func (u UUID) MarshalText() ([]byte, error) { return []byte(u.String()), nil }

// UnmarshalText implements encoding.TextUnmarshaler.
func (u *UUID) UnmarshalText(b []byte) error {
	parsed, err := ParseUUID(string(b))
	if err != nil {
		return err
	}
	*u = parsed
	return nil
}

// ============================================================================
// NUMERIC (OID 1700): PostgreSQL Binary Base-10000 Wire Codec (Zero float64!)
// ============================================================================

// EncodeNumericBinary encodes an exact base-10 decimal string (optional +/-, integer/fractional
// digits, optional scientific exponent e/E) into PostgreSQL's binary NUMERIC (OID 1700)
// base-10000 wire representation: [ndigits uint16, weight int16, sign uint16, dscale uint16, digits...].
func EncodeNumericBinary(dec string) ([]byte, error) {
	s := strings.TrimSpace(dec)
	if s == "" {
		return nil, newPGError("protocol", "22P02", false, "empty NUMERIC string", nil)
	}
	if len(s) > 16384 {
		return nil, newPGError("protocol", "22003", false, "NUMERIC string exceeds maximum supported length", nil)
	}

	var exp int64
	if idx := strings.IndexAny(s, "eE"); idx >= 0 {
		expStr := s[idx+1:]
		s = s[:idx]
		if s == "" || expStr == "" {
			return nil, newPGError("protocol", "22P02", false, "malformed NUMERIC exponent", nil)
		}
		parsedExp, err := strconv.ParseInt(expStr, 10, 32)
		if err != nil || parsedExp < -maxPGNumericDScale || parsedExp > maxPGNumericDScale {
			return nil, newPGError("protocol", "22003", false, "NUMERIC exponent out of bounds", err)
		}
		exp = parsedExp
	}

	neg := false
	if len(s) > 0 && (s[0] == '+' || s[0] == '-') {
		neg = s[0] == '-'
		s = s[1:]
	}
	if s == "" {
		return nil, newPGError("protocol", "22P02", false, "missing digits in NUMERIC", nil)
	}

	var intStr, fracStr string
	if dot := strings.IndexByte(s, '.'); dot >= 0 {
		intStr = s[:dot]
		fracStr = s[dot+1:]
		if strings.IndexByte(fracStr, '.') >= 0 {
			return nil, newPGError("protocol", "22P02", false, "multiple decimal points in NUMERIC", nil)
		}
	} else {
		intStr = s
	}
	if intStr == "" && fracStr == "" {
		return nil, newPGError("protocol", "22P02", false, "NUMERIC contains no digits", nil)
	}
	for i := 0; i < len(intStr); i++ {
		if intStr[i] < '0' || intStr[i] > '9' {
			return nil, newPGError("protocol", "22P02", false, fmt.Sprintf("invalid digit %q in NUMERIC", intStr[i]), nil)
		}
	}
	for i := 0; i < len(fracStr); i++ {
		if fracStr[i] < '0' || fracStr[i] > '9' {
			return nil, newPGError("protocol", "22P02", false, fmt.Sprintf("invalid fractional digit %q in NUMERIC", fracStr[i]), nil)
		}
	}

	// Apply scientific exponent by shifting decimal point across combined digits.
	if exp != 0 {
		allDigits := intStr + fracStr
		newIntLen := int64(len(intStr)) + exp
		switch {
		case newIntLen <= 0:
			intStr = "0"
			fracStr = strings.Repeat("0", int(-newIntLen)) + allDigits
		case newIntLen >= int64(len(allDigits)):
			intStr = allDigits + strings.Repeat("0", int(newIntLen)-len(allDigits))
			fracStr = ""
		default:
			intStr = allDigits[:newIntLen]
			fracStr = allDigits[newIntLen:]
		}
	}

	dscale := len(fracStr)
	if dscale > maxPGNumericDScale {
		return nil, newPGError("protocol", "22003", false, fmt.Sprintf("NUMERIC scale %d exceeds max %d", dscale, maxPGNumericDScale), nil)
	}

	intStr = strings.TrimLeft(intStr, "0")
	// Check if entire number is zero.
	allZero := intStr == "" && strings.TrimLeft(fracStr, "0") == ""
	if allZero {
		var out [8]byte
		binary.BigEndian.PutUint16(out[0:2], 0)
		binary.BigEndian.PutUint16(out[2:4], 0)
		binary.BigEndian.PutUint16(out[4:6], pgNumericSignPos)
		binary.BigEndian.PutUint16(out[6:8], uint16(dscale))
		return out[:], nil
	}

	// Pad intStr on the left to a multiple of 4 digits.
	var intGroups int
	if intStr != "" {
		if rem := len(intStr) % 4; rem != 0 {
			intStr = strings.Repeat("0", 4-rem) + intStr
		}
		intGroups = len(intStr) / 4
	}
	// Pad fracStr on the right to a multiple of 4 digits.
	var fracGroups int
	if fracStr != "" {
		if rem := len(fracStr) % 4; rem != 0 {
			fracStr = fracStr + strings.Repeat("0", 4-rem)
		}
		fracGroups = len(fracStr) / 4
	}

	groups := make([]uint16, 0, intGroups+fracGroups)
	for i := 0; i < len(intStr); i += 4 {
		v := uint16(intStr[i]-'0')*1000 + uint16(intStr[i+1]-'0')*100 + uint16(intStr[i+2]-'0')*10 + uint16(intStr[i+3]-'0')
		groups = append(groups, v)
	}
	for i := 0; i < len(fracStr); i += 4 {
		v := uint16(fracStr[i]-'0')*1000 + uint16(fracStr[i+1]-'0')*100 + uint16(fracStr[i+2]-'0')*10 + uint16(fracStr[i+3]-'0')
		groups = append(groups, v)
	}

	weight := intGroups - 1
	// Strip leading base-10000 zero groups (for numbers < 1 with leading fractional zeros).
	for len(groups) > 0 && groups[0] == 0 {
		groups = groups[1:]
		weight--
	}
	// Strip trailing base-10000 zero groups (PostgreSQL canonical NumericVar representation).
	for len(groups) > 0 && groups[len(groups)-1] == 0 {
		groups = groups[:len(groups)-1]
	}

	if weight < -maxPGNumericWeight || weight > maxPGNumericWeight {
		return nil, newPGError("protocol", "22003", false, fmt.Sprintf("NUMERIC weight %d out of bounds", weight), nil)
	}

	sign := pgNumericSignPos
	if neg && len(groups) > 0 {
		sign = pgNumericSignNeg
	}

	out := make([]byte, 8+2*len(groups))
	binary.BigEndian.PutUint16(out[0:2], uint16(len(groups)))
	binary.BigEndian.PutUint16(out[2:4], uint16(int16(weight)))
	binary.BigEndian.PutUint16(out[4:6], sign)
	binary.BigEndian.PutUint16(out[6:8], uint16(dscale))
	for i, g := range groups {
		binary.BigEndian.PutUint16(out[8+2*i:10+2*i], g)
	}
	return out, nil
}

// DecodeNumericBinary decodes PostgreSQL's binary base-10000 NUMERIC (OID 1700) wire payload
// into an exact base-10 decimal string preserving dscale fractional digits without float64 loss.
func DecodeNumericBinary(raw []byte) (string, error) {
	if len(raw) < 8 {
		return "", newPGError("protocol", "08P01", false, fmt.Sprintf("short binary NUMERIC header (%d bytes)", len(raw)), io.ErrUnexpectedEOF)
	}
	ndigits := int(binary.BigEndian.Uint16(raw[0:2]))
	weight := int(int16(binary.BigEndian.Uint16(raw[2:4])))
	sign := binary.BigEndian.Uint16(raw[4:6])
	dscale := int(binary.BigEndian.Uint16(raw[6:8]))

	if 8+2*ndigits != len(raw) {
		return "", newPGError("protocol", "08P01", false,
			fmt.Sprintf("binary NUMERIC length mismatch: ndigits=%d requires %d bytes, got %d", ndigits, 8+2*ndigits, len(raw)), nil)
	}

	switch sign {
	case pgNumericSignPos, pgNumericSignNeg:
	case pgNumericSignNaN, pgNumericSignPInf, pgNumericSignNInf:
		return "", newPGError("protocol", "22003", false, fmt.Sprintf("non-finite PostgreSQL NUMERIC (sign=0x%04x) cannot convert to exact decimal", sign), nil)
	default:
		return "", newPGError("protocol", "08P01", false, fmt.Sprintf("invalid binary NUMERIC sign 0x%04x", sign), nil)
	}

	if dscale > maxPGNumericDScale {
		return "", newPGError("protocol", "08P01", false, fmt.Sprintf("invalid binary NUMERIC dscale %d", dscale), nil)
	}
	if weight < -maxPGNumericWeight || weight > maxPGNumericWeight {
		return "", newPGError("protocol", "08P01", false, fmt.Sprintf("binary NUMERIC weight %d exceeds bounds", weight), nil)
	}

	digits := make([]uint16, ndigits)
	hasNonZero := false
	for i := 0; i < ndigits; i++ {
		d := binary.BigEndian.Uint16(raw[8+2*i : 10+2*i])
		if d >= 10000 {
			return "", newPGError("protocol", "08P01", false, fmt.Sprintf("invalid base-10000 NUMERIC digit %d at index %d", d, i), nil)
		}
		if d != 0 {
			hasNonZero = true
		}
		digits[i] = d
	}

	if ndigits == 0 || !hasNonZero {
		if dscale == 0 {
			return "0", nil
		}
		return "0." + strings.Repeat("0", dscale), nil
	}

	var b strings.Builder
	if sign == pgNumericSignNeg {
		b.WriteByte('-')
	}

	// Integer part (groups with weight >= 0, i.e., idx = 0 .. weight)
	if weight >= 0 {
		// Strip any leading zero groups if input wasn't normalized
		firstIdx := 0
		for firstIdx <= weight && firstIdx < ndigits && digits[firstIdx] == 0 {
			firstIdx++
		}
		if firstIdx > weight {
			b.WriteByte('0')
		} else {
			firstVal := uint16(0)
			if firstIdx < ndigits {
				firstVal = digits[firstIdx]
			}
			b.WriteString(strconv.Itoa(int(firstVal)))
			for idx := firstIdx + 1; idx <= weight; idx++ {
				var d uint16
				if idx < ndigits {
					d = digits[idx]
				}
				write4Digits(&b, d)
			}
		}
	} else {
		b.WriteByte('0')
	}

	// Fractional part (weights -1, -2, ..., corresponding to idx = weight+1, weight+2, ...)
	var fracBuf strings.Builder
	if ndigits > weight+1 {
		for idx := weight + 1; idx < ndigits; idx++ {
			if idx < 0 {
				fracBuf.WriteString("0000")
			} else {
				write4Digits(&fracBuf, digits[idx])
			}
		}
	}
	trimmedFrac := strings.TrimRight(fracBuf.String(), "0")
	if dscale > 0 || trimmedFrac != "" {
		b.WriteByte('.')
		b.WriteString(trimmedFrac)
		if len(trimmedFrac) < dscale {
			b.WriteString(strings.Repeat("0", dscale-len(trimmedFrac)))
		}
	}
	return b.String(), nil
}

func write4Digits(b *strings.Builder, d uint16) {
	var tmp [4]byte
	tmp[0] = byte('0' + (d/1000)%10)
	tmp[1] = byte('0' + (d/100)%10)
	tmp[2] = byte('0' + (d/10)%10)
	tmp[3] = byte('0' + d%10)
	b.Write(tmp[:])
}

// ============================================================================
// 1D Arrays (_BOOL 1000, _INT2 1005, _INT4 1007, _TEXT 1009, _INT8 1016, _FLOAT8 1022)
// 20-byte binary array header: [ndim, flags, elemOID, dimLen, lbound] + elements
// ============================================================================

// Array wraps a 1D Go slice for seamless database/sql parameter binding and scanning
// across PostgreSQL binary and text array formats (supporting both non-null T and pointer *T
// elements for SQL NULL array items).
type Array[T any] struct {
	V     []T
	Valid bool
}

// NewArray constructs a non-NULL 1D PostgreSQL Array[T].
func NewArray[T any](v []T) Array[T] {
	if v == nil {
		v = []T{}
	}
	return Array[T]{V: v, Valid: true}
}

// Value implements driver.Valuer by formatting a canonical PostgreSQL 1D array literal
// (or returning nil when !Valid). Note: when passed directly to rawgo-pg without Valuer
// pre-flattening or when paramOID is an array OID, rawgo-pg encodes the 20-byte binary array!
func (a Array[T]) Value() (driver.Value, error) {
	if !a.Valid {
		return nil, nil
	}
	return FormatTextArray(a.V)
}

// Scan implements sql.Scanner, decoding either PostgreSQL array text literals ("{...}")
// or raw 20-byte binary array payloads into a.V.
func (a *Array[T]) Scan(src any) error {
	if a == nil {
		return errors.New("postgres: Array.Scan on nil pointer")
	}
	if src == nil {
		a.V = nil
		a.Valid = false
		return nil
	}
	var text string
	switch v := src.(type) {
	case string:
		text = v
	case []byte:
		text = string(v)
	default:
		return fmt.Errorf("postgres: cannot scan %T into Array[%T]", src, *new(T))
	}
	tokens, err := ParseTextArray(text)
	if err != nil {
		return err
	}
	out := make([]T, len(tokens))
	elemType := reflect.TypeFor[T]()
	for i, tok := range tokens {
		if err := assignArrayToken(reflect.ValueOf(&out[i]).Elem(), elemType, tok); err != nil {
			return fmt.Errorf("postgres: array element %d: %w", i, err)
		}
	}
	a.V = out
	a.Valid = true
	return nil
}

// ArrayToken represents a single parsed element from a 1D PostgreSQL array literal.
type ArrayToken struct {
	Value string
	Null  bool
}

func assignArrayToken(dst reflect.Value, elemType reflect.Type, tok ArrayToken) error {
	if tok.Null {
		if elemType.Kind() == reflect.Pointer {
			dst.SetZero()
			return nil
		}
		return fmt.Errorf("cannot scan NULL array element into non-pointer %s", elemType)
	}
	if elemType.Kind() == reflect.Pointer {
		ptr := reflect.New(elemType.Elem())
		if err := assignArrayToken(ptr.Elem(), elemType.Elem(), tok); err != nil {
			return err
		}
		dst.Set(ptr)
		return nil
	}
	switch elemType.Kind() {
	case reflect.String:
		dst.SetString(tok.Value)
		return nil
	case reflect.Bool:
		switch tok.Value {
		case "t", "true", "TRUE", "1":
			dst.SetBool(true)
		case "f", "false", "FALSE", "0":
			dst.SetBool(false)
		default:
			return fmt.Errorf("invalid bool array element %q", tok.Value)
		}
		return nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		iv, err := strconv.ParseInt(tok.Value, 10, elemType.Bits())
		if err != nil {
			return err
		}
		dst.SetInt(iv)
		return nil
	case reflect.Float32, reflect.Float64:
		fv, err := strconv.ParseFloat(tok.Value, elemType.Bits())
		if err != nil {
			return err
		}
		dst.SetFloat(fv)
		return nil
	default:
		return fmt.Errorf("unsupported array element type %s", elemType)
	}
}

// EncodeBinaryArray encodes a 1D Go slice ([]bool, []int16, []int32, []int, []int64,
// []float32, []float64, []string, or pointer variants []*T containing nil for SQL NULL)
// into PostgreSQL's 20-byte binary array wire format:
// [ndim=1 (int32), flags=0|1 (int32), elemOID (uint32), dimLen (int32), lbound=1 (int32)] + elements.
func EncodeBinaryArray(val any) (uint32, []byte, error) {
	elemOID, err := inferSliceElemOID(val)
	if err != nil {
		return 0, nil, err
	}
	arrOID, ok := arrayOIDForElem(elemOID)
	if !ok {
		return 0, nil, newPGError("unsupported", "0A000", false, fmt.Sprintf("no array OID for element OID %d", elemOID), nil)
	}
	raw, err := EncodeBinaryArrayForOID(val, arrOID)
	if err != nil {
		return 0, nil, err
	}
	return arrOID, raw, nil
}

func inferSliceElemOID(val any) (uint32, error) {
	switch val.(type) {
	case []bool, []*bool:
		return OIDBool, nil
	case []int16, []*int16:
		return OIDInt2, nil
	case []int32, []*int32:
		return OIDInt4, nil
	case []int, []*int, []int64, []*int64:
		return OIDInt8, nil
	case []float64, []*float64, []float32, []*float32:
		return OIDFloat8, nil
	case []string, []*string:
		return OIDText, nil
	default:
		return 0, newPGError("unsupported", "0A000", false, fmt.Sprintf("unsupported Go slice type %T for PostgreSQL binary array", val), nil)
	}
}

// EncodeBinaryArrayForOID encodes val (either a 1D Go slice or a canonical "{...}" array string)
// into PostgreSQL's 20-byte binary array format for targetArrayOID.
func EncodeBinaryArrayForOID(val any, targetArrayOID uint32) ([]byte, error) {
	elemOID, ok := arrayElementOID(targetArrayOID)
	if !ok {
		return nil, newPGError("unsupported", "0A000", false, fmt.Sprintf("unsupported binary array OID %d", targetArrayOID), nil)
	}

	if s, isStr := val.(string); isStr {
		tokens, err := ParseTextArray(s)
		if err != nil {
			return nil, err
		}
		anySlice := make([]any, len(tokens))
		for i, t := range tokens {
			if t.Null {
				anySlice[i] = nil
			} else {
				anySlice[i] = t.Value
			}
		}
		val = anySlice
	}

	rv := reflect.ValueOf(val)
	if !rv.IsValid() || rv.Kind() != reflect.Slice {
		return nil, newPGError("unsupported", "0A000", false, fmt.Sprintf("expected slice for array OID %d, got %T", targetArrayOID, val), nil)
	}

	dimLen := rv.Len()
	var elemPayloads bytes.Buffer
	hasNull := uint32(0)
	var lenBuf [4]byte

	for i := 0; i < dimLen; i++ {
		item := rv.Index(i)
		for item.Kind() == reflect.Interface || item.Kind() == reflect.Pointer {
			if item.IsNil() {
				item = reflect.Value{}
				break
			}
			item = item.Elem()
		}
		if !item.IsValid() {
			hasNull = 1
			binary.BigEndian.PutUint32(lenBuf[:], 0xffffffff) // -1 NULL element
			elemPayloads.Write(lenBuf[:])
			continue
		}
		encoded, err := encodePGBinaryScalar(item.Interface(), elemOID, time.UTC)
		if err != nil {
			return nil, err
		}
		binary.BigEndian.PutUint32(lenBuf[:], uint32(len(encoded)))
		elemPayloads.Write(lenBuf[:])
		elemPayloads.Write(encoded)
	}

	// 20-byte PostgreSQL 1D binary array header:
	// [ndim=1, flags=hasNull, elemOID, dimLen, lbound=1]
	out := make([]byte, 20+elemPayloads.Len())
	binary.BigEndian.PutUint32(out[0:4], 1)
	binary.BigEndian.PutUint32(out[4:8], hasNull)
	binary.BigEndian.PutUint32(out[8:12], elemOID)
	binary.BigEndian.PutUint32(out[12:16], uint32(dimLen))
	binary.BigEndian.PutUint32(out[16:20], 1) // PostgreSQL 1-based lower bound
	copy(out[20:], elemPayloads.Bytes())
	return out, nil
}

// DecodeBinaryArray parses PostgreSQL's binary 1D array wire payload (both 12-byte ndim=0 empty
// arrays and 20-byte ndim=1 [ndim, flags, elemOID, dimLen, lbound] arrays with -1 NULL elements).
func DecodeBinaryArray(raw []byte) (elemOID uint32, elems []any, err error) {
	if len(raw) < 12 {
		return 0, nil, newPGError("protocol", "08P01", false, fmt.Sprintf("short binary array header (%d bytes)", len(raw)), io.ErrUnexpectedEOF)
	}
	ndim := int(int32(binary.BigEndian.Uint32(raw[0:4])))
	flags := binary.BigEndian.Uint32(raw[4:8])
	elemOID = binary.BigEndian.Uint32(raw[8:12])

	if flags != 0 && flags != 1 {
		return 0, nil, newPGError("protocol", "08P01", false, fmt.Sprintf("invalid binary array flags %d", flags), nil)
	}
	if ndim == 0 {
		if len(raw) != 12 {
			return 0, nil, newPGError("protocol", "08P01", false, fmt.Sprintf("unexpected trailing bytes (%d) on 0-dim empty array", len(raw)-12), nil)
		}
		return elemOID, []any{}, nil
	}
	if ndim != 1 {
		return 0, nil, newPGError("unsupported", "0A000", false, fmt.Sprintf("unsupported PostgreSQL binary array ndim=%d (only 1D arrays supported)", ndim), nil)
	}
	if len(raw) < 20 {
		return 0, nil, newPGError("protocol", "08P01", false, "short 1D binary array dimension header", io.ErrUnexpectedEOF)
	}

	dimLen := int(int32(binary.BigEndian.Uint32(raw[12:16])))
	_ = int32(binary.BigEndian.Uint32(raw[16:20])) // lbound (typically 1)
	if dimLen < 0 || dimLen > (len(raw)-20)/4 {
		return 0, nil, newPGError("protocol", "08P01", false,
			fmt.Sprintf("invalid binary array dimLen %d for payload of %d bytes", dimLen, len(raw)), io.ErrUnexpectedEOF)
	}

	elems = make([]any, dimLen)
	pos := 20
	for i := 0; i < dimLen; i++ {
		if pos+4 > len(raw) {
			return 0, nil, newPGError("protocol", "08P01", false, "truncated binary array element length", io.ErrUnexpectedEOF)
		}
		eLen := int(int32(binary.BigEndian.Uint32(raw[pos : pos+4])))
		pos += 4
		if eLen == -1 {
			elems[i] = nil
			continue
		}
		if eLen < -1 || pos+eLen > len(raw) {
			return 0, nil, newPGError("protocol", "08P01", false, fmt.Sprintf("invalid binary array element length %d", eLen), io.ErrUnexpectedEOF)
		}
		elemRaw := raw[pos : pos+eLen]
		pos += eLen
		decoded, decErr := decodePGBinaryScalar(elemRaw, elemOID, time.UTC)
		if decErr != nil {
			return 0, nil, decErr
		}
		elems[i] = decoded
	}
	if pos != len(raw) {
		return 0, nil, newPGError("protocol", "08P01", false, fmt.Sprintf("trailing %d bytes after binary array payload", len(raw)-pos), nil)
	}
	return elemOID, elems, nil
}

// FormatTextArray formats a 1D Go slice into a canonical PostgreSQL array literal ("{...}"),
// properly quoting empty strings, literal "NULL", whitespace, commas, braces, quotes, and backslashes.
func FormatTextArray(slice any) (string, error) {
	rv := reflect.ValueOf(slice)
	if !rv.IsValid() || rv.Kind() != reflect.Slice {
		return "", fmt.Errorf("postgres: FormatTextArray expects slice, got %T", slice)
	}
	var b strings.Builder
	b.WriteByte('{')
	for i := 0; i < rv.Len(); i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		item := rv.Index(i)
		for item.Kind() == reflect.Interface || item.Kind() == reflect.Pointer {
			if item.IsNil() {
				item = reflect.Value{}
				break
			}
			item = item.Elem()
		}
		if !item.IsValid() {
			b.WriteString("NULL")
			continue
		}
		switch v := item.Interface().(type) {
		case bool:
			if v {
				b.WriteByte('t')
			} else {
				b.WriteByte('f')
			}
		case int64:
			b.WriteString(strconv.FormatInt(v, 10))
		case int32:
			b.WriteString(strconv.FormatInt(int64(v), 10))
		case int16:
			b.WriteString(strconv.FormatInt(int64(v), 10))
		case int:
			b.WriteString(strconv.Itoa(v))
		case float64:
			b.WriteString(strconv.FormatFloat(v, 'g', -1, 64))
		case float32:
			b.WriteString(strconv.FormatFloat(float64(v), 'g', -1, 32))
		case string:
			if strings.IndexByte(v, 0) >= 0 {
				return "", newPGError("protocol", "22021", false, "PostgreSQL text array element cannot contain NUL (0x00) byte", nil)
			}
			writePGArrayQuotedString(&b, v)
		default:
			return "", fmt.Errorf("postgres: unsupported array element type %T", v)
		}
	}
	b.WriteByte('}')
	return b.String(), nil
}

func writePGArrayQuotedString(b *strings.Builder, s string) {
	needsQuote := s == "" || strings.EqualFold(s, "null")
	if !needsQuote {
		for i := 0; i < len(s); i++ {
			c := s[i]
			if c == ',' || c == '{' || c == '}' || c == '"' || c == '\\' || c <= ' ' {
				needsQuote = true
				break
			}
		}
	}
	if !needsQuote {
		b.WriteString(s)
		return
	}
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' || s[i] == '"' {
			b.WriteByte('\\')
		}
		b.WriteByte(s[i])
	}
	b.WriteByte('"')
}

// ParseTextArray parses a 1D PostgreSQL text array literal ("{a,\"b,c\",NULL}") into tokens,
// distinguishing unquoted NULL from quoted "NULL" and empty "".
func ParseTextArray(s string) ([]ArrayToken, error) {
	trimmed := strings.TrimSpace(s)
	// Strip optional "[1:3]={...}" explicit dimension bounds prefix if present.
	if strings.HasPrefix(trimmed, "[") {
		if eqIdx := strings.IndexByte(trimmed, '='); eqIdx > 0 {
			trimmed = trimmed[eqIdx+1:]
		}
	}
	if len(trimmed) < 2 || trimmed[0] != '{' || trimmed[len(trimmed)-1] != '}' {
		return nil, newPGError("protocol", "22P02", false, fmt.Sprintf("malformed PostgreSQL array literal %q", s), nil)
	}
	inner := trimmed[1 : len(trimmed)-1]
	if inner == "" {
		return []ArrayToken{}, nil
	}

	var out []ArrayToken
	i := 0
	n := len(inner)
	for i < n {
		if inner[i] == '{' {
			return nil, newPGError("unsupported", "0A000", false, "nested multi-dimensional PostgreSQL arrays are not supported", nil)
		}
		if inner[i] == '"' {
			i++
			var sb strings.Builder
			closed := false
			for i < n {
				if inner[i] == '\\' {
					if i+1 >= n {
						return nil, newPGError("protocol", "22P02", false, "unterminated escape in PostgreSQL array literal", nil)
					}
					sb.WriteByte(inner[i+1])
					i += 2
					continue
				}
				if inner[i] == '"' {
					closed = true
					i++
					break
				}
				sb.WriteByte(inner[i])
				i++
			}
			if !closed {
				return nil, newPGError("protocol", "22P02", false, "unterminated quoted element in PostgreSQL array literal", nil)
			}
			out = append(out, ArrayToken{Value: sb.String(), Null: false})
			if i < n {
				if inner[i] != ',' {
					return nil, newPGError("protocol", "22P02", false, "expected ',' after quoted array element", nil)
				}
				i++
				if i == n {
					return nil, newPGError("protocol", "22P02", false, "trailing ',' in PostgreSQL array literal", nil)
				}
			}
		} else {
			start := i
			for i < n && inner[i] != ',' {
				if inner[i] == '"' || inner[i] == '{' || inner[i] == '}' {
					return nil, newPGError("protocol", "22P02", false, "unexpected delimiter inside unquoted array element", nil)
				}
				i++
			}
			rawElem := inner[start:i]
			if strings.EqualFold(rawElem, "NULL") {
				out = append(out, ArrayToken{Null: true})
			} else {
				out = append(out, ArrayToken{Value: rawElem, Null: false})
			}
			if i < n && inner[i] == ',' {
				i++
				if i == n {
					return nil, newPGError("protocol", "22P02", false, "trailing ',' in PostgreSQL array literal", nil)
				}
			}
		}
	}
	return out, nil
}

// ============================================================================
// Binary & Text Parameter Encoding + Column Decoding
// ============================================================================

func encodePGParamForOID(val any, paramOID uint32, preferBinary bool, loc *time.Location) (uint16, []byte, error) {
	if loc == nil {
		loc = time.UTC
	}
	// Always send raw []byte as binary when BYTEA or unknown OID, EXCEPT when target is TEXT/JSON/JSONB/UUID.
	if b, isBytes := val.([]byte); isBytes && (paramOID == 0 || paramOID == OIDBytea) {
		return 1, b, nil
	}

	// If preferBinary is enabled and we know a supported target paramOID, encode in binary (formatCode = 1).
	if preferBinary && paramOID != 0 {
		if isArrayOID(paramOID) {
			raw, err := EncodeBinaryArrayForOID(val, paramOID)
			if err != nil {
				return 0, nil, err
			}
			return 1, raw, nil
		}
		if supportsBinaryDecodeOID(paramOID) {
			raw, err := encodePGBinaryScalar(val, paramOID, loc)
			if err == nil {
				return 1, raw, nil
			}
		}
	}

	// When paramOID is 0 (e.g. statement cache disabled or PreferSimpleProtocol fallback),
	// encode 1D Go slices in canonical PostgreSQL array text format so element width casts cleanly.
	if rv := reflect.ValueOf(val); rv.IsValid() && rv.Kind() == reflect.Slice && rv.Type().Elem().Kind() != reflect.Uint8 {
		txt, err := FormatTextArray(val)
		if err != nil {
			return 0, nil, err
		}
		return 0, []byte(txt), nil
	}

	rawText, fmtCode, err := encodePGTextOrDefaultParam(val)
	return fmtCode, rawText, err
}

func encodePGTextOrDefaultParam(val any) ([]byte, uint16, error) {
	switch v := val.(type) {
	case []byte:
		return v, 1, nil
	case UUID:
		return []byte(v.String()), 0, nil
	case [16]byte:
		return []byte(FormatUUID(v)), 0, nil
	case string:
		if strings.IndexByte(v, 0) >= 0 {
			return nil, 0, newPGError("protocol", "22021", false, "PostgreSQL text parameter cannot contain NUL (0x00) byte", nil)
		}
		return []byte(v), 0, nil
	case int64:
		return strconv.AppendInt(nil, v, 10), 0, nil
	case int32:
		return strconv.AppendInt(nil, int64(v), 10), 0, nil
	case int16:
		return strconv.AppendInt(nil, int64(v), 10), 0, nil
	case int8:
		return strconv.AppendInt(nil, int64(v), 10), 0, nil
	case int:
		return strconv.AppendInt(nil, int64(v), 10), 0, nil
	case uint64:
		return strconv.AppendUint(nil, v, 10), 0, nil
	case uint32:
		return strconv.AppendUint(nil, uint64(v), 10), 0, nil
	case float64:
		return strconv.AppendFloat(nil, v, 'g', -1, 64), 0, nil
	case float32:
		return strconv.AppendFloat(nil, float64(v), 'g', -1, 32), 0, nil
	case bool:
		if v {
			return []byte("t"), 0, nil
		}
		return []byte("f"), 0, nil
	case time.Time:
		return []byte(v.UTC().Format(time.RFC3339Nano)), 0, nil
	default:
		return nil, 0, newPGError("unsupported", "0A000", false, fmt.Sprintf("unsupported PG parameter type %T", val), nil)
	}
}

func encodePGBinaryScalar(val any, oid uint32, loc *time.Location) ([]byte, error) {
	if loc == nil {
		loc = time.UTC
	}
	switch oid {
	case OIDBool:
		var b bool
		switch v := val.(type) {
		case bool:
			b = v
		case string:
			switch v {
			case "t", "true", "TRUE", "1":
				b = true
			case "f", "false", "FALSE", "0":
				b = false
			default:
				return nil, fmt.Errorf("invalid bool %q", v)
			}
		default:
			return nil, fmt.Errorf("cannot encode %T as BOOL", val)
		}
		if b {
			return []byte{1}, nil
		}
		return []byte{0}, nil

	case OIDBytea:
		switch v := val.(type) {
		case []byte:
			return v, nil
		case string:
			return []byte(v), nil
		default:
			return nil, fmt.Errorf("cannot encode %T as BYTEA", val)
		}

	case OIDInt2:
		iv, err := toSignedInt64(val)
		if err != nil || iv < math.MinInt16 || iv > math.MaxInt16 {
			return nil, newPGError("protocol", "22003", false, fmt.Sprintf("value %v out of INT2 range", val), err)
		}
		var b [2]byte
		binary.BigEndian.PutUint16(b[:], uint16(int16(iv)))
		return b[:], nil

	case OIDInt4:
		iv, err := toSignedInt64(val)
		if err != nil || iv < math.MinInt32 || iv > math.MaxInt32 {
			return nil, newPGError("protocol", "22003", false, fmt.Sprintf("value %v out of INT4 range", val), err)
		}
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(int32(iv)))
		return b[:], nil

	case OIDInt8:
		iv, err := toSignedInt64(val)
		if err != nil {
			return nil, newPGError("protocol", "22003", false, fmt.Sprintf("value %v out of INT8 range", val), err)
		}
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(iv))
		return b[:], nil

	case OIDOID:
		uv, err := toUnsignedUint32(val)
		if err != nil {
			return nil, newPGError("protocol", "22003", false, fmt.Sprintf("value %v out of OID uint32 range", val), err)
		}
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uv)
		return b[:], nil

	case OIDFloat4:
		fv, err := toFloat64(val)
		if err != nil {
			return nil, err
		}
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], math.Float32bits(float32(fv)))
		return b[:], nil

	case OIDFloat8:
		fv, err := toFloat64(val)
		if err != nil {
			return nil, err
		}
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], math.Float64bits(fv))
		return b[:], nil

	case OIDText, OIDVarchar, OIDBpchar, OIDName:
		s, err := toUTF8String(val)
		if err != nil {
			return nil, err
		}
		return []byte(s), nil

	case OIDDate:
		tm, err := toTimeVal(val, loc)
		if err != nil {
			return nil, err
		}
		utcDay := time.Date(tm.UTC().Year(), tm.UTC().Month(), tm.UTC().Day(), 0, 0, 0, 0, time.UTC)
		days := (utcDay.Unix() - pgEpochUnix) / 86400
		if days < math.MinInt32+1 || days > math.MaxInt32-1 {
			return nil, newPGError("protocol", "22008", false, "DATE value out of PostgreSQL binary range", nil)
		}
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(int32(days)))
		return b[:], nil

	case OIDTimestamp, OIDTimestampTZ:
		tm, err := toTimeVal(val, loc)
		if err != nil {
			return nil, err
		}
		u := tm.UTC()
		micros := (u.Unix()-pgEpochUnix)*1_000_000 + int64(u.Nanosecond()/1000)
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(micros))
		return b[:], nil

	case OIDNumeric:
		switch v := val.(type) {
		case string:
			return EncodeNumericBinary(v)
		case []byte:
			return EncodeNumericBinary(string(v))
		case int64:
			return EncodeNumericBinary(strconv.FormatInt(v, 10))
		case int32:
			return EncodeNumericBinary(strconv.FormatInt(int64(v), 10))
		case int16:
			return EncodeNumericBinary(strconv.FormatInt(int64(v), 10))
		case int:
			return EncodeNumericBinary(strconv.Itoa(v))
		case uint64:
			return EncodeNumericBinary(strconv.FormatUint(v, 10))
		default:
			return nil, fmt.Errorf("cannot encode %T as binary NUMERIC", val)
		}

	case OIDUUID:
		switch v := val.(type) {
		case UUID:
			return v.Bytes(), nil
		case [16]byte:
			cp := make([]byte, 16)
			copy(cp, v[:])
			return cp, nil
		case []byte:
			if len(v) == 16 {
				cp := make([]byte, 16)
				copy(cp, v)
				return cp, nil
			}
			u, err := ParseUUID(string(v))
			if err != nil {
				return nil, err
			}
			return u.Bytes(), nil
		case string:
			u, err := ParseUUID(v)
			if err != nil {
				return nil, err
			}
			return u.Bytes(), nil
		default:
			return nil, fmt.Errorf("cannot encode %T as UUID", val)
		}

	case OIDJSON:
		s, err := toUTF8String(val)
		if err != nil {
			return nil, err
		}
		return []byte(s), nil

	case OIDJSONB:
		s, err := toUTF8String(val)
		if err != nil {
			return nil, err
		}
		// PostgreSQL binary JSONB prepends version byte 0x01 before UTF-8 JSON text!
		out := make([]byte, 1+len(s))
		out[0] = 0x01
		copy(out[1:], s)
		return out, nil

	default:
		return nil, fmt.Errorf("unsupported binary scalar OID %d", oid)
	}
}

func decodePGColValueWithFormat(raw []byte, oid uint32, fmtCode uint16, loc *time.Location) (driver.Value, error) {
	if fmtCode == 1 {
		return decodePGBinaryColValue(raw, oid, loc)
	}
	return decodePGTextColValue(raw, oid, loc)
}

func decodePGBinaryColValue(raw []byte, oid uint32, loc *time.Location) (driver.Value, error) {
	if isArrayOID(oid) {
		_, elems, err := DecodeBinaryArray(raw)
		if err != nil {
			return nil, err
		}
		return FormatTextArray(elems)
	}
	val, err := decodePGBinaryScalar(raw, oid, loc)
	if err != nil {
		return nil, err
	}
	return val, nil
}

func decodePGBinaryScalar(raw []byte, oid uint32, loc *time.Location) (driver.Value, error) {
	if loc == nil {
		loc = time.UTC
	}
	switch oid {
	case OIDBool:
		if len(raw) != 1 {
			return nil, newPGError("protocol", "08P01", false, fmt.Sprintf("invalid binary BOOL length %d", len(raw)), nil)
		}
		return raw[0] != 0, nil

	case OIDBytea:
		cp := make([]byte, len(raw))
		copy(cp, raw)
		return cp, nil

	case OIDInt2:
		if len(raw) != 2 {
			return nil, newPGError("protocol", "08P01", false, fmt.Sprintf("invalid binary INT2 length %d", len(raw)), nil)
		}
		return int64(int16(binary.BigEndian.Uint16(raw))), nil

	case OIDInt4:
		if len(raw) != 4 {
			return nil, newPGError("protocol", "08P01", false, fmt.Sprintf("invalid binary INT4 length %d", len(raw)), nil)
		}
		return int64(int32(binary.BigEndian.Uint32(raw))), nil

	case OIDInt8:
		if len(raw) != 8 {
			return nil, newPGError("protocol", "08P01", false, fmt.Sprintf("invalid binary INT8 length %d", len(raw)), nil)
		}
		return int64(binary.BigEndian.Uint64(raw)), nil

	case OIDOID:
		if len(raw) != 4 {
			return nil, newPGError("protocol", "08P01", false, fmt.Sprintf("invalid binary OID length %d", len(raw)), nil)
		}
		return int64(binary.BigEndian.Uint32(raw)), nil

	case OIDFloat4:
		if len(raw) != 4 {
			return nil, newPGError("protocol", "08P01", false, fmt.Sprintf("invalid binary FLOAT4 length %d", len(raw)), nil)
		}
		return float64(math.Float32frombits(binary.BigEndian.Uint32(raw))), nil

	case OIDFloat8:
		if len(raw) != 8 {
			return nil, newPGError("protocol", "08P01", false, fmt.Sprintf("invalid binary FLOAT8 length %d", len(raw)), nil)
		}
		return math.Float64frombits(binary.BigEndian.Uint64(raw)), nil

	case OIDText, OIDVarchar, OIDBpchar, OIDName, OIDJSON:
		return string(raw), nil

	case OIDJSONB:
		if len(raw) < 1 {
			return nil, newPGError("protocol", "08P01", false, "empty binary JSONB payload", io.ErrUnexpectedEOF)
		}
		if raw[0] != 0x01 {
			return nil, newPGError("protocol", "08P01", false, fmt.Sprintf("unsupported binary JSONB version 0x%02x", raw[0]), nil)
		}
		return string(raw[1:]), nil

	case OIDUUID:
		if len(raw) != 16 {
			return nil, newPGError("protocol", "08P01", false, fmt.Sprintf("invalid binary UUID length %d (expected 16)", len(raw)), nil)
		}
		var b16 [16]byte
		copy(b16[:], raw)
		return FormatUUID(b16), nil

	case OIDDate:
		if len(raw) != 4 {
			return nil, newPGError("protocol", "08P01", false, fmt.Sprintf("invalid binary DATE length %d", len(raw)), nil)
		}
		days := int32(binary.BigEndian.Uint32(raw))
		if days == math.MaxInt32 || days == math.MinInt32 {
			return nil, newPGError("protocol", "22008", false, "non-finite PostgreSQL DATE (±infinity) is not representable as time.Time", nil)
		}
		return time.Unix(pgEpochUnix+int64(days)*86400, 0).UTC(), nil

	case OIDTimestamp, OIDTimestampTZ:
		if len(raw) != 8 {
			return nil, newPGError("protocol", "08P01", false, fmt.Sprintf("invalid binary TIMESTAMP length %d", len(raw)), nil)
		}
		micros := int64(binary.BigEndian.Uint64(raw))
		if micros == math.MaxInt64 || micros == math.MinInt64 {
			return nil, newPGError("protocol", "22008", false, "non-finite PostgreSQL TIMESTAMP (±infinity) is not representable as time.Time", nil)
		}
		sec := micros / 1_000_000
		remMicros := micros % 1_000_000
		return time.Unix(pgEpochUnix+sec, remMicros*1000).UTC(), nil

	case OIDNumeric:
		decStr, err := DecodeNumericBinary(raw)
		if err != nil {
			return nil, err
		}
		// Return []byte of exact ASCII digits (zero float64 coercion!), matching rawsql.Decimal.Scan.
		return []byte(decStr), nil

	default:
		cp := make([]byte, len(raw))
		copy(cp, raw)
		return cp, nil
	}
}

func decodePGTextColValue(raw []byte, oid uint32, loc *time.Location) (driver.Value, error) {
	if loc == nil {
		loc = time.UTC
	}
	s := string(raw)
	switch oid {
	case OIDBool:
		return s == "t" || s == "true" || s == "1" || s == "T" || s == "TRUE", nil
	case OIDInt2, OIDInt4, OIDInt8:
		return strconv.ParseInt(s, 10, 64)
	case OIDOID:
		u, err := strconv.ParseUint(s, 10, 32)
		if err != nil {
			return nil, err
		}
		return int64(u), nil
	case OIDFloat4, OIDFloat8:
		return strconv.ParseFloat(s, 64)
	case OIDNumeric:
		cp := make([]byte, len(raw))
		copy(cp, raw)
		return cp, nil
	case OIDBytea:
		if bytes.HasPrefix(raw, []byte(`\x`)) {
			decoded := make([]byte, hex.DecodedLen(len(raw)-2))
			n, err := hex.Decode(decoded, raw[2:])
			if err != nil {
				return nil, err
			}
			return decoded[:n], nil
		}
		cp := make([]byte, len(raw))
		copy(cp, raw)
		return cp, nil
	case OIDDate, OIDTimestamp, OIDTimestampTZ:
		for _, layout := range []string{
			time.RFC3339Nano,
			"2006-01-02 15:04:05.999999999Z07:00",
			"2006-01-02 15:04:05.999999999-07:00",
			"2006-01-02 15:04:05.999999999-07",
			"2006-01-02 15:04:05Z07:00",
			"2006-01-02 15:04:05-07:00",
			"2006-01-02 15:04:05-07",
		} {
			if tm, err := time.Parse(layout, s); err == nil {
				return tm.UTC(), nil
			}
		}
		for _, layout := range []string{
			"2006-01-02 15:04:05.999999999",
			"2006-01-02 15:04:05",
			"2006-01-02",
		} {
			if tm, err := time.ParseInLocation(layout, s, loc); err == nil {
				return tm.UTC(), nil
			}
		}
		return s, nil
	default:
		return s, nil
	}
}

func toSignedInt64(val any) (int64, error) {
	switch v := val.(type) {
	case int64:
		return v, nil
	case int32:
		return int64(v), nil
	case int16:
		return int64(v), nil
	case int8:
		return int64(v), nil
	case int:
		return int64(v), nil
	case uint64:
		if v > math.MaxInt64 {
			return 0, errors.New("uint64 overflows int64")
		}
		return int64(v), nil
	case uint32:
		return int64(v), nil
	case uint16:
		return int64(v), nil
	case uint8:
		return int64(v), nil
	case string:
		return strconv.ParseInt(v, 10, 64)
	default:
		return 0, fmt.Errorf("cannot convert %T to int64", val)
	}
}

func toUnsignedUint32(val any) (uint32, error) {
	switch v := val.(type) {
	case uint32:
		return v, nil
	case uint64:
		if v > math.MaxUint32 {
			return 0, errors.New("uint64 overflows uint32")
		}
		return uint32(v), nil
	case int64:
		if v < 0 || v > math.MaxUint32 {
			return 0, errors.New("int64 out of uint32 range")
		}
		return uint32(v), nil
	case int32:
		if v < 0 {
			return 0, errors.New("negative int32 for uint32")
		}
		return uint32(v), nil
	case int:
		if v < 0 || int64(v) > math.MaxUint32 {
			return 0, errors.New("int out of uint32 range")
		}
		return uint32(v), nil
	case string:
		u, err := strconv.ParseUint(v, 10, 32)
		return uint32(u), err
	default:
		return 0, fmt.Errorf("cannot convert %T to uint32", val)
	}
}

func toFloat64(val any) (float64, error) {
	switch v := val.(type) {
	case float64:
		return v, nil
	case float32:
		return float64(v), nil
	case int64:
		return float64(v), nil
	case int32:
		return float64(v), nil
	case int16:
		return float64(v), nil
	case int:
		return float64(v), nil
	case string:
		return strconv.ParseFloat(v, 64)
	default:
		return 0, fmt.Errorf("cannot convert %T to float64", val)
	}
}

func toUTF8String(val any) (string, error) {
	var s string
	switch v := val.(type) {
	case string:
		s = v
	case []byte:
		s = string(v)
	default:
		return "", fmt.Errorf("cannot convert %T to UTF-8 string", val)
	}
	if strings.IndexByte(s, 0) >= 0 {
		return "", newPGError("protocol", "22021", false, "PostgreSQL UTF-8 text/JSON cannot contain NUL (0x00) byte", nil)
	}
	if !utf8.ValidString(s) {
		return "", newPGError("protocol", "22021", false, "invalid UTF-8 sequence in PostgreSQL text/JSON parameter", nil)
	}
	return s, nil
}

func toTimeVal(val any, loc *time.Location) (time.Time, error) {
	switch v := val.(type) {
	case time.Time:
		return v, nil
	case string:
		if tm, err := time.Parse(time.RFC3339Nano, v); err == nil {
			return tm, nil
		}
		if tm, err := time.ParseInLocation("2006-01-02", v, loc); err == nil {
			return tm, nil
		}
		return time.Time{}, fmt.Errorf("invalid timestamp string %q", v)
	default:
		return time.Time{}, fmt.Errorf("cannot convert %T to time.Time", val)
	}
}
