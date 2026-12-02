package sqlite

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// SQLite3 File Format v3 constants.
const (
	MagicHeaderString   = "SQLite format 3\x00"
	HeaderSize          = 100
	DefaultPageSize     = 4096
	SQLiteVersionNumber = 3043002

	PageTypeInteriorIndex = 0x02
	PageTypeInteriorTable = 0x05
	PageTypeLeafIndex     = 0x0a
	PageTypeLeafTable     = 0x0d
)

var (
	ErrInvalidHeader    = errors.New("sqlite: invalid database header")
	ErrCorruptVarint    = errors.New("sqlite: truncated or corrupt varint")
	ErrCorruptRecord    = errors.New("sqlite: corrupt serial record")
	ErrCorruptPage      = errors.New("sqlite: corrupt b-tree page")
	ErrConstraint       = errors.New("sqlite: constraint failed")
	ErrTypeMismatch     = errors.New("sqlite: datatype mismatch")
	ErrSyntax           = errors.New("sqlite: syntax error")
	ErrNoSuchTable      = errors.New("sqlite: no such table")
	ErrNoSuchColumn     = errors.New("sqlite: no such column")
	ErrTransactionState = errors.New("sqlite: invalid transaction state")
)

// Header represents the exact 100-byte SQLite3 database header at offset 0 of Page 1.
type Header struct {
	PageSize               uint32 // Bytes 16..17 (65536 encoded as 1)
	WriteVersion           uint8  // Byte 18 (1 = legacy rollback journal)
	ReadVersion            uint8  // Byte 19 (1 = legacy rollback journal)
	ReservedBytes          uint8  // Byte 20 (reserved bytes at end of each page, default 0)
	MaxPayloadFraction     uint8  // Byte 21 (must be 64)
	MinPayloadFraction     uint8  // Byte 22 (must be 32)
	LeafPayloadFraction    uint8  // Byte 23 (must be 32)
	FileChangeCounter      uint32 // Bytes 24..27
	DatabaseSizePages      uint32 // Bytes 28..31
	FirstFreelistTrunkPage uint32 // Bytes 32..35
	TotalFreelistPages     uint32 // Bytes 36..39
	SchemaCookie           uint32 // Bytes 40..43
	SchemaFormat           uint32 // Bytes 44..47 (4)
	DefaultCacheSize       uint32 // Bytes 48..51
	LargestRootPage        uint32 // Bytes 52..55
	TextEncoding           uint32 // Bytes 56..59 (1 = UTF-8)
	UserVersion            uint32 // Bytes 60..63
	IncrementalVacuum      uint32 // Bytes 64..67
	ApplicationID          uint32 // Bytes 68..71
	VersionValidFor        uint32 // Bytes 92..95
	SQLiteVersion          uint32 // Bytes 96..99 (3043002)
}

// NewDefaultHeader returns a standard SQLite3 v3 header for a 4096-byte page UTF-8 database.
func NewDefaultHeader(pageCount uint32) Header {
	return Header{
		PageSize:            DefaultPageSize,
		WriteVersion:        1,
		ReadVersion:         1,
		ReservedBytes:       0,
		MaxPayloadFraction:  64,
		MinPayloadFraction:  32,
		LeafPayloadFraction: 32,
		FileChangeCounter:   1,
		DatabaseSizePages:   pageCount,
		SchemaCookie:        0,
		SchemaFormat:        4,
		TextEncoding:        1,
		VersionValidFor:     1,
		SQLiteVersion:       SQLiteVersionNumber,
	}
}

// UsableSize returns PageSize minus ReservedBytes.
func (h Header) UsableSize() int {
	return int(h.PageSize) - int(h.ReservedBytes)
}

// Validate checks that the header satisfies SQLite3 format v3 invariants.
func (h Header) Validate() error {
	if h.PageSize < 512 || h.PageSize > 65536 || (h.PageSize&(h.PageSize-1)) != 0 {
		return fmt.Errorf("%w: invalid page size %d", ErrInvalidHeader, h.PageSize)
	}
	if h.UsableSize() < 480 {
		return fmt.Errorf("%w: usable page size %d too small", ErrInvalidHeader, h.UsableSize())
	}
	if h.MaxPayloadFraction != 64 || h.MinPayloadFraction != 32 || h.LeafPayloadFraction != 32 {
		return fmt.Errorf("%w: invalid payload fractions (%d/%d/%d)", ErrInvalidHeader,
			h.MaxPayloadFraction, h.MinPayloadFraction, h.LeafPayloadFraction)
	}
	if h.SchemaFormat != 0 && (h.SchemaFormat < 1 || h.SchemaFormat > 4) {
		return fmt.Errorf("%w: unsupported schema format %d", ErrInvalidHeader, h.SchemaFormat)
	}
	if h.TextEncoding != 0 && (h.TextEncoding < 1 || h.TextEncoding > 3) {
		return fmt.Errorf("%w: invalid text encoding %d", ErrInvalidHeader, h.TextEncoding)
	}
	return nil
}

// MarshalBinary encodes the 100-byte SQLite3 database header.
func (h Header) MarshalBinary() ([HeaderSize]byte, error) {
	var out [HeaderSize]byte
	if err := h.Validate(); err != nil {
		return out, err
	}
	copy(out[0:16], MagicHeaderString)
	if h.PageSize == 65536 {
		binary.BigEndian.PutUint16(out[16:18], 1)
	} else {
		binary.BigEndian.PutUint16(out[16:18], uint16(h.PageSize))
	}
	out[18] = h.WriteVersion
	out[19] = h.ReadVersion
	out[20] = h.ReservedBytes
	out[21] = h.MaxPayloadFraction
	out[22] = h.MinPayloadFraction
	out[23] = h.LeafPayloadFraction
	binary.BigEndian.PutUint32(out[24:28], h.FileChangeCounter)
	binary.BigEndian.PutUint32(out[28:32], h.DatabaseSizePages)
	binary.BigEndian.PutUint32(out[32:36], h.FirstFreelistTrunkPage)
	binary.BigEndian.PutUint32(out[36:40], h.TotalFreelistPages)
	binary.BigEndian.PutUint32(out[40:44], h.SchemaCookie)
	binary.BigEndian.PutUint32(out[44:48], h.SchemaFormat)
	binary.BigEndian.PutUint32(out[48:52], h.DefaultCacheSize)
	binary.BigEndian.PutUint32(out[52:56], h.LargestRootPage)
	binary.BigEndian.PutUint32(out[56:60], h.TextEncoding)
	binary.BigEndian.PutUint32(out[60:64], h.UserVersion)
	binary.BigEndian.PutUint32(out[64:68], h.IncrementalVacuum)
	binary.BigEndian.PutUint32(out[68:72], h.ApplicationID)
	// Bytes 72..91 are reserved and remain zero.
	binary.BigEndian.PutUint32(out[92:96], h.VersionValidFor)
	binary.BigEndian.PutUint32(out[96:100], h.SQLiteVersion)
	return out, nil
}

// ParseHeader decodes the 100-byte SQLite3 database header from b.
func ParseHeader(b []byte) (Header, error) {
	if len(b) < HeaderSize {
		return Header{}, fmt.Errorf("%w: expected at least %d bytes, got %d", ErrInvalidHeader, HeaderSize, len(b))
	}
	if string(b[0:16]) != MagicHeaderString {
		return Header{}, fmt.Errorf("%w: bad magic string", ErrInvalidHeader)
	}
	rawPS := binary.BigEndian.Uint16(b[16:18])
	pageSize := uint32(rawPS)
	if rawPS == 1 {
		pageSize = 65536
	}
	h := Header{
		PageSize:               pageSize,
		WriteVersion:           b[18],
		ReadVersion:            b[19],
		ReservedBytes:          b[20],
		MaxPayloadFraction:     b[21],
		MinPayloadFraction:     b[22],
		LeafPayloadFraction:    b[23],
		FileChangeCounter:      binary.BigEndian.Uint32(b[24:28]),
		DatabaseSizePages:      binary.BigEndian.Uint32(b[28:32]),
		FirstFreelistTrunkPage: binary.BigEndian.Uint32(b[32:36]),
		TotalFreelistPages:     binary.BigEndian.Uint32(b[36:40]),
		SchemaCookie:           binary.BigEndian.Uint32(b[40:44]),
		SchemaFormat:           binary.BigEndian.Uint32(b[44:48]),
		DefaultCacheSize:       binary.BigEndian.Uint32(b[48:52]),
		LargestRootPage:        binary.BigEndian.Uint32(b[52:56]),
		TextEncoding:           binary.BigEndian.Uint32(b[56:60]),
		UserVersion:            binary.BigEndian.Uint32(b[60:64]),
		IncrementalVacuum:      binary.BigEndian.Uint32(b[64:68]),
		ApplicationID:          binary.BigEndian.Uint32(b[68:72]),
		VersionValidFor:        binary.BigEndian.Uint32(b[92:96]),
		SQLiteVersion:          binary.BigEndian.Uint32(b[96:100]),
	}
	if h.SchemaFormat == 0 {
		h.SchemaFormat = 4
	}
	if h.TextEncoding == 0 {
		h.TextEncoding = 1
	}
	if err := h.Validate(); err != nil {
		return Header{}, err
	}
	return h, nil
}

// VarintLen returns the exact SQLite 1..9 byte varint length for v.
func VarintLen(v uint64) int {
	switch {
	case v <= 0x7f:
		return 1
	case v <= 0x3fff:
		return 2
	case v <= 0x1fffff:
		return 3
	case v <= 0x0fffffff:
		return 4
	case v <= 0x07ffffffff:
		return 5
	case v <= 0x03ffffffffff:
		return 6
	case v <= 0x01ffffffffffff:
		return 7
	case v <= 0x00ffffffffffffff:
		return 8
	default:
		return 9
	}
}

// PutVarint writes v into dst using SQLite's big-endian 1..9 byte Huffman-like varint encoding.
// dst must have length >= VarintLen(v) (9 bytes is always sufficient).
func PutVarint(dst []byte, v uint64) int {
	if v <= 0x7f {
		dst[0] = byte(v)
		return 1
	}
	if v > 0x00ffffffffffffff {
		dst[0] = 0x80 | byte(v>>57)
		dst[1] = 0x80 | byte((v>>50)&0x7f)
		dst[2] = 0x80 | byte((v>>43)&0x7f)
		dst[3] = 0x80 | byte((v>>36)&0x7f)
		dst[4] = 0x80 | byte((v>>29)&0x7f)
		dst[5] = 0x80 | byte((v>>22)&0x7f)
		dst[6] = 0x80 | byte((v>>15)&0x7f)
		dst[7] = 0x80 | byte((v>>8)&0x7f)
		dst[8] = byte(v)
		return 9
	}
	n := VarintLen(v)
	dst[n-1] = byte(v & 0x7f)
	v >>= 7
	for i := n - 2; i >= 0; i-- {
		dst[i] = 0x80 | byte(v&0x7f)
		v >>= 7
	}
	return n
}

// AppendVarint appends SQLite's varint encoding of v to dst and returns the extended slice.
func AppendVarint(dst []byte, v uint64) []byte {
	var buf [9]byte
	n := PutVarint(buf[:], v)
	return append(dst, buf[:n]...)
}

// GetVarint decodes a SQLite 1..9 byte varint from src, returning (value, bytesRead).
// Returns (0, 0) if src is truncated before the varint terminates.
func GetVarint(src []byte) (uint64, int) {
	var v uint64
	limit := len(src)
	if limit > 8 {
		limit = 8
	}
	for i := 0; i < limit; i++ {
		b := src[i]
		v = (v << 7) | uint64(b&0x7f)
		if b&0x80 == 0 {
			return v, i + 1
		}
	}
	if len(src) >= 9 {
		v = (v << 8) | uint64(src[8])
		return v, 9
	}
	return 0, 0
}

// ValueKind identifies one of SQLite's 5 fundamental storage classes.
type ValueKind uint8

const (
	KindNull ValueKind = iota
	KindInt64
	KindFloat64
	KindText
	KindBlob
)

// Value represents a dynamically typed SQLite storage value.
type Value struct {
	kind      ValueKind
	i64       int64
	f64       float64
	str       string
	blob      []byte
	isJSON    bool
	undefined bool
}

func jsonTextValue(s string) Value {
	return Value{kind: KindText, str: s, isJSON: true}
}

// UndefinedValue returns a sentinel Value marking an unchanged/omitted column in a session changeset or patchset.
func UndefinedValue() Value  { return Value{kind: KindNull, undefined: true} }
func NullValue() Value       { return Value{kind: KindNull} }
func IntValue(v int64) Value { return Value{kind: KindInt64, i64: v} }
func FloatValue(v float64) Value {
	if math.IsNaN(v) {
		return NullValue()
	}
	return Value{kind: KindFloat64, f64: v}
}
func RealValue(v float64) Value { return FloatValue(v) }
func TextValue(s string) Value { return Value{kind: KindText, str: s} }
func BlobValue(b []byte) Value {
	cp := make([]byte, len(b))
	copy(cp, b)
	return Value{kind: KindBlob, blob: cp}
}

func (v Value) Kind() ValueKind   { return v.kind }
func (v Value) IsUndefined() bool { return v.undefined }
func (v Value) IsNull() bool      { return !v.undefined && v.kind == KindNull }
func (v Value) Int64() int64    { return v.i64 }
func (v Value) Float64() float64 {
	if v.kind == KindInt64 {
		return float64(v.i64)
	}
	return v.f64
}
func (v Value) Text() string { return v.str }
func (v Value) Bytes() []byte {
	cp := make([]byte, len(v.blob))
	copy(cp, v.blob)
	return cp
}

// Any converts Value to its canonical Go value suitable for database/sql/driver.
func (v Value) Any() any {
	switch v.kind {
	case KindNull:
		return nil
	case KindInt64:
		return v.i64
	case KindFloat64:
		return v.f64
	case KindText:
		return v.str
	case KindBlob:
		cp := make([]byte, len(v.blob))
		copy(cp, v.blob)
		return cp
	default:
		return nil
	}
}

// ValueFromAny converts a Go parameter into a SQLite Value.
func ValueFromAny(x any) (Value, error) {
	if x == nil {
		return NullValue(), nil
	}
	switch val := x.(type) {
	case Value:
		return val, nil
	case int:
		return IntValue(int64(val)), nil
	case int8:
		return IntValue(int64(val)), nil
	case int16:
		return IntValue(int64(val)), nil
	case int32:
		return IntValue(int64(val)), nil
	case int64:
		return IntValue(val), nil
	case uint:
		if uint64(val) > math.MaxInt64 {
			return Value{}, fmt.Errorf("%w: uint %d overflows int64", ErrTypeMismatch, val)
		}
		return IntValue(int64(val)), nil
	case uint8:
		return IntValue(int64(val)), nil
	case uint16:
		return IntValue(int64(val)), nil
	case uint32:
		return IntValue(int64(val)), nil
	case uint64:
		if val > math.MaxInt64 {
			return Value{}, fmt.Errorf("%w: uint64 %d overflows int64", ErrTypeMismatch, val)
		}
		return IntValue(int64(val)), nil
	case float32:
		return FloatValue(float64(val)), nil
	case float64:
		return FloatValue(val), nil
	case bool:
		if val {
			return IntValue(1), nil
		}
		return IntValue(0), nil
	case string:
		return TextValue(val), nil
	case []byte:
		if val == nil {
			return NullValue(), nil
		}
		return BlobValue(val), nil
	default:
		return TextValue(fmt.Sprint(val)), nil
	}
}

// AsString converts a non-null Value into its SQLite string representation.
func (v Value) AsString() string {
	switch v.kind {
	case KindNull:
		return ""
	case KindInt64:
		return strconv.FormatInt(v.i64, 10)
	case KindFloat64:
		return strconv.FormatFloat(v.f64, 'g', -1, 64)
	case KindText:
		return v.str
	case KindBlob:
		return string(v.blob)
	default:
		return ""
	}
}

// CompareValues implements SQLite's exact fundamental storage-class ordering:
// NULL < INTEGER/REAL (numeric) < TEXT (UTF-8 BINARY) < BLOB.
func CompareValues(a, b Value) int {
	rank := func(k ValueKind) int {
		switch k {
		case KindNull:
			return 0
		case KindInt64, KindFloat64:
			return 1
		case KindText:
			return 2
		case KindBlob:
			return 3
		default:
			return 0
		}
	}
	ra, rb := rank(a.kind), rank(b.kind)
	if ra != rb {
		if ra < rb {
			return -1
		}
		return 1
	}
	switch ra {
	case 0:
		return 0
	case 1:
		if a.kind == KindInt64 && b.kind == KindInt64 {
			if a.i64 < b.i64 {
				return -1
			}
			if a.i64 > b.i64 {
				return 1
			}
			return 0
		}
		if a.kind == KindFloat64 && b.kind == KindFloat64 {
			if a.f64 < b.f64 {
				return -1
			}
			if a.f64 > b.f64 {
				return 1
			}
			return 0
		}
		if a.kind == KindInt64 {
			return compareIntFloat(a.i64, b.f64)
		}
		return -compareIntFloat(b.i64, a.f64)
	case 2:
		return strings.Compare(a.str, b.str)
	case 3:
		return bytes.Compare(a.blob, b.blob)
	default:
		return 0
	}
}

func compareIntFloat(i int64, f float64) int {
	if math.IsInf(f, -1) || f < -9223372036854775808.0 {
		return 1
	}
	if math.IsInf(f, 1) || f >= 9223372036854775808.0 {
		return -1
	}
	const maxExactInt = 1 << 53
	if i >= -maxExactInt && i <= maxExactInt {
		fi := float64(i)
		if fi < f {
			return -1
		}
		if fi > f {
			return 1
		}
		return 0
	}
	// Beyond 2^53, IEEE-754 float64 values have zero fractional bits and int64(f) is exact.
	fi := int64(f)
	if i < fi {
		return -1
	}
	if i > fi {
		return 1
	}
	return 0
}

// ColumnAffinity models SQLite3 type affinity rules.
type ColumnAffinity uint8

const (
	AffinityBlob ColumnAffinity = iota
	AffinityText
	AffinityNumeric
	AffinityInteger
	AffinityReal
)

// DetermineAffinity maps a declared SQL column type name to its SQLite3 affinity.
func DetermineAffinity(declaredType string) ColumnAffinity {
	up := strings.ToUpper(strings.TrimSpace(declaredType))
	if up == "" {
		return AffinityBlob
	}
	if strings.Contains(up, "INT") {
		return AffinityInteger
	}
	if strings.Contains(up, "CHAR") || strings.Contains(up, "CLOB") || strings.Contains(up, "TEXT") {
		return AffinityText
	}
	if strings.Contains(up, "BLOB") {
		return AffinityBlob
	}
	if strings.Contains(up, "REAL") || strings.Contains(up, "FLOA") || strings.Contains(up, "DOUB") {
		return AffinityReal
	}
	return AffinityNumeric
}

// ApplyAffinity applies SQLite3 column affinity conversion to v.
func ApplyAffinity(v Value, aff ColumnAffinity) Value {
	if v.IsNull() {
		return v
	}
	switch aff {
	case AffinityInteger, AffinityNumeric:
		switch v.kind {
		case KindInt64:
			return v
		case KindFloat64:
			if !math.IsInf(v.f64, 0) && v.f64 >= -9223372036854775808.0 && v.f64 < 9223372036854775808.0 {
				i := int64(v.f64)
				if float64(i) == v.f64 {
					return IntValue(i)
				}
			}
			return v
		case KindText:
			s := strings.TrimSpace(v.str)
			if s == "" {
				return v
			}
			if i, err := strconv.ParseInt(s, 10, 64); err == nil {
				return IntValue(i)
			}
			if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
				if f >= -9223372036854775808.0 && f < 9223372036854775808.0 {
					i := int64(f)
					if float64(i) == f {
						return IntValue(i)
					}
				}
				return FloatValue(f)
			}
			return v
		default:
			return v
		}
	case AffinityReal:
		switch v.kind {
		case KindInt64:
			return FloatValue(float64(v.i64))
		case KindText:
			s := strings.TrimSpace(v.str)
			if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
				return FloatValue(f)
			}
			return v
		default:
			return v
		}
	case AffinityText:
		switch v.kind {
		case KindInt64, KindFloat64:
			return TextValue(v.AsString())
		default:
			return v
		}
	default:
		return v
	}
}

// SerialTypeOf returns the exact SQLite schema-format-4 serial type code for v.
func SerialTypeOf(v Value) uint64 {
	switch v.kind {
	case KindNull:
		return 0
	case KindInt64:
		x := v.i64
		switch {
		case x == 0:
			return 8
		case x == 1:
			return 9
		case x >= -128 && x <= 127:
			return 1
		case x >= -32768 && x <= 32767:
			return 2
		case x >= -8388608 && x <= 8388607:
			return 3
		case x >= -2147483648 && x <= 2147483647:
			return 4
		case x >= -140737488355328 && x <= 140737488355327:
			return 5
		default:
			return 6
		}
	case KindFloat64:
		if math.IsNaN(v.f64) {
			return 0
		}
		return 7
	case KindBlob:
		return uint64(len(v.blob))*2 + 12
	case KindText:
		return uint64(len(v.str))*2 + 13
	default:
		return 0
	}
}

func serialTypeContentLen(st uint64) (int, error) {
	switch st {
	case 0, 8, 9:
		return 0, nil
	case 1:
		return 1, nil
	case 2:
		return 2, nil
	case 3:
		return 3, nil
	case 4:
		return 4, nil
	case 5:
		return 6, nil
	case 6, 7:
		return 8, nil
	case 10, 11:
		return 0, fmt.Errorf("%w: reserved serial type %d", ErrCorruptRecord, st)
	default:
		if st%2 == 0 {
			return int((st - 12) / 2), nil
		}
		return int((st - 13) / 2), nil
	}
}

// EncodeRecord encodes values into the exact SQLite Serial Type Record format.
func EncodeRecord(values []Value) []byte {
	serialTypes := make([]uint64, len(values))
	stBytesLen := 0
	bodyLen := 0
	for i, v := range values {
		st := SerialTypeOf(v)
		serialTypes[i] = st
		stBytesLen += VarintLen(st)
		cl, _ := serialTypeContentLen(st)
		bodyLen += cl
	}
	// Header length includes the varint encoding of headerLen itself.
	hdrLen := stBytesLen + 1
	for hdrLen != stBytesLen+VarintLen(uint64(hdrLen)) {
		hdrLen = stBytesLen + VarintLen(uint64(hdrLen))
	}

	out := make([]byte, 0, hdrLen+bodyLen)
	out = AppendVarint(out, uint64(hdrLen))
	for _, st := range serialTypes {
		out = AppendVarint(out, st)
	}
	for i, v := range values {
		st := serialTypes[i]
		switch st {
		case 0, 8, 9:
			// 0 bytes
		case 1:
			out = append(out, byte(v.i64))
		case 2:
			out = append(out, byte(v.i64>>8), byte(v.i64))
		case 3:
			out = append(out, byte(v.i64>>16), byte(v.i64>>8), byte(v.i64))
		case 4:
			var b [4]byte
			binary.BigEndian.PutUint32(b[:], uint32(v.i64))
			out = append(out, b[:]...)
		case 5:
			out = append(out,
				byte(v.i64>>40), byte(v.i64>>32), byte(v.i64>>24),
				byte(v.i64>>16), byte(v.i64>>8), byte(v.i64))
		case 6:
			var b [8]byte
			binary.BigEndian.PutUint64(b[:], uint64(v.i64))
			out = append(out, b[:]...)
		case 7:
			var b [8]byte
			binary.BigEndian.PutUint64(b[:], math.Float64bits(v.f64))
			out = append(out, b[:]...)
		default:
			if st%2 == 0 {
				out = append(out, v.blob...)
			} else {
				out = append(out, v.str...)
			}
		}
	}
	return out
}

// DecodeRecord decodes a SQLite Serial Type Record payload into a slice of Values.
func DecodeRecord(data []byte) ([]Value, error) {
	return decodeRecordInto(nil, data)
}

func decodeSerialValueFromRaw(st uint64, raw []byte) Value {
	switch st {
	case 0:
		return NullValue()
	case 8:
		return IntValue(0)
	case 9:
		return IntValue(1)
	case 1:
		return IntValue(int64(int8(raw[0])))
	case 2:
		u := binary.BigEndian.Uint16(raw)
		return IntValue(int64(int16(u)))
	case 3:
		u := int32(raw[0])<<16 | int32(raw[1])<<8 | int32(raw[2])
		if u&0x800000 != 0 {
			u |= -0x1000000
		}
		return IntValue(int64(u))
	case 4:
		u := binary.BigEndian.Uint32(raw)
		return IntValue(int64(int32(u)))
	case 5:
		u := int64(raw[0])<<40 | int64(raw[1])<<32 | int64(raw[2])<<24 |
			int64(raw[3])<<16 | int64(raw[4])<<8 | int64(raw[5])
		if u&0x0000800000000000 != 0 {
			u |= ^int64(0x0000ffffffffffff)
		}
		return IntValue(u)
	case 6:
		u := binary.BigEndian.Uint64(raw)
		return IntValue(int64(u))
	case 7:
		u := binary.BigEndian.Uint64(raw)
		return FloatValue(math.Float64frombits(u))
	default:
		if st%2 == 0 {
			return BlobValue(raw)
		}
		return TextValue(string(raw))
	}
}

func compareBytesToString(b []byte, s string) int {
	minLen := len(b)
	if len(s) < minLen {
		minLen = len(s)
	}
	for i := 0; i < minLen; i++ {
		if b[i] != s[i] {
			if b[i] < s[i] {
				return -1
			}
			return 1
		}
	}
	if len(b) < len(s) {
		return -1
	}
	if len(b) > len(s) {
		return 1
	}
	return 0
}

func compareSerialFieldToValue(st uint64, raw []byte, target Value) int {
	if st >= 12 {
		if st%2 == 1 {
			switch target.kind {
			case KindNull, KindInt64, KindFloat64:
				return 1
			case KindText:
				return compareBytesToString(raw, target.str)
			case KindBlob:
				return -1
			default:
				return 1
			}
		}
		if target.kind == KindBlob {
			return bytes.Compare(raw, target.blob)
		}
		return 1
	}
	return CompareValues(decodeSerialValueFromRaw(st, raw), target)
}

func isSerialTypeNull(st uint64, raw []byte) bool {
	if st == 0 {
		return true
	}
	if st == 7 && len(raw) == 8 {
		return math.IsNaN(math.Float64frombits(binary.BigEndian.Uint64(raw)))
	}
	return false
}

func compareRawRecordPrefix(data []byte, prefix []Value, desc []bool) (int, error) {
	if len(data) == 0 {
		return 0, fmt.Errorf("%w: empty record", ErrCorruptRecord)
	}
	hdrLenU64, n := GetVarint(data)
	if n == 0 || hdrLenU64 > uint64(len(data)) || hdrLenU64 < uint64(n) {
		return 0, fmt.Errorf("%w: invalid record header length", ErrCorruptRecord)
	}
	hdrLen := int(hdrLenU64)
	pos := n
	bodyPos := hdrLen
	for i := 0; i < len(prefix); i++ {
		if pos >= hdrLen {
			return 0, fmt.Errorf("%w: record has fewer columns than index prefix", ErrCorruptRecord)
		}
		st, m := GetVarint(data[pos:hdrLen])
		if m == 0 {
			return 0, fmt.Errorf("%w: truncated serial type in record header", ErrCorruptRecord)
		}
		pos += m
		cl, err := serialTypeContentLen(st)
		if err != nil {
			return 0, err
		}
		if cl < 0 || bodyPos+cl > len(data) {
			return 0, fmt.Errorf("%w: record body truncated for serial type %d", ErrCorruptRecord, st)
		}
		raw := data[bodyPos : bodyPos+cl]
		bodyPos += cl
		cmp := compareSerialFieldToValue(st, raw, prefix[i])
		if cmp != 0 {
			if i < len(desc) && desc[i] {
				return -cmp, nil
			}
			return cmp, nil
		}
	}
	return 0, nil
}

func compareRawRecordRangeStart(
	data []byte,
	eqPrefix []Value,
	hasStart bool,
	startVal Value,
	startInc bool,
	skipNullRangeCol bool,
	desc []bool,
) (int, error) {
	if len(data) == 0 {
		return 0, fmt.Errorf("%w: empty record", ErrCorruptRecord)
	}
	hdrLenU64, n := GetVarint(data)
	if n == 0 || hdrLenU64 > uint64(len(data)) || hdrLenU64 < uint64(n) {
		return 0, fmt.Errorf("%w: invalid record header length", ErrCorruptRecord)
	}
	hdrLen := int(hdrLenU64)
	pos := n
	bodyPos := hdrLen
	k := len(eqPrefix)
	for i := 0; i < k; i++ {
		if pos >= hdrLen {
			return -1, nil
		}
		st, m := GetVarint(data[pos:hdrLen])
		if m == 0 {
			return 0, fmt.Errorf("%w: truncated serial type in record header", ErrCorruptRecord)
		}
		pos += m
		cl, err := serialTypeContentLen(st)
		if err != nil {
			return 0, err
		}
		if cl < 0 || bodyPos+cl > len(data) {
			return 0, fmt.Errorf("%w: record body truncated for serial type %d", ErrCorruptRecord, st)
		}
		raw := data[bodyPos : bodyPos+cl]
		bodyPos += cl
		cmpP := compareSerialFieldToValue(st, raw, eqPrefix[i])
		if cmpP != 0 {
			if i < len(desc) && desc[i] {
				return -cmpP, nil
			}
			return cmpP, nil
		}
	}
	if pos >= hdrLen {
		return 0, nil
	}
	stK, m := GetVarint(data[pos:hdrLen])
	if m == 0 {
		return 0, fmt.Errorf("%w: truncated serial type in record header", ErrCorruptRecord)
	}
	clK, err := serialTypeContentLen(stK)
	if err != nil {
		return 0, err
	}
	if clK < 0 || bodyPos+clK > len(data) {
		return 0, fmt.Errorf("%w: record body truncated for serial type %d", ErrCorruptRecord, stK)
	}
	rawK := data[bodyPos : bodyPos+clK]
	isDescK := k < len(desc) && desc[k]
	if skipNullRangeCol && isSerialTypeNull(stK, rawK) && !isDescK {
		return -1, nil
	}
	if !hasStart {
		return 0, nil
	}
	c := compareSerialFieldToValue(stK, rawK, startVal)
	if isDescK {
		c = -c
	}
	if c < 0 || (c == 0 && !startInc) {
		return -1, nil
	}
	return 0, nil
}

func evalRawRecordRangeEnd(
	data []byte,
	eqPrefix []Value,
	hasEnd bool,
	endVal Value,
	endInc bool,
	skipNullRangeCol bool,
	desc []bool,
) (pastEnd bool, skipNull bool, err error) {
	if len(data) == 0 {
		return false, false, fmt.Errorf("%w: empty record", ErrCorruptRecord)
	}
	hdrLenU64, n := GetVarint(data)
	if n == 0 || hdrLenU64 > uint64(len(data)) || hdrLenU64 < uint64(n) {
		return false, false, fmt.Errorf("%w: invalid record header length", ErrCorruptRecord)
	}
	hdrLen := int(hdrLenU64)
	pos := n
	bodyPos := hdrLen
	k := len(eqPrefix)
	for i := 0; i < k; i++ {
		if pos >= hdrLen {
			return false, false, nil
		}
		st, m := GetVarint(data[pos:hdrLen])
		if m == 0 {
			return false, false, fmt.Errorf("%w: truncated serial type in record header", ErrCorruptRecord)
		}
		pos += m
		cl, cerr := serialTypeContentLen(st)
		if cerr != nil {
			return false, false, cerr
		}
		if cl < 0 || bodyPos+cl > len(data) {
			return false, false, fmt.Errorf("%w: record body truncated for serial type %d", ErrCorruptRecord, st)
		}
		raw := data[bodyPos : bodyPos+cl]
		bodyPos += cl
		cmpP := compareSerialFieldToValue(st, raw, eqPrefix[i])
		if cmpP != 0 {
			if i < len(desc) && desc[i] {
				cmpP = -cmpP
			}
			return cmpP > 0, false, nil
		}
	}
	if pos >= hdrLen {
		return false, false, nil
	}
	stK, m := GetVarint(data[pos:hdrLen])
	if m == 0 {
		return false, false, fmt.Errorf("%w: truncated serial type in record header", ErrCorruptRecord)
	}
	clK, cerr := serialTypeContentLen(stK)
	if cerr != nil {
		return false, false, cerr
	}
	if clK < 0 || bodyPos+clK > len(data) {
		return false, false, fmt.Errorf("%w: record body truncated for serial type %d", ErrCorruptRecord, stK)
	}
	rawK := data[bodyPos : bodyPos+clK]
	isDescK := k < len(desc) && desc[k]
	isNullK := isSerialTypeNull(stK, rawK)
	if skipNullRangeCol && isNullK && isDescK {
		return true, false, nil
	}
	if hasEnd {
		c := compareSerialFieldToValue(stK, rawK, endVal)
		if isDescK {
			c = -c
		}
		if c > 0 || (c == 0 && !endInc) {
			return true, false, nil
		}
	}
	return false, skipNullRangeCol && isNullK, nil
}

func extractRawRecordLastInt64(data []byte) (int64, error) {
	if len(data) == 0 {
		return 0, fmt.Errorf("%w: empty record", ErrCorruptRecord)
	}
	hdrLenU64, n := GetVarint(data)
	if n == 0 || hdrLenU64 > uint64(len(data)) || hdrLenU64 < uint64(n) {
		return 0, fmt.Errorf("%w: invalid record header length", ErrCorruptRecord)
	}
	hdrLen := int(hdrLenU64)
	pos := n
	bodyPos := hdrLen
	var lastST uint64
	var lastOff, lastLen int
	hasCol := false
	for pos < hdrLen {
		st, m := GetVarint(data[pos:hdrLen])
		if m == 0 {
			return 0, fmt.Errorf("%w: truncated serial type in record header", ErrCorruptRecord)
		}
		pos += m
		cl, err := serialTypeContentLen(st)
		if err != nil {
			return 0, err
		}
		if cl < 0 || bodyPos+cl > len(data) {
			return 0, fmt.Errorf("%w: record body truncated for serial type %d", ErrCorruptRecord, st)
		}
		lastST = st
		lastOff = bodyPos
		lastLen = cl
		bodyPos += cl
		hasCol = true
	}
	if !hasCol {
		return 0, fmt.Errorf("%w: empty index record columns", ErrCorruptRecord)
	}
	return decodeSerialValueFromRaw(lastST, data[lastOff:lastOff+lastLen]).Int64(), nil
}

func decodeRTreeNodeRecordRaw(data []byte) (level int, parent int64, rawEntries []byte, err error) {
	if len(data) == 0 {
		return 0, 0, nil, fmt.Errorf("%w: empty record", ErrCorruptRecord)
	}
	hdrLenU64, n := GetVarint(data)
	if n == 0 || hdrLenU64 > uint64(len(data)) || hdrLenU64 < uint64(n) {
		return 0, 0, nil, fmt.Errorf("%w: invalid record header length", ErrCorruptRecord)
	}
	hdrLen := int(hdrLenU64)
	var st [4]uint64
	pos := n
	for i := 0; i < 4; i++ {
		if pos >= hdrLen {
			return 0, 0, nil, fmt.Errorf("%w: R-Tree node record has < 4 columns", ErrCorruptRecord)
		}
		v, m := GetVarint(data[pos:hdrLen])
		if m == 0 {
			return 0, 0, nil, fmt.Errorf("%w: truncated serial type in record header", ErrCorruptRecord)
		}
		st[i] = v
		pos += m
	}
	bodyPos := hdrLen
	for i := 0; i < 4; i++ {
		cl, cerr := serialTypeContentLen(st[i])
		if cerr != nil {
			return 0, 0, nil, cerr
		}
		if cl < 0 || bodyPos+cl > len(data) {
			return 0, 0, nil, fmt.Errorf("%w: record body truncated for serial type %d", ErrCorruptRecord, st[i])
		}
		raw := data[bodyPos : bodyPos+cl]
		bodyPos += cl
		switch i {
		case 1:
			level = int(decodeSerialValueFromRaw(st[1], raw).Int64())
		case 2:
			parent = decodeSerialValueFromRaw(st[2], raw).Int64()
		case 3:
			if st[3] >= 12 && st[3]%2 == 0 {
				rawEntries = raw
			}
		}
	}
	return level, parent, rawEntries, nil
}

func decodeRecordRangeInto(dst []Value, data []byte, startCol int) error {
	if len(data) == 0 {
		return fmt.Errorf("%w: empty record", ErrCorruptRecord)
	}
	hdrLenU64, n := GetVarint(data)
	if n == 0 || hdrLenU64 > uint64(len(data)) || hdrLenU64 < uint64(n) {
		return fmt.Errorf("%w: invalid record header length", ErrCorruptRecord)
	}
	hdrLen := int(hdrLenU64)
	pos := n
	bodyPos := hdrLen
	endCol := startCol + len(dst)
	for col := 0; pos < hdrLen && col < endCol; col++ {
		st, m := GetVarint(data[pos:hdrLen])
		if m == 0 {
			return fmt.Errorf("%w: truncated serial type in record header", ErrCorruptRecord)
		}
		pos += m
		cl, err := serialTypeContentLen(st)
		if err != nil {
			return err
		}
		if cl < 0 || bodyPos+cl > len(data) {
			return fmt.Errorf("%w: record body truncated for serial type %d", ErrCorruptRecord, st)
		}
		if col >= startCol {
			dst[col-startCol] = decodeSerialValueFromRaw(st, data[bodyPos:bodyPos+cl])
		}
		bodyPos += cl
	}
	return nil
}

func decodeRecordInto(dst []Value, data []byte) ([]Value, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("%w: empty record", ErrCorruptRecord)
	}
	hdrLenU64, n := GetVarint(data)
	if n == 0 || hdrLenU64 > uint64(len(data)) || hdrLenU64 < uint64(n) {
		return nil, fmt.Errorf("%w: invalid record header length", ErrCorruptRecord)
	}
	hdrLen := int(hdrLenU64)

	var stBuf [32]uint64
	serialTypes := stBuf[:0]
	pos := n
	for pos < hdrLen {
		st, m := GetVarint(data[pos:hdrLen])
		if m == 0 {
			return nil, fmt.Errorf("%w: truncated serial type in record header", ErrCorruptRecord)
		}
		serialTypes = append(serialTypes, st)
		pos += m
	}

	var values []Value
	if cap(dst) >= len(serialTypes) {
		values = dst[:len(serialTypes)]
	} else {
		values = make([]Value, len(serialTypes))
	}
	bodyPos := hdrLen
	for i, st := range serialTypes {
		cl, err := serialTypeContentLen(st)
		if err != nil {
			return nil, err
		}
		if cl < 0 || bodyPos+cl > len(data) {
			return nil, fmt.Errorf("%w: record body truncated for serial type %d", ErrCorruptRecord, st)
		}
		raw := data[bodyPos : bodyPos+cl]
		bodyPos += cl
		values[i] = decodeSerialValueFromRaw(st, raw)
	}
	return values, nil
}

func decodeTableRowProjectedInto(dst []Value, ts *tableSchema, rowid int64, data []byte, neededMask uint64) ([]Value, error) {
	if ts.HasVirtualGenerated {
		neededMask = ^uint64(0)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("%w: empty record", ErrCorruptRecord)
	}
	hdrLenU64, n := GetVarint(data)
	if n == 0 || hdrLenU64 > uint64(len(data)) || hdrLenU64 < uint64(n) {
		return nil, fmt.Errorf("%w: invalid record header length", ErrCorruptRecord)
	}
	hdrLen := int(hdrLenU64)

	var stBuf [32]uint64
	serialTypes := stBuf[:0]
	pos := n
	for pos < hdrLen {
		st, m := GetVarint(data[pos:hdrLen])
		if m == 0 {
			return nil, fmt.Errorf("%w: truncated serial type in record header", ErrCorruptRecord)
		}
		serialTypes = append(serialTypes, st)
		pos += m
	}

	nCols := len(ts.Columns)
	var out []Value
	if cap(dst) >= nCols {
		out = dst[:nCols]
	} else {
		out = make([]Value, nCols)
	}

	hasPhysMap := len(ts.PhysicalColIndices) > 0 || ts.HasVirtualGenerated
	physCount := nCols
	if hasPhysMap {
		physCount = len(ts.PhysicalColIndices)
	}

	bodyPos := hdrLen
	for pSlot, st := range serialTypes {
		cl, err := serialTypeContentLen(st)
		if err != nil {
			return nil, err
		}
		if cl < 0 || bodyPos+cl > len(data) {
			return nil, fmt.Errorf("%w: record body truncated for serial type %d", ErrCorruptRecord, st)
		}
		raw := data[bodyPos : bodyPos+cl]
		bodyPos += cl

		if pSlot >= physCount {
			continue
		}
		lIdx := pSlot
		if hasPhysMap {
			lIdx = ts.PhysicalColIndices[pSlot]
		}
		if lIdx == ts.RowIDColIdx {
			out[lIdx] = IntValue(rowid)
		} else if neededMask == ^uint64(0) || lIdx >= 64 || (neededMask&(uint64(1)<<uint(lIdx))) != 0 {
			out[lIdx] = decodeSerialValueFromRaw(st, raw)
		} else {
			out[lIdx] = NullValue()
		}
	}

	for pSlot := len(serialTypes); pSlot < physCount; pSlot++ {
		lIdx := pSlot
		if hasPhysMap {
			lIdx = ts.PhysicalColIndices[pSlot]
		}
		if lIdx == ts.RowIDColIdx {
			out[lIdx] = IntValue(rowid)
		} else if ts.Columns[lIdx].HasLiteralDefault {
			out[lIdx] = ts.Columns[lIdx].DefaultVal
		} else {
			out[lIdx] = NullValue()
		}
	}

	if ts.HasVirtualGenerated {
		if err := evalVirtualGeneratedColumns(ts, rowid, true, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}
