// Provenance: First-party RawGo BSON 1.1 implementation incorporated from primitives/bson/types.go
// and maintained independently within github.com/ericsonweah/rawgo/primitives/rawmongo per AGENTS.md.
package rawmongo

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// Type represents a single-byte BSON 1.1 element type identifier.
type Type byte

// BSON 1.1 wire element type constants (including current and deprecated legacy types).
const (
	TypeDouble        Type = 0x01
	TypeString        Type = 0x02
	TypeEmbeddedDoc   Type = 0x03
	TypeArray         Type = 0x04
	TypeBinary        Type = 0x05
	TypeUndefined     Type = 0x06 // Deprecated in BSON 1.1; supported for full corpus/legacy compatibility.
	TypeObjectID      Type = 0x07
	TypeBoolean       Type = 0x08
	TypeDateTime      Type = 0x09
	TypeNull          Type = 0x0A
	TypeRegex         Type = 0x0B
	TypeDBPointer     Type = 0x0C // Deprecated in BSON 1.1; supported for full corpus/legacy compatibility.
	TypeJavaScript    Type = 0x0D
	TypeSymbol        Type = 0x0E // Deprecated in BSON 1.1; supported for full corpus/legacy compatibility.
	TypeCodeWithScope Type = 0x0F // Deprecated in BSON 1.1; supported for full corpus/legacy compatibility.
	TypeInt32         Type = 0x10
	TypeTimestamp     Type = 0x11
	TypeInt64         Type = 0x12
	TypeDecimal128    Type = 0x13
	TypeMinKey        Type = 0xFF
	TypeMaxKey        Type = 0x7F
)

// IsValid reports whether t is a defined BSON 1.1 element type code.
func (t Type) IsValid() bool {
	switch t {
	case TypeDouble, TypeString, TypeEmbeddedDoc, TypeArray, TypeBinary,
		TypeUndefined, TypeObjectID, TypeBoolean, TypeDateTime, TypeNull,
		TypeRegex, TypeDBPointer, TypeJavaScript, TypeSymbol, TypeCodeWithScope,
		TypeInt32, TypeTimestamp, TypeInt64, TypeDecimal128, TypeMinKey, TypeMaxKey:
		return true
	default:
		return false
	}
}

// String returns the human-readable BSON specification name for t.
func (t Type) String() string {
	switch t {
	case TypeDouble:
		return "double"
	case TypeString:
		return "string"
	case TypeEmbeddedDoc:
		return "document"
	case TypeArray:
		return "array"
	case TypeBinary:
		return "binData"
	case TypeUndefined:
		return "undefined"
	case TypeObjectID:
		return "objectId"
	case TypeBoolean:
		return "bool"
	case TypeDateTime:
		return "date"
	case TypeNull:
		return "null"
	case TypeRegex:
		return "regex"
	case TypeDBPointer:
		return "dbPointer"
	case TypeJavaScript:
		return "javascript"
	case TypeSymbol:
		return "symbol"
	case TypeCodeWithScope:
		return "javascriptWithScope"
	case TypeInt32:
		return "int"
	case TypeTimestamp:
		return "timestamp"
	case TypeInt64:
		return "long"
	case TypeDecimal128:
		return "decimal"
	case TypeMinKey:
		return "minKey"
	case TypeMaxKey:
		return "maxKey"
	default:
		return fmt.Sprintf("unknown(0x%02x)", byte(t))
	}
}

// Binary subtype constants defined by the BSON 1.1 specification.
const (
	SubtypeGeneric     byte = 0x00 // Default binary payload.
	SubtypeFunction    byte = 0x01 // Compiled/serialized function bytes.
	SubtypeBinaryOld   byte = 0x02 // Deprecated old binary (wire payload prefixed with inner int32 length).
	SubtypeUUIDOld     byte = 0x03 // Deprecated legacy driver-byte-order UUID.
	SubtypeUUID        byte = 0x04 // Standard RFC 4122 / RFC 9562 16-byte UUID.
	SubtypeMD5         byte = 0x05 // 16-byte MD5 digest.
	SubtypeEncrypted   byte = 0x06 // Client-Side Field-Level / Queryable Encryption payload (opaque transport).
	SubtypeColumn      byte = 0x07 // Compressed time-series BSON column payload (opaque transport).
	SubtypeSensitive   byte = 0x08 // Sensitive binary payload (opaque transport).
	SubtypeVector      byte = 0x09 // Standardized BSON vector binary payload (opaque transport + helpers).
	SubtypeUserDefined byte = 0x80 // Start of user-defined binary subtype range (0x80–0xFF).
)

// E represents a single key-value element inside an ordered BSON document D.
type E struct {
	Key   string
	Value any
}

// D represents an ordered BSON document as a slice of key-value elements.
// Unlike M (map[string]any), D preserves exact field insertion order and
// duplicate-key semantics required by BSON command documents, index specifications,
// and lossless Extended JSON round trips.
type D []E

// Map converts d into an unordered M map. If d contains duplicate keys, later
// elements overwrite earlier ones. Nested D values are converted recursively.
func (d D) Map() M {
	m := make(M, len(d))
	for _, elem := range d {
		switch v := elem.Value.(type) {
		case D:
			m[elem.Key] = v.Map()
		case A:
			cp := make(A, len(v))
			for i, item := range v {
				if sub, ok := item.(D); ok {
					cp[i] = sub.Map()
				} else {
					cp[i] = item
				}
			}
			m[elem.Key] = cp
		default:
			m[elem.Key] = elem.Value
		}
	}
	return m
}

// Index returns the position of the first element with Key == key, or -1 if absent.
func (d D) Index(key string) int {
	for i := range d {
		if d[i].Key == key {
			return i
		}
	}
	return -1
}

// Lookup returns the value of the first element matching key and true, or (nil, false).
func (d D) Lookup(key string) (any, bool) {
	for i := range d {
		if d[i].Key == key {
			return d[i].Value, true
		}
	}
	return nil, false
}

// Set updates the first element matching key in place, or appends a new element if absent.
func (d *D) Set(key string, value any) {
	for i := range *d {
		if (*d)[i].Key == key {
			(*d)[i].Value = value
			return
		}
	}
	*d = append(*d, E{Key: key, Value: value})
}

// Delete removes all elements with Key == key from d in place, returning true if any were removed.
func (d *D) Delete(key string) bool {
	removed := false
	out := (*d)[:0]
	for _, el := range *d {
		if el.Key == key {
			removed = true
			continue
		}
		out = append(out, el)
	}
	*d = out
	return removed
}

// M is an unordered Go map representation of a BSON document.
// Iteration order when encoding M is non-deterministic unless Options.SortMapKeys is enabled.
type M map[string]any

// ToD converts m into an ordered D slice.
func (m M) ToD() D {
	out := make(D, 0, len(m))
	for k, v := range m {
		out = append(out, E{Key: k, Value: v})
	}
	return out
}

// A is an ordered slice representation of a BSON array.
type A []any

// Binary represents a BSON binary value (type 0x05) with an explicit subtype byte.
// Specialized subtypes (0x06 Encrypted, 0x07 Column, 0x08 Sensitive, 0x09 Vector,
// and 0x80–0xFF User-Defined) preserve Data bit-for-bit as opaque bytes.
type Binary struct {
	Subtype byte
	Data    []byte
}

// Equal reports whether b and other have identical Subtype and byte-for-byte Data.
func (b Binary) Equal(other Binary) bool {
	return b.Subtype == other.Subtype && bytes.Equal(b.Data, other.Data)
}

// Clone returns a deep copy of Binary with its own backing byte slice.
func (b Binary) Clone() Binary {
	if b.Data == nil {
		return Binary{Subtype: b.Subtype}
	}
	cp := make([]byte, len(b.Data))
	copy(cp, b.Data)
	return Binary{Subtype: b.Subtype, Data: cp}
}

// UUID represents a standard 16-byte RFC 4122 / RFC 9562 UUID mapped to BSON Binary Subtype 0x04.
type UUID [16]byte

// NewUUIDV4 generates a random RFC 4122 version 4 UUID using crypto/rand.
func NewUUIDV4() (UUID, error) {
	var u UUID
	if _, err := rand.Read(u[:]); err != nil {
		return UUID{}, fmt.Errorf("bson: crypto/rand UUID generation failed: %w", err)
	}
	u[6] = (u[6] & 0x0f) | 0x40 // Version 4
	u[8] = (u[8] & 0x3f) | 0x80 // Variant RFC 4122
	return u, nil
}

// ParseUUID parses a canonical 36-character hyphenated UUID ("xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx")
// into a 16-byte UUID.
func ParseUUID(s string) (UUID, error) {
	var u UUID
	if len(s) != 36 || s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
		return u, ErrInvalidUUID
	}
	groups := [5][2]int{{0, 8}, {9, 13}, {14, 18}, {19, 23}, {24, 36}}
	dstOff := 0
	for _, g := range groups {
		part := s[g[0]:g[1]]
		for i := 0; i < len(part); i += 2 {
			hi := unhexTable[part[i]]
			lo := unhexTable[part[i+1]]
			if hi == 0xFF || lo == 0xFF {
				return UUID{}, ErrInvalidUUID
			}
			u[dstOff] = (hi << 4) | lo
			dstOff++
		}
	}
	return u, nil
}

// String formats u as a lowercase 36-character RFC 4122 string ("xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx").
func (u UUID) String() string {
	var buf [36]byte
	hex.Encode(buf[0:8], u[0:4])
	buf[8] = '-'
	hex.Encode(buf[9:13], u[4:6])
	buf[13] = '-'
	hex.Encode(buf[14:18], u[6:8])
	buf[18] = '-'
	hex.Encode(buf[19:23], u[8:10])
	buf[23] = '-'
	hex.Encode(buf[24:36], u[10:16])
	return string(buf[:])
}

// Binary returns u wrapped as a BSON SubtypeUUID (0x04) Binary value.
func (u UUID) Binary() Binary {
	b := make([]byte, 16)
	copy(b, u[:])
	return Binary{Subtype: SubtypeUUID, Data: b}
}

// MarshalBinary implements encoding.BinaryMarshaler (16-byte RFC 4122 UUID).
func (u UUID) MarshalBinary() ([]byte, error) {
	b := make([]byte, 16)
	copy(b, u[:])
	return b, nil
}

// UnmarshalBinary implements encoding.BinaryUnmarshaler.
func (u *UUID) UnmarshalBinary(b []byte) error {
	if len(b) != 16 {
		return ErrInvalidUUID
	}
	copy(u[:], b)
	return nil
}

// MarshalText implements encoding.TextMarshaler.
func (u UUID) MarshalText() ([]byte, error) {
	return []byte(u.String()), nil
}

// UnmarshalText implements encoding.TextUnmarshaler.
func (u *UUID) UnmarshalText(text []byte) error {
	parsed, err := ParseUUID(string(text))
	if err != nil {
		return err
	}
	*u = parsed
	return nil
}

// ToUUID extracts a 16-byte UUID if b has SubtypeUUID (0x04) and length 16.
func (b Binary) ToUUID() (UUID, error) {
	if b.Subtype != SubtypeUUID || len(b.Data) != 16 {
		return UUID{}, ErrInvalidUUID
	}
	var u UUID
	copy(u[:], b.Data)
	return u, nil
}

// DateTime represents a BSON UTC datetime (type 0x09) as signed milliseconds
// since the Unix epoch (1970-01-01T00:00:00Z). Negative values represent instants prior to 1970.
type DateTime int64

// NewDateTimeFromTime converts a Go time.Time into a BSON DateTime (truncating sub-millisecond
// nanoseconds toward the floor of the millisecond, matching time.Time.UnixMilli).
// Returns ErrIntegerOverflow if t is outside the ~±292 million year int64 millisecond range.
func NewDateTimeFromTime(t time.Time) (DateTime, error) {
	sec := t.Unix()
	const maxSec = math.MaxInt64 / 1000
	const minSec = math.MinInt64 / 1000
	if sec > maxSec || sec < minSec {
		return 0, ErrIntegerOverflow
	}
	ms := sec*1000 + int64(t.Nanosecond()/1_000_000)
	return DateTime(ms), nil
}

// Time converts DateTime to a UTC time.Time with exact millisecond fidelity.
func (dt DateTime) Time() time.Time {
	return time.UnixMilli(int64(dt)).UTC()
}

// Timestamp represents a BSON internal replication/oplog timestamp (type 0x11).
// On the wire, BSON encodes I (increment) in the first 4 little-endian bytes and
// T (Unix seconds) in the second 4 little-endian bytes.
type Timestamp struct {
	T uint32
	I uint32
}

// Compare compares ts and other chronologically by T then I, returning -1, 0, or +1.
func (ts Timestamp) Compare(other Timestamp) int {
	if ts.T != other.T {
		if ts.T < other.T {
			return -1
		}
		return 1
	}
	if ts.I != other.I {
		if ts.I < other.I {
			return -1
		}
		return 1
	}
	return 0
}

// Regex represents a BSON regular expression (type 0x0B).
// Neither Pattern nor Options may contain an embedded NUL (0x00) byte.
type Regex struct {
	Pattern string
	Options string
}

// Validate checks that neither Pattern nor Options contains an embedded NUL byte
// and that both are valid UTF-8.
func (r Regex) Validate() error {
	if strings.IndexByte(r.Pattern, 0) >= 0 || strings.IndexByte(r.Options, 0) >= 0 {
		return ErrEmbeddedNull
	}
	return nil
}

// CanonicalOptions returns r.Options with characters sorted in ascending byte order
// as mandated by the BSON 1.1 specification ("options must be stored in alphabetical order").
func (r Regex) CanonicalOptions() string {
	if len(r.Options) <= 1 {
		return r.Options
	}
	isSorted := true
	for i := 1; i < len(r.Options); i++ {
		if r.Options[i] < r.Options[i-1] {
			isSorted = false
			break
		}
	}
	if isSorted {
		return r.Options
	}
	b := []byte(r.Options)
	sort.Slice(b, func(i, j int) bool { return b[i] < b[j] })
	return string(b)
}

// JavaScript represents BSON JavaScript code without scope (type 0x0D).
type JavaScript string

// CodeWithScope represents deprecated BSON JavaScript code with a scope document (type 0x0F).
type CodeWithScope struct {
	Code  string
	Scope D
}

// Symbol represents a deprecated BSON symbol string (type 0x0E).
type Symbol string

// DBPointer represents a deprecated BSON DBPointer value (type 0x0C).
type DBPointer struct {
	DB      string
	Pointer ObjectID
}

// Undefined represents the deprecated BSON undefined value (type 0x06).
type Undefined struct{}

// Null represents an explicit BSON null value (type 0x0A).
type Null struct{}

// MinKey represents the BSON comparison minimum sentinel (type 0xFF).
type MinKey struct{}

// MaxKey represents the BSON comparison maximum sentinel (type 0x7F).
type MaxKey struct{}
