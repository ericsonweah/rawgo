package jwt

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"sort"
	"time"
	"unicode/utf8"
)

// Sentinel errors for RFC 8949 CBOR, RFC 9052/9053 COSE, and RFC 8392 CWT operations.
var (
	ErrInvalidCBOR              = errors.New("jwt/cbor: malformed or truncated CBOR input")
	ErrNonDeterministicCBOR     = errors.New("jwt/cbor: input violates RFC 8949 Section 4.2.1 core deterministic encoding")
	ErrIndefiniteLengthCBOR     = errors.New("jwt/cbor: indefinite-length CBOR items are disallowed")
	ErrDuplicateCBORMapKey      = errors.New("jwt/cbor: duplicate CBOR map key")
	ErrCBORDepthExceeded        = errors.New("jwt/cbor: CBOR nesting depth exceeds maximum limit")
	ErrInvalidCOSEMessage       = errors.New("jwt/cose: invalid COSE structure or headers")
	ErrCOSEDecryptionFailed     = errors.New("jwt/cose: COSE_Encrypt0 AEAD authentication or decryption failed")
	ErrInvalidCWT               = errors.New("jwt/cwt: invalid CWT token or claim map")
	ErrInvalidCWTConfirmation   = errors.New("jwt/cwt: CWT cnf proof-of-possession confirmation failed")
	ErrInvalidCTI               = errors.New("jwt/cwt: CWT cti (token ID) mismatch")
)

// DefaultMaxCBORDepth bounds nested CBOR arrays, maps, and semantic tags.
const DefaultMaxCBORDepth = 32

// Standard CBOR semantic tag numbers for COSE and CWT.
const (
	CBORTagEpochDateTime uint64 = 1  // RFC 8949 Section 3.4.2 epoch-based date/time
	COSETagEncrypt0      uint64 = 16 // RFC 9052 Section 5.2 COSE_Encrypt0
	COSETagSign1         uint64 = 18 // RFC 9052 Section 4.2 COSE_Sign1
	COSETagCWT           uint64 = 61 // RFC 8392 Section 6 CBOR Web Token
)

// CBORTag represents a major type 6 semantic tag wrapping a CBOR data item.
type CBORTag struct {
	Number  uint64
	Content any
}

// CBORMapEntry represents a key-value pair in an arbitrary-keyed CBOR map.
type CBORMapEntry struct {
	Key   any
	Value any
}

// CBORMap represents an arbitrary-keyed CBOR map (supporting mixed integer/string/byte-string keys).
type CBORMap []CBORMapEntry

// CBORSimple represents a major type 7 simple value (such as CBORUndefined = 23).
type CBORSimple uint8

// CBORUndefined represents the RFC 8949 Section 3.3 "undefined" simple value (23).
const CBORUndefined CBORSimple = 23

// =============================================================================
// 1. RFC 8949 Core Deterministic CBOR Codec
// =============================================================================

// MarshalDeterministicCBOR encodes v into RFC 8949 Section 4.2.1 Core Deterministic CBOR:
//   - Definite-length encoding only (no indefinite-length strings, arrays, or maps).
//   - Shortest-length unsigned/negative integer, length, and tag headers.
//   - Shortest lossless IEEE 754 floating-point encoding (binary16 / binary32 / binary64)
//     with canonical quiet NaN (0xf97e00) and preserved sign of zero (-0.0 vs +0.0).
//   - Bytewise lexicographic sorting of deterministic-CBOR-encoded map keys with strict
//     rejection of duplicate encoded keys.
func MarshalDeterministicCBOR(v any) ([]byte, error) {
	var buf bytes.Buffer
	if err := encodeDeterministicCBOR(&buf, v, 0); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func encodeDeterministicCBOR(buf *bytes.Buffer, v any, depth int) error {
	if depth > DefaultMaxCBORDepth {
		return ErrCBORDepthExceeded
	}
	if v == nil {
		buf.WriteByte(0xf6) // null
		return nil
	}

	switch val := v.(type) {
	case bool:
		if val {
			buf.WriteByte(0xf5)
		} else {
			buf.WriteByte(0xf4)
		}
		return nil

	case CBORSimple:
		if val == 20 || val == 21 || val == 22 || val == 23 {
			buf.WriteByte(0xe0 | byte(val))
			return nil
		}
		if val < 20 {
			buf.WriteByte(0xe0 | byte(val))
			return nil
		}
		if val >= 32 {
			buf.WriteByte(0xf8)
			buf.WriteByte(byte(val))
			return nil
		}
		return fmt.Errorf("%w: reserved CBOR simple value %d", ErrInvalidCBOR, val)

	case uint:
		writeCBORHeader(buf, 0, uint64(val))
		return nil
	case uint8:
		writeCBORHeader(buf, 0, uint64(val))
		return nil
	case uint16:
		writeCBORHeader(buf, 0, uint64(val))
		return nil
	case uint32:
		writeCBORHeader(buf, 0, uint64(val))
		return nil
	case uint64:
		writeCBORHeader(buf, 0, val)
		return nil

	case int:
		encodeSignedInt(buf, int64(val))
		return nil
	case int8:
		encodeSignedInt(buf, int64(val))
		return nil
	case int16:
		encodeSignedInt(buf, int64(val))
		return nil
	case int32:
		encodeSignedInt(buf, int64(val))
		return nil
	case int64:
		encodeSignedInt(buf, val)
		return nil

	case float32:
		encodeDeterministicFloat64(buf, float64(val))
		return nil
	case float64:
		encodeDeterministicFloat64(buf, val)
		return nil

	case []byte:
		writeCBORHeader(buf, 2, uint64(len(val)))
		buf.Write(val)
		return nil

	case string:
		if !utf8.ValidString(val) {
			return fmt.Errorf("%w: invalid UTF-8 in text string", ErrInvalidCBOR)
		}
		writeCBORHeader(buf, 3, uint64(len(val)))
		buf.WriteString(val)
		return nil

	case CBORTag:
		writeCBORHeader(buf, 6, val.Number)
		return encodeDeterministicCBOR(buf, val.Content, depth+1)
	case *CBORTag:
		if val == nil {
			buf.WriteByte(0xf6)
			return nil
		}
		writeCBORHeader(buf, 6, val.Number)
		return encodeDeterministicCBOR(buf, val.Content, depth+1)

	case *COSEKey:
		if val == nil {
			buf.WriteByte(0xf6)
			return nil
		}
		raw, err := val.MarshalCBOR()
		if err != nil {
			return err
		}
		buf.Write(raw)
		return nil
	case COSEKey:
		raw, err := val.MarshalCBOR()
		if err != nil {
			return err
		}
		buf.Write(raw)
		return nil

	case []any:
		writeCBORHeader(buf, 4, uint64(len(val)))
		for _, elem := range val {
			if err := encodeDeterministicCBOR(buf, elem, depth+1); err != nil {
				return err
			}
		}
		return nil

	case []string:
		writeCBORHeader(buf, 4, uint64(len(val)))
		for _, elem := range val {
			if err := encodeDeterministicCBOR(buf, elem, depth+1); err != nil {
				return err
			}
		}
		return nil

	case []int:
		writeCBORHeader(buf, 4, uint64(len(val)))
		for _, elem := range val {
			encodeSignedInt(buf, int64(elem))
		}
		return nil

	case []int64:
		writeCBORHeader(buf, 4, uint64(len(val)))
		for _, elem := range val {
			encodeSignedInt(buf, elem)
		}
		return nil

	case CBORMap:
		entries := make([]encodedKV, 0, len(val))
		for _, e := range val {
			kb, err := MarshalDeterministicCBOR(e.Key)
			if err != nil {
				return err
			}
			vb, err := encodeSubItem(e.Value, depth+1)
			if err != nil {
				return err
			}
			entries = append(entries, encodedKV{key: kb, val: vb})
		}
		return writeSortedMapEntries(buf, entries)

	case map[any]any:
		entries := make([]encodedKV, 0, len(val))
		for k, vItem := range val {
			kb, err := MarshalDeterministicCBOR(k)
			if err != nil {
				return err
			}
			vb, err := encodeSubItem(vItem, depth+1)
			if err != nil {
				return err
			}
			entries = append(entries, encodedKV{key: kb, val: vb})
		}
		return writeSortedMapEntries(buf, entries)

	case map[int]any:
		entries := make([]encodedKV, 0, len(val))
		for k, vItem := range val {
			var kb bytes.Buffer
			encodeSignedInt(&kb, int64(k))
			vb, err := encodeSubItem(vItem, depth+1)
			if err != nil {
				return err
			}
			entries = append(entries, encodedKV{key: kb.Bytes(), val: vb})
		}
		return writeSortedMapEntries(buf, entries)

	case map[int64]any:
		entries := make([]encodedKV, 0, len(val))
		for k, vItem := range val {
			var kb bytes.Buffer
			encodeSignedInt(&kb, k)
			vb, err := encodeSubItem(vItem, depth+1)
			if err != nil {
				return err
			}
			entries = append(entries, encodedKV{key: kb.Bytes(), val: vb})
		}
		return writeSortedMapEntries(buf, entries)

	case map[string]any:
		entries := make([]encodedKV, 0, len(val))
		for k, vItem := range val {
			if !utf8.ValidString(k) {
				return fmt.Errorf("%w: invalid UTF-8 in map key", ErrInvalidCBOR)
			}
			var kb bytes.Buffer
			writeCBORHeader(&kb, 3, uint64(len(k)))
			kb.WriteString(k)
			vb, err := encodeSubItem(vItem, depth+1)
			if err != nil {
				return err
			}
			entries = append(entries, encodedKV{key: kb.Bytes(), val: vb})
		}
		return writeSortedMapEntries(buf, entries)
	}

	// Fallback reflection for slices, arrays, maps, pointers, and custom integer types (e.g. COSEAlgorithm).
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer:
		if rv.IsNil() {
			buf.WriteByte(0xf6)
			return nil
		}
		return encodeDeterministicCBOR(buf, rv.Elem().Interface(), depth)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		encodeSignedInt(buf, rv.Int())
		return nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		writeCBORHeader(buf, 0, rv.Uint())
		return nil
	case reflect.Float32, reflect.Float64:
		encodeDeterministicFloat64(buf, rv.Float())
		return nil
	case reflect.Bool:
		if rv.Bool() {
			buf.WriteByte(0xf5)
		} else {
			buf.WriteByte(0xf4)
		}
		return nil
	case reflect.String:
		s := rv.String()
		if !utf8.ValidString(s) {
			return fmt.Errorf("%w: invalid UTF-8 in text string", ErrInvalidCBOR)
		}
		writeCBORHeader(buf, 3, uint64(len(s)))
		buf.WriteString(s)
		return nil
	case reflect.Slice, reflect.Array:
		if rv.Type().Elem().Kind() == reflect.Uint8 {
			b := make([]byte, rv.Len())
			reflect.Copy(reflect.ValueOf(b), rv)
			writeCBORHeader(buf, 2, uint64(len(b)))
			buf.Write(b)
			return nil
		}
		if rv.Kind() == reflect.Slice && rv.IsNil() {
			buf.WriteByte(0xf6)
			return nil
		}
		n := rv.Len()
		writeCBORHeader(buf, 4, uint64(n))
		for i := 0; i < n; i++ {
			if err := encodeDeterministicCBOR(buf, rv.Index(i).Interface(), depth+1); err != nil {
				return err
			}
		}
		return nil
	case reflect.Map:
		if rv.IsNil() {
			buf.WriteByte(0xf6)
			return nil
		}
		iter := rv.MapRange()
		entries := make([]encodedKV, 0, rv.Len())
		for iter.Next() {
			kb, err := encodeSubItem(iter.Key().Interface(), depth+1)
			if err != nil {
				return err
			}
			vb, err := encodeSubItem(iter.Value().Interface(), depth+1)
			if err != nil {
				return err
			}
			entries = append(entries, encodedKV{key: kb, val: vb})
		}
		return writeSortedMapEntries(buf, entries)
	default:
		return fmt.Errorf("%w: unsupported Go type %T", ErrInvalidCBOR, v)
	}
}

type encodedKV struct {
	key []byte
	val []byte
}

func encodeSubItem(v any, depth int) ([]byte, error) {
	var b bytes.Buffer
	if err := encodeDeterministicCBOR(&b, v, depth); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func writeSortedMapEntries(buf *bytes.Buffer, entries []encodedKV) error {
	sort.Slice(entries, func(i, j int) bool {
		return bytes.Compare(entries[i].key, entries[j].key) < 0
	})
	for i := 1; i < len(entries); i++ {
		if bytes.Equal(entries[i-1].key, entries[i].key) {
			return ErrDuplicateCBORMapKey
		}
	}
	writeCBORHeader(buf, 5, uint64(len(entries)))
	for _, e := range entries {
		buf.Write(e.key)
		buf.Write(e.val)
	}
	return nil
}

func encodeSignedInt(buf *bytes.Buffer, n int64) {
	if n >= 0 {
		writeCBORHeader(buf, 0, uint64(n))
		return
	}
	// Major type 1 encodes -1 - arg, so arg = uint64(-1 - n).
	arg := uint64(-1 - n)
	writeCBORHeader(buf, 1, arg)
}

func writeCBORHeader(buf *bytes.Buffer, major byte, arg uint64) {
	prefix := major << 5
	switch {
	case arg < 24:
		buf.WriteByte(prefix | byte(arg))
	case arg <= 0xff:
		buf.WriteByte(prefix | 24)
		buf.WriteByte(byte(arg))
	case arg <= 0xffff:
		var tmp [3]byte
		tmp[0] = prefix | 25
		binary.BigEndian.PutUint16(tmp[1:], uint16(arg))
		buf.Write(tmp[:])
	case arg <= 0xffffffff:
		var tmp [5]byte
		tmp[0] = prefix | 26
		binary.BigEndian.PutUint32(tmp[1:], uint32(arg))
		buf.Write(tmp[:])
	default:
		var tmp [9]byte
		tmp[0] = prefix | 27
		binary.BigEndian.PutUint64(tmp[1:], arg)
		buf.Write(tmp[:])
	}
}

// encodeDeterministicFloat64 implements RFC 8949 Section 4.2.1 shortest-form
// lossless IEEE 754 floating-point serialization (binary16 -> binary32 -> binary64).
func encodeDeterministicFloat64(buf *bytes.Buffer, f float64) {
	if math.IsNaN(f) {
		// RFC 8949 Section 4.2.1 canonical quiet NaN in IEEE 754 binary16.
		buf.Write([]byte{0xf9, 0x7e, 0x00})
		return
	}
	if h16, ok := tryFloat64ToFloat16(f); ok {
		var tmp [3]byte
		tmp[0] = 0xf9
		binary.BigEndian.PutUint16(tmp[1:], h16)
		buf.Write(tmp[:])
		return
	}
	bits64 := math.Float64bits(f)
	f32 := float32(f)
	if math.Float64bits(float64(f32)) == bits64 {
		var tmp [5]byte
		tmp[0] = 0xfa
		binary.BigEndian.PutUint32(tmp[1:], math.Float32bits(f32))
		buf.Write(tmp[:])
		return
	}
	var tmp [9]byte
	tmp[0] = 0xfb
	binary.BigEndian.PutUint64(tmp[1:], bits64)
	buf.Write(tmp[:])
}

func float16ToFloat64(h uint16) float64 {
	sign := uint64(h>>15) << 63
	exp := int((h >> 10) & 0x1f)
	mant := uint64(h & 0x3ff)
	switch exp {
	case 0:
		if mant == 0 {
			return math.Float64frombits(sign)
		}
		e := -14
		for (mant & 0x400) == 0 {
			mant <<= 1
			e--
		}
		mant &= 0x3ff
		f64Exp := uint64(e + 1023)
		return math.Float64frombits(sign | (f64Exp << 52) | (mant << 42))
	case 31:
		if mant == 0 {
			return math.Float64frombits(sign | (0x7ff << 52))
		}
		return math.NaN()
	default:
		f64Exp := uint64(exp - 15 + 1023)
		return math.Float64frombits(sign | (f64Exp << 52) | (mant << 42))
	}
}

func tryFloat64ToFloat16(f float64) (uint16, bool) {
	bits64 := math.Float64bits(f)
	sign16 := uint16((bits64 >> 63) << 15)
	absBits := bits64 &^ (uint64(1) << 63)
	if absBits == 0 {
		return sign16, true
	}
	if math.IsInf(f, 0) {
		return sign16 | 0x7c00, true
	}
	if math.IsNaN(f) {
		return 0x7e00, true
	}
	exp64 := int((bits64>>52)&0x7ff) - 1023
	mant64 := bits64 & ((uint64(1) << 52) - 1)

	var cand uint16
	if exp64 >= -14 && exp64 <= 15 {
		if mant64&((uint64(1)<<42)-1) != 0 {
			return 0, false
		}
		cand = sign16 | (uint16(exp64+15) << 10) | uint16(mant64>>42)
	} else if exp64 >= -24 && exp64 <= -15 {
		full := (uint64(1) << 52) | mant64
		shift := uint(-14 - exp64 + 42)
		if full&((uint64(1)<<shift)-1) != 0 {
			return 0, false
		}
		cand = sign16 | uint16(full>>shift)
	} else {
		return 0, false
	}

	if math.Float64bits(float16ToFloat64(cand)) != bits64 {
		return 0, false
	}
	return cand, true
}

// ValidateDeterministicCBOR verifies that data contains exactly one valid CBOR
// item satisfying RFC 8949 Section 4.2.1 Core Deterministic Encoding rules:
//   - No indefinite-length items (additional info 31).
//   - Shortest-length integer, byte/text length, array/map length, and tag headers.
//   - Shortest lossless IEEE 754 float representation and canonical quiet NaN (0xf97e00).
//   - Valid UTF-8 in text strings.
//   - Strict bytewise lexicographic ordering of encoded map keys with no duplicates.
func ValidateDeterministicCBOR(data []byte) error {
	if len(data) == 0 {
		return ErrInvalidCBOR
	}
	nextPos, err := validateCBORItem(data, 0, 0, true)
	if err != nil {
		return err
	}
	if nextPos != len(data) {
		return fmt.Errorf("%w: %d trailing bytes after top-level CBOR item", ErrInvalidCBOR, len(data)-nextPos)
	}
	return nil
}

func validateCBORItem(data []byte, pos, depth int, deterministic bool) (int, error) {
	if depth > DefaultMaxCBORDepth {
		return 0, ErrCBORDepthExceeded
	}
	if pos >= len(data) {
		return 0, ErrInvalidCBOR
	}
	ib := data[pos]
	major := ib >> 5
	ai := ib & 0x1f
	if ai == 31 {
		return 0, ErrIndefiniteLengthCBOR
	}

	if major == 7 {
		return validateMajor7(data, pos, ai, deterministic)
	}

	arg, nextPos, err := readCBORHeaderArg(data, pos, ai, deterministic)
	if err != nil {
		return 0, err
	}

	switch major {
	case 0, 1:
		return nextPos, nil
	case 2:
		if arg > uint64(len(data)-nextPos) {
			return 0, ErrInvalidCBOR
		}
		return nextPos + int(arg), nil
	case 3:
		if arg > uint64(len(data)-nextPos) {
			return 0, ErrInvalidCBOR
		}
		end := nextPos + int(arg)
		if !utf8.Valid(data[nextPos:end]) {
			return 0, fmt.Errorf("%w: invalid UTF-8 in CBOR text string", ErrInvalidCBOR)
		}
		return end, nil
	case 4:
		cur := nextPos
		if arg > uint64(len(data)-cur) {
			return 0, ErrInvalidCBOR
		}
		for i := uint64(0); i < arg; i++ {
			cur, err = validateCBORItem(data, cur, depth+1, deterministic)
			if err != nil {
				return 0, err
			}
		}
		return cur, nil
	case 5:
		cur := nextPos
		if arg > uint64(len(data)-cur)/2 {
			return 0, ErrInvalidCBOR
		}
		var prevKey []byte
		seenKeys := make([][]byte, 0, int(minUint64(arg, 64)))
		for i := uint64(0); i < arg; i++ {
			keyStart := cur
			keyEnd, err := validateCBORItem(data, cur, depth+1, deterministic)
			if err != nil {
				return 0, err
			}
			keyBytes := data[keyStart:keyEnd]
			if deterministic {
				if prevKey != nil {
					cmp := bytes.Compare(prevKey, keyBytes)
					if cmp == 0 {
						return 0, ErrDuplicateCBORMapKey
					}
					if cmp > 0 {
						return 0, fmt.Errorf("%w: CBOR map keys are not sorted in bytewise lexicographic order", ErrNonDeterministicCBOR)
					}
				}
				prevKey = keyBytes
			} else {
				for _, prev := range seenKeys {
					if bytes.Equal(prev, keyBytes) {
						return 0, ErrDuplicateCBORMapKey
					}
				}
				seenKeys = append(seenKeys, keyBytes)
			}
			cur, err = validateCBORItem(data, keyEnd, depth+1, deterministic)
			if err != nil {
				return 0, err
			}
		}
		return cur, nil
	case 6:
		return validateCBORItem(data, nextPos, depth+1, deterministic)
	default:
		return 0, ErrInvalidCBOR
	}
}

func validateMajor7(data []byte, pos int, ai byte, deterministic bool) (int, error) {
	switch {
	case ai < 24:
		return pos + 1, nil
	case ai == 24:
		if pos+2 > len(data) {
			return 0, ErrInvalidCBOR
		}
		sv := data[pos+1]
		if sv < 32 {
			return 0, fmt.Errorf("%w: invalid 1-byte simple value %d (< 32)", ErrInvalidCBOR, sv)
		}
		return pos + 2, nil
	case ai == 25: // float16
		if pos+3 > len(data) {
			return 0, ErrInvalidCBOR
		}
		h := binary.BigEndian.Uint16(data[pos+1 : pos+3])
		if deterministic && (h&0x7c00) == 0x7c00 && (h&0x03ff) != 0 && h != 0x7e00 {
			return 0, fmt.Errorf("%w: non-canonical NaN encoding 0x%04x", ErrNonDeterministicCBOR, h)
		}
		return pos + 3, nil
	case ai == 26: // float32
		if pos+5 > len(data) {
			return 0, ErrInvalidCBOR
		}
		if deterministic {
			bits32 := binary.BigEndian.Uint32(data[pos+1 : pos+5])
			f := float64(math.Float32frombits(bits32))
			var canon bytes.Buffer
			encodeDeterministicFloat64(&canon, f)
			if !bytes.Equal(canon.Bytes(), data[pos:pos+5]) {
				return 0, fmt.Errorf("%w: float32 can be represented more compactly or is non-canonical NaN", ErrNonDeterministicCBOR)
			}
		}
		return pos + 5, nil
	case ai == 27: // float64
		if pos+9 > len(data) {
			return 0, ErrInvalidCBOR
		}
		if deterministic {
			bits64 := binary.BigEndian.Uint64(data[pos+1 : pos+9])
			f := math.Float64frombits(bits64)
			var canon bytes.Buffer
			encodeDeterministicFloat64(&canon, f)
			if !bytes.Equal(canon.Bytes(), data[pos:pos+9]) {
				return 0, fmt.Errorf("%w: float64 can be represented more compactly or is non-canonical NaN", ErrNonDeterministicCBOR)
			}
		}
		return pos + 9, nil
	default:
		return 0, ErrInvalidCBOR
	}
}

func readCBORHeaderArg(data []byte, pos int, ai byte, deterministic bool) (uint64, int, error) {
	switch {
	case ai < 24:
		return uint64(ai), pos + 1, nil
	case ai == 24:
		if pos+2 > len(data) {
			return 0, 0, ErrInvalidCBOR
		}
		v := uint64(data[pos+1])
		if deterministic && v < 24 {
			return 0, 0, fmt.Errorf("%w: non-shortest 1-byte integer encoding for %d", ErrNonDeterministicCBOR, v)
		}
		return v, pos + 2, nil
	case ai == 25:
		if pos+3 > len(data) {
			return 0, 0, ErrInvalidCBOR
		}
		v := uint64(binary.BigEndian.Uint16(data[pos+1 : pos+3]))
		if deterministic && v <= 0xff {
			return 0, 0, fmt.Errorf("%w: non-shortest 2-byte integer encoding for %d", ErrNonDeterministicCBOR, v)
		}
		return v, pos + 3, nil
	case ai == 26:
		if pos+5 > len(data) {
			return 0, 0, ErrInvalidCBOR
		}
		v := uint64(binary.BigEndian.Uint32(data[pos+1 : pos+5]))
		if deterministic && v <= 0xffff {
			return 0, 0, fmt.Errorf("%w: non-shortest 4-byte integer encoding for %d", ErrNonDeterministicCBOR, v)
		}
		return v, pos + 5, nil
	case ai == 27:
		if pos+9 > len(data) {
			return 0, 0, ErrInvalidCBOR
		}
		v := binary.BigEndian.Uint64(data[pos+1 : pos+9])
		if deterministic && v <= 0xffffffff {
			return 0, 0, fmt.Errorf("%w: non-shortest 8-byte integer encoding for %d", ErrNonDeterministicCBOR, v)
		}
		return v, pos + 9, nil
	case ai == 31:
		return 0, 0, ErrIndefiniteLengthCBOR
	default:
		return 0, 0, ErrInvalidCBOR
	}
}

func minUint64(a, b uint64) uint64 {
	if a < b {
		return a
	}
	return b
}

// DecodeCBORValue decodes a single definite-length CBOR item from data into a
// canonical Go value:
//   - Major 0: int64 (if <= math.MaxInt64) or uint64
//   - Major 1: int64 (or error if < math.MinInt64)
//   - Major 2: []byte (copy)
//   - Major 3: string
//   - Major 4: []any
//   - Major 5: CBORMap (preserving decoded key/value pairs and rejecting duplicates)
//   - Major 6: CBORTag
//   - Major 7: bool, nil, CBORSimple, or float64
func DecodeCBORValue(data []byte) (any, error) {
	if len(data) == 0 {
		return nil, ErrInvalidCBOR
	}
	val, nextPos, err := decodeCBORAt(data, 0, 0)
	if err != nil {
		return nil, err
	}
	if nextPos != len(data) {
		return nil, fmt.Errorf("%w: %d trailing bytes after CBOR value", ErrInvalidCBOR, len(data)-nextPos)
	}
	return val, nil
}

// UnmarshalCBOR decodes definite-length CBOR bytes into dst (which must be a
// non-nil pointer such as *any, *CBORMap, *map[int]any, *map[int64]any,
// *map[string]any, *[]any, *[]byte, *string, *int64, *uint64, *bool, *float64,
// or *CBORTag). Indefinite-length CBOR items and duplicate map keys are rejected.
func UnmarshalCBOR(data []byte, dst any) error {
	if dst == nil {
		return fmt.Errorf("%w: UnmarshalCBOR destination is nil", ErrInvalidCBOR)
	}
	rv := reflect.ValueOf(dst)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return fmt.Errorf("%w: UnmarshalCBOR destination must be a non-nil pointer", ErrInvalidCBOR)
	}
	val, err := DecodeCBORValue(data)
	if err != nil {
		return err
	}
	return assignDecodedCBOR(rv.Elem(), val)
}

func decodeCBORAt(data []byte, pos, depth int) (any, int, error) {
	if depth > DefaultMaxCBORDepth {
		return nil, 0, ErrCBORDepthExceeded
	}
	if pos >= len(data) {
		return nil, 0, ErrInvalidCBOR
	}
	ib := data[pos]
	major := ib >> 5
	ai := ib & 0x1f
	if ai == 31 {
		return nil, 0, ErrIndefiniteLengthCBOR
	}

	if major == 7 {
		switch {
		case ai == 20:
			return false, pos + 1, nil
		case ai == 21:
			return true, pos + 1, nil
		case ai == 22:
			return nil, pos + 1, nil
		case ai == 23:
			return CBORUndefined, pos + 1, nil
		case ai < 20:
			return CBORSimple(ai), pos + 1, nil
		case ai == 24:
			if pos+2 > len(data) || data[pos+1] < 32 {
				return nil, 0, ErrInvalidCBOR
			}
			return CBORSimple(data[pos+1]), pos + 2, nil
		case ai == 25:
			if pos+3 > len(data) {
				return nil, 0, ErrInvalidCBOR
			}
			h := binary.BigEndian.Uint16(data[pos+1 : pos+3])
			return float16ToFloat64(h), pos + 3, nil
		case ai == 26:
			if pos+5 > len(data) {
				return nil, 0, ErrInvalidCBOR
			}
			bits32 := binary.BigEndian.Uint32(data[pos+1 : pos+5])
			return float64(math.Float32frombits(bits32)), pos + 5, nil
		case ai == 27:
			if pos+9 > len(data) {
				return nil, 0, ErrInvalidCBOR
			}
			bits64 := binary.BigEndian.Uint64(data[pos+1 : pos+9])
			return math.Float64frombits(bits64), pos + 9, nil
		default:
			return nil, 0, ErrInvalidCBOR
		}
	}

	arg, nextPos, err := readCBORHeaderArg(data, pos, ai, false)
	if err != nil {
		return nil, 0, err
	}

	switch major {
	case 0:
		if arg <= math.MaxInt64 {
			return int64(arg), nextPos, nil
		}
		return arg, nextPos, nil
	case 1:
		if arg > uint64(math.MaxInt64) {
			return nil, 0, fmt.Errorf("%w: CBOR negative integer overflows int64", ErrInvalidCBOR)
		}
		return -1 - int64(arg), nextPos, nil
	case 2:
		if arg > uint64(len(data)-nextPos) {
			return nil, 0, ErrInvalidCBOR
		}
		out := make([]byte, int(arg))
		copy(out, data[nextPos:nextPos+int(arg)])
		return out, nextPos + int(arg), nil
	case 3:
		if arg > uint64(len(data)-nextPos) {
			return nil, 0, ErrInvalidCBOR
		}
		raw := data[nextPos : nextPos+int(arg)]
		if !utf8.Valid(raw) {
			return nil, 0, fmt.Errorf("%w: invalid UTF-8 in CBOR text string", ErrInvalidCBOR)
		}
		return string(raw), nextPos + int(arg), nil
	case 4:
		if arg > uint64(len(data)-nextPos) {
			return nil, 0, ErrInvalidCBOR
		}
		arr := make([]any, int(arg))
		cur := nextPos
		for i := 0; i < int(arg); i++ {
			elem, next, err := decodeCBORAt(data, cur, depth+1)
			if err != nil {
				return nil, 0, err
			}
			arr[i] = elem
			cur = next
		}
		return arr, cur, nil
	case 5:
		if arg > uint64(len(data)-nextPos)/2 {
			return nil, 0, ErrInvalidCBOR
		}
		entries := make(CBORMap, 0, int(arg))
		seenCanonKeys := make([][]byte, 0, int(arg))
		cur := nextPos
		for i := 0; i < int(arg); i++ {
			kVal, kEnd, err := decodeCBORAt(data, cur, depth+1)
			if err != nil {
				return nil, 0, err
			}
			canonKey, err := MarshalDeterministicCBOR(kVal)
			if err != nil {
				return nil, 0, err
			}
			for _, prev := range seenCanonKeys {
				if bytes.Equal(prev, canonKey) {
					return nil, 0, ErrDuplicateCBORMapKey
				}
			}
			seenCanonKeys = append(seenCanonKeys, canonKey)
			vVal, vEnd, err := decodeCBORAt(data, kEnd, depth+1)
			if err != nil {
				return nil, 0, err
			}
			entries = append(entries, CBORMapEntry{Key: kVal, Value: vVal})
			cur = vEnd
		}
		return entries, cur, nil
	case 6:
		inner, endPos, err := decodeCBORAt(data, nextPos, depth+1)
		if err != nil {
			return nil, 0, err
		}
		return CBORTag{Number: arg, Content: inner}, endPos, nil
	default:
		return nil, 0, ErrInvalidCBOR
	}
}

func assignDecodedCBOR(target reflect.Value, val any) error {
	if val == nil {
		target.Set(reflect.Zero(target.Type()))
		return nil
	}
	if target.Kind() == reflect.Interface && target.NumMethod() == 0 {
		// Convert CBORMap to map[any]any when decoding into *any if keys are comparable,
		// except byte-slice keys which are converted to string only if not possible? Better:
		// convert CBORMap with string-only keys to map[string]any or comparable keys to map[any]any,
		// or keep CBORMap if non-comparable keys exist.
		target.Set(reflect.ValueOf(normalizeCBORAny(val)))
		return nil
	}

	switch target.Type() {
	case reflect.TypeOf(CBORMap(nil)):
		m, ok := val.(CBORMap)
		if !ok {
			return fmt.Errorf("%w: expected CBOR map, got %T", ErrInvalidCBOR, val)
		}
		target.Set(reflect.ValueOf(m))
		return nil
	case reflect.TypeOf(CBORTag{}):
		t, ok := val.(CBORTag)
		if !ok {
			return fmt.Errorf("%w: expected CBOR tag, got %T", ErrInvalidCBOR, val)
		}
		target.Set(reflect.ValueOf(t))
		return nil
	}

	switch target.Kind() {
	case reflect.Bool:
		b, ok := val.(bool)
		if !ok {
			return fmt.Errorf("%w: expected bool, got %T", ErrInvalidCBOR, val)
		}
		target.SetBool(b)
		return nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		i, ok := cborAsInt64(val)
		if !ok || target.OverflowInt(i) {
			return fmt.Errorf("%w: cannot assign %T to %s", ErrInvalidCBOR, val, target.Type())
		}
		target.SetInt(i)
		return nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		u, ok := cborAsUint64(val)
		if !ok || target.OverflowUint(u) {
			return fmt.Errorf("%w: cannot assign %T to %s", ErrInvalidCBOR, val, target.Type())
		}
		target.SetUint(u)
		return nil
	case reflect.Float32, reflect.Float64:
		f, ok := cborAsFloat64(val)
		if !ok {
			return fmt.Errorf("%w: cannot assign %T to %s", ErrInvalidCBOR, val, target.Type())
		}
		target.SetFloat(f)
		return nil
	case reflect.String:
		s, ok := val.(string)
		if !ok {
			return fmt.Errorf("%w: expected string, got %T", ErrInvalidCBOR, val)
		}
		target.SetString(s)
		return nil
	case reflect.Slice:
		if target.Type().Elem().Kind() == reflect.Uint8 {
			b, ok := val.([]byte)
			if !ok {
				return fmt.Errorf("%w: expected byte string, got %T", ErrInvalidCBOR, val)
			}
			cp := append([]byte(nil), b...)
			target.SetBytes(cp)
			return nil
		}
		arr, ok := val.([]any)
		if !ok {
			return fmt.Errorf("%w: expected CBOR array, got %T", ErrInvalidCBOR, val)
		}
		out := reflect.MakeSlice(target.Type(), len(arr), len(arr))
		for i, elem := range arr {
			if err := assignDecodedCBOR(out.Index(i), elem); err != nil {
				return err
			}
		}
		target.Set(out)
		return nil
	case reflect.Map:
		cm, ok := val.(CBORMap)
		if !ok {
			return fmt.Errorf("%w: expected CBOR map, got %T", ErrInvalidCBOR, val)
		}
		out := reflect.MakeMapWithSize(target.Type(), len(cm))
		for _, entry := range cm {
			kv := reflect.New(target.Type().Key()).Elem()
			if err := assignDecodedCBOR(kv, entry.Key); err != nil {
				return err
			}
			vv := reflect.New(target.Type().Elem()).Elem()
			if err := assignDecodedCBOR(vv, entry.Value); err != nil {
				return err
			}
			out.SetMapIndex(kv, vv)
		}
		target.Set(out)
		return nil
	default:
		return fmt.Errorf("%w: unsupported destination type %s", ErrInvalidCBOR, target.Type())
	}
}

func normalizeCBORAny(val any) any {
	switch v := val.(type) {
	case CBORMap:
		allComparable := true
		for _, e := range v {
			if e.Key != nil && !reflect.TypeOf(e.Key).Comparable() {
				allComparable = false
				break
			}
		}
		if !allComparable {
			out := make(CBORMap, len(v))
			for i, e := range v {
				out[i] = CBORMapEntry{Key: normalizeCBORAny(e.Key), Value: normalizeCBORAny(e.Value)}
			}
			return out
		}
		m := make(map[any]any, len(v))
		for _, e := range v {
			m[e.Key] = normalizeCBORAny(e.Value)
		}
		return m
	case []any:
		out := make([]any, len(v))
		for i, elem := range v {
			out[i] = normalizeCBORAny(elem)
		}
		return out
	case CBORTag:
		return CBORTag{Number: v.Number, Content: normalizeCBORAny(v.Content)}
	default:
		return val
	}
}

func cborAsInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case uint64:
		if n <= math.MaxInt64 {
			return int64(n), true
		}
		return 0, false
	default:
		return 0, false
	}
}

func cborAsUint64(v any) (uint64, bool) {
	switch n := v.(type) {
	case uint64:
		return n, true
	case int64:
		if n >= 0 {
			return uint64(n), true
		}
		return 0, false
	case int:
		if n >= 0 {
			return uint64(n), true
		}
		return 0, false
	default:
		return 0, false
	}
}

func cborAsFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint64:
		return float64(n), true
	default:
		return 0, false
	}
}

// =============================================================================
// 2. RFC 9052 / RFC 9053 COSE_Key, COSEKeyThumbprint (RFC 9679), COSE_Sign1 & COSE_Encrypt0
// =============================================================================

// COSEAlgorithm identifies an IANA COSE cryptographic algorithm (RFC 9053).
type COSEAlgorithm int

const (
	COSEAlgEdDSA   COSEAlgorithm = -8 // EdDSA over Ed25519 (RFC 9053 Section 2.2)
	COSEAlgES256   COSEAlgorithm = -7 // ECDSA w/ SHA-256 over P-256 (RFC 9053 Section 2.1)
	COSEAlgA256GCM COSEAlgorithm = 3  // AES-GCM mode w/ 256-bit key, 128-bit tag (RFC 9053 Section 4.1)
	COSEAlgHMAC256 COSEAlgorithm = 5  // HMAC w/ SHA-256, 256-bit tag (RFC 9053 Section 3.1)
)

// COSE Key Type ("kty") and Curve ("crv") constants (RFC 9052 Section 7 & RFC 9053 Section 7).
const (
	COSEKtyOKP       int64 = 1
	COSEKtyEC2       int64 = 2
	COSEKtySymmetric int64 = 4

	COSECrvP256    int64 = 1
	COSECrvEd25519 int64 = 6
)

// COSE Header Parameter Labels (RFC 9052 Section 3.1).
const (
	COSEHeaderAlg         int = 1
	COSEHeaderCrit        int = 2
	COSEHeaderContentType int = 3
	COSEHeaderKID         int = 4
	COSEHeaderIV          int = 5
)

// COSEKey represents a typed RFC 9052 / RFC 9053 COSE_Key supporting OKP (Ed25519),
// EC2 (NIST P-256), and Symmetric (HMAC 256/256 & A256GCM) keys.
type COSEKey struct {
	Kty    int64
	KID    []byte
	Alg    COSEAlgorithm
	KeyOps []int
	Crv    int64

	// Public coordinates (OKP/EC2)
	X []byte
	Y []byte

	// Private / secret material (unexported from casual String formatting)
	d         []byte
	k         []byte
	edPriv    ed25519.PrivateKey
	edPub     ed25519.PublicKey
	ecdsaPriv *ecdsa.PrivateKey
	ecdsaPub  *ecdsa.PublicKey
}

// String redacts private and symmetric key bytes.
func (ck *COSEKey) String() string {
	if ck == nil {
		return "jwt.COSEKey<nil>"
	}
	return fmt.Sprintf("jwt.COSEKey{Kty:%d, Alg:%d, Crv:%d, KID:%x, Secret:[REDACTED]}", ck.Kty, ck.Alg, ck.Crv, ck.KID)
}

// NewCOSEOKPKey constructs an OKP Ed25519 COSEKey (alg = -8, kty = 1, crv = 6).
func NewCOSEOKPKey(kid []byte, priv ed25519.PrivateKey, pub ed25519.PublicKey) (*COSEKey, error) {
	var dSeed []byte
	var privCopy ed25519.PrivateKey
	if len(priv) > 0 {
		if len(priv) != ed25519.PrivateKeySize {
			return nil, wrapError(ErrInvalidKey, "invalid Ed25519 private key length for COSE OKP key")
		}
		derivedPub := priv.Public().(ed25519.PublicKey)
		if len(pub) == 0 {
			pub = derivedPub
		} else if !derivedPub.Equal(pub) {
			return nil, wrapError(ErrInvalidKey, "Ed25519 public key does not match private key")
		}
		dSeed = append([]byte(nil), priv.Seed()...)
		privCopy = append(ed25519.PrivateKey(nil), priv...)
	}
	if len(pub) != ed25519.PublicKeySize {
		return nil, wrapError(ErrInvalidKey, "invalid Ed25519 public key length for COSE OKP key")
	}
	pubCopy := append([]byte(nil), pub...)
	return &COSEKey{
		Kty:    COSEKtyOKP,
		KID:    append([]byte(nil), kid...),
		Alg:    COSEAlgEdDSA,
		Crv:    COSECrvEd25519,
		X:      pubCopy,
		d:      dSeed,
		edPriv: privCopy,
		edPub:  ed25519.PublicKey(pubCopy),
	}, nil
}

// NewCOSEEC2P256Key constructs an EC2 P-256 COSEKey (alg = -7, kty = 2, crv = 1).
func NewCOSEEC2P256Key(kid []byte, priv *ecdsa.PrivateKey, pub *ecdsa.PublicKey) (*COSEKey, error) {
	if priv != nil && pub == nil {
		pub = &priv.PublicKey
	}
	if priv != nil && priv.Curve != elliptic.P256() {
		return nil, wrapError(ErrInvalidKey, "COSE EC2 key requires P-256 curve")
	}
	if err := validateECDSAPublicKey(pub, elliptic.P256()); err != nil {
		return nil, err
	}
	xBytes := make([]byte, 32)
	yBytes := make([]byte, 32)
	pub.X.FillBytes(xBytes)
	pub.Y.FillBytes(yBytes)
	var dBytes []byte
	if priv != nil {
		dBytes = make([]byte, 32)
		priv.D.FillBytes(dBytes)
	}
	return &COSEKey{
		Kty:       COSEKtyEC2,
		KID:       append([]byte(nil), kid...),
		Alg:       COSEAlgES256,
		Crv:       COSECrvP256,
		X:         xBytes,
		Y:         yBytes,
		d:         dBytes,
		ecdsaPriv: priv,
		ecdsaPub:  pub,
	}, nil
}

// NewCOSESymmetricKey constructs a 256-bit Symmetric COSEKey (kty = 4) for
// COSEAlgHMAC256 (alg = 5) or COSEAlgA256GCM (alg = 3).
func NewCOSESymmetricKey(kid []byte, alg COSEAlgorithm, secret []byte) (*COSEKey, error) {
	if alg != COSEAlgHMAC256 && alg != COSEAlgA256GCM {
		return nil, wrapError(ErrUnsupportedAlgorithm, fmt.Sprintf("unsupported COSE symmetric algorithm %d", alg))
	}
	if alg == COSEAlgA256GCM && len(secret) != 32 {
		return nil, wrapError(ErrWeakKey, fmt.Sprintf("A256GCM requires an exact 32-byte key (got %d)", len(secret)))
	}
	if alg == COSEAlgHMAC256 && len(secret) < 32 {
		return nil, wrapError(ErrWeakKey, fmt.Sprintf("HMAC 256/256 requires at least 32 secret bytes (got %d)", len(secret)))
	}
	secCopy := append([]byte(nil), secret...)
	return &COSEKey{
		Kty: COSEKtySymmetric,
		KID: append([]byte(nil), kid...),
		Alg: alg,
		k:   secCopy,
	}, nil
}

// GenerateCOSEKey generates a fresh cryptographic COSEKey for COSEAlgEdDSA,
// COSEAlgES256, COSEAlgHMAC256, or COSEAlgA256GCM.
func GenerateCOSEKey(kid []byte, alg COSEAlgorithm) (*COSEKey, error) {
	switch alg {
	case COSEAlgEdDSA:
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		return NewCOSEOKPKey(kid, priv, pub)
	case COSEAlgES256:
		priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		return NewCOSEEC2P256Key(kid, priv, &priv.PublicKey)
	case COSEAlgHMAC256, COSEAlgA256GCM:
		sec := make([]byte, 32)
		if _, err := rand.Read(sec); err != nil {
			return nil, err
		}
		return NewCOSESymmetricKey(kid, alg, sec)
	default:
		return nil, wrapError(ErrUnsupportedAlgorithm, fmt.Sprintf("unsupported COSE algorithm %d", alg))
	}
}

// Public returns a verification-only public COSEKey with private material removed.
func (ck *COSEKey) Public() (*COSEKey, error) {
	if ck == nil {
		return nil, wrapError(ErrInvalidKey, "COSEKey is nil")
	}
	switch ck.Kty {
	case COSEKtyOKP:
		return NewCOSEOKPKey(ck.KID, nil, ck.edPub)
	case COSEKtyEC2:
		return NewCOSEEC2P256Key(ck.KID, nil, ck.ecdsaPub)
	default:
		return nil, wrapError(ErrInvalidKey, "symmetric COSEKey has no public key representation")
	}
}

// MarshalCBOR encodes ck as a deterministic RFC 8949 / RFC 9052 COSE_Key CBOR map.
func (ck *COSEKey) MarshalCBOR() ([]byte, error) {
	if ck == nil {
		return nil, wrapError(ErrInvalidKey, "COSEKey is nil")
	}
	m := make(map[int64]any, 7)
	m[1] = ck.Kty
	if len(ck.KID) > 0 {
		m[2] = ck.KID
	}
	if ck.Alg != 0 {
		m[3] = int64(ck.Alg)
	}
	if len(ck.KeyOps) > 0 {
		m[4] = ck.KeyOps
	}
	switch ck.Kty {
	case COSEKtyOKP:
		m[-1] = ck.Crv
		m[-2] = ck.X
		if len(ck.d) > 0 {
			m[-4] = ck.d
		}
	case COSEKtyEC2:
		m[-1] = ck.Crv
		m[-2] = ck.X
		m[-3] = ck.Y
		if len(ck.d) > 0 {
			m[-4] = ck.d
		}
	case COSEKtySymmetric:
		m[-1] = ck.k
	default:
		return nil, wrapError(ErrInvalidKey, fmt.Sprintf("unsupported COSE kty %d", ck.Kty))
	}
	return MarshalDeterministicCBOR(m)
}

// UnmarshalCOSEKey parses a CBOR-encoded COSE_Key map into a validated *COSEKey.
func UnmarshalCOSEKey(data []byte) (*COSEKey, error) {
	var rawMap map[int64]any
	if err := UnmarshalCBOR(data, &rawMap); err != nil {
		return nil, wrapError(ErrInvalidKey, err.Error())
	}
	return parseCOSEKeyFromIntMap(rawMap)
}

func parseCOSEKeyFromIntMap(rawMap map[int64]any) (*COSEKey, error) {
	kty, ok := cborAsInt64(rawMap[1])
	if !ok {
		return nil, wrapError(ErrInvalidKey, "missing integer kty (1) in COSE_Key")
	}
	var kid []byte
	if rawKID, hasKID := rawMap[2]; hasKID {
		b, ok := rawKID.([]byte)
		if !ok {
			return nil, wrapError(ErrInvalidKey, "COSE_Key kid (2) must be bstr")
		}
		kid = b
	}
	var alg COSEAlgorithm
	if rawAlg, hasAlg := rawMap[3]; hasAlg {
		a, ok := cborAsInt64(rawAlg)
		if !ok {
			return nil, wrapError(ErrInvalidKey, "COSE_Key alg (3) must be int")
		}
		alg = COSEAlgorithm(a)
	}

	switch kty {
	case COSEKtyOKP:
		crv, ok := cborAsInt64(rawMap[-1])
		if !ok || crv != COSECrvEd25519 {
			return nil, wrapError(ErrInvalidKey, "COSE OKP key requires crv=6 (Ed25519)")
		}
		x, _ := rawMap[-2].([]byte)
		var priv ed25519.PrivateKey
		if dRaw, hasD := rawMap[-4]; hasD {
			d, ok := dRaw.([]byte)
			if !ok || len(d) != ed25519.SeedSize {
				return nil, wrapError(ErrInvalidKey, "invalid Ed25519 private seed d (-4) in COSE_Key")
			}
			priv = ed25519.NewKeyFromSeed(d)
		}
		ck, err := NewCOSEOKPKey(kid, priv, ed25519.PublicKey(x))
		if err != nil {
			return nil, err
		}
		if alg != 0 && alg != COSEAlgEdDSA {
			return nil, wrapError(ErrAlgorithmMismatch, "COSE OKP Ed25519 key requires alg=-8")
		}
		return ck, nil

	case COSEKtyEC2:
		crv, ok := cborAsInt64(rawMap[-1])
		if !ok || crv != COSECrvP256 {
			return nil, wrapError(ErrInvalidKey, "COSE EC2 key requires crv=1 (P-256)")
		}
		x, okX := rawMap[-2].([]byte)
		y, okY := rawMap[-3].([]byte)
		if !okX || !okY || len(x) != 32 || len(y) != 32 {
			return nil, wrapError(ErrInvalidKey, "COSE EC2 P-256 requires 32-byte x (-2) and y (-3)")
		}
		pub := &ecdsa.PublicKey{
			Curve: elliptic.P256(),
			X:     new(big.Int).SetBytes(x),
			Y:     new(big.Int).SetBytes(y),
		}
		var priv *ecdsa.PrivateKey
		if dRaw, hasD := rawMap[-4]; hasD {
			dBytes, ok := dRaw.([]byte)
			if !ok || len(dBytes) != 32 {
				return nil, wrapError(ErrInvalidKey, "COSE EC2 P-256 private scalar d (-4) must be 32 bytes")
			}
			dInt := new(big.Int).SetBytes(dBytes)
			if dInt.Sign() <= 0 || dInt.Cmp(elliptic.P256().Params().N) >= 0 {
				return nil, wrapError(ErrInvalidKey, "COSE EC2 P-256 private scalar out of range")
			}
			px, py := elliptic.P256().ScalarBaseMult(dBytes)
			if px.Cmp(pub.X) != 0 || py.Cmp(pub.Y) != 0 {
				return nil, wrapError(ErrInvalidKey, "COSE EC2 P-256 public point does not match private scalar")
			}
			priv = &ecdsa.PrivateKey{PublicKey: *pub, D: dInt}
		}
		if alg != 0 && alg != COSEAlgES256 {
			return nil, wrapError(ErrAlgorithmMismatch, "COSE EC2 P-256 key requires alg=-7")
		}
		return NewCOSEEC2P256Key(kid, priv, pub)

	case COSEKtySymmetric:
		kBytes, ok := rawMap[-1].([]byte)
		if !ok || len(kBytes) == 0 {
			return nil, wrapError(ErrInvalidKey, "COSE Symmetric key requires k (-1) bstr")
		}
		if alg == 0 {
			alg = COSEAlgHMAC256
		}
		return NewCOSESymmetricKey(kid, alg, kBytes)

	default:
		return nil, wrapError(ErrInvalidKey, fmt.Sprintf("unsupported COSE_Key kty %d", kty))
	}
}

// COSEKeyThumbprint computes the RFC 9679 SHA-256 thumbprint over the canonical
// deterministic CBOR encoding of the required identity parameters of key:
//   - OKP (kty=1): {1: 1, -1: crv, -2: x}
//   - EC2 (kty=2): {1: 2, -1: crv, -2: x, -3: y}
//   - Symmetric (kty=4): {1: 4, -1: k}
func COSEKeyThumbprint(key *COSEKey) ([]byte, error) {
	if key == nil {
		return nil, wrapError(ErrInvalidKey, "COSEKey is nil")
	}
	var canonical map[int64]any
	switch key.Kty {
	case COSEKtyOKP:
		if key.Crv == 0 || len(key.X) == 0 {
			return nil, wrapError(ErrInvalidKey, "incomplete OKP COSEKey for RFC 9679 thumbprint")
		}
		canonical = map[int64]any{
			1:  COSEKtyOKP,
			-1: key.Crv,
			-2: key.X,
		}
	case COSEKtyEC2:
		if key.Crv == 0 || len(key.X) == 0 || len(key.Y) == 0 {
			return nil, wrapError(ErrInvalidKey, "incomplete EC2 COSEKey for RFC 9679 thumbprint")
		}
		canonical = map[int64]any{
			1:  COSEKtyEC2,
			-1: key.Crv,
			-2: key.X,
			-3: key.Y,
		}
	case COSEKtySymmetric:
		if len(key.k) == 0 {
			return nil, wrapError(ErrInvalidKey, "incomplete Symmetric COSEKey for thumbprint")
		}
		canonical = map[int64]any{
			1:  COSEKtySymmetric,
			-1: key.k,
		}
	default:
		return nil, wrapError(ErrInvalidKey, fmt.Sprintf("unsupported COSE kty %d for thumbprint", key.Kty))
	}
	encoded, err := MarshalDeterministicCBOR(canonical)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(encoded)
	return sum[:], nil
}

// Thumbprint returns the 32-byte RFC 9679 SHA-256 thumbprint of ck.
func (ck *COSEKey) Thumbprint() ([]byte, error) {
	return COSEKeyThumbprint(ck)
}

// COSESign1Options configures optional header parameters and CBOR tagging for SignCOSESign1.
type COSESign1Options struct {
	ContentType any
	Protected   map[int]any
	Unprotected map[int]any
	Untagged    bool
}

// COSESign1Message represents a verified RFC 9052 COSE_Sign1 structure.
type COSESign1Message struct {
	Protected    map[int]any
	RawProtected []byte
	Unprotected  map[int]any
	Payload      []byte
	Signature    []byte
	Alg          COSEAlgorithm
	KID          []byte
}

func buildSigStructure(bodyProtected, externalAAD, payload []byte) ([]byte, error) {
	if bodyProtected == nil {
		bodyProtected = []byte{}
	}
	if externalAAD == nil {
		externalAAD = []byte{}
	}
	if payload == nil {
		payload = []byte{}
	}
	return MarshalDeterministicCBOR([]any{
		"Signature1",
		bodyProtected,
		externalAAD,
		payload,
	})
}

// SignCOSESign1 signs payload over the canonical RFC 9052 Section 4.4
// Sig_structure = ["Signature1", body_protected, external_aad, payload]
// supporting EdDSA (alg = -8), ES256 (alg = -7, IEEE P1363 64-byte r||s),
// and HMAC 256/256 (alg = 5). By default, the output is wrapped in CBOR tag 18.
func SignCOSESign1(payload []byte, key *COSEKey, externalAAD []byte, opts ...COSESign1Options) ([]byte, error) {
	if key == nil {
		return nil, wrapError(ErrInvalidKey, "COSE signing key is nil")
	}
	if payload == nil {
		return nil, fmt.Errorf("%w: detached nil payload is unsupported", ErrInvalidCOSEMessage)
	}
	var opt COSESign1Options
	if len(opts) > 0 {
		opt = opts[0]
	}

	switch key.Alg {
	case COSEAlgEdDSA, COSEAlgES256, COSEAlgHMAC256:
	default:
		return nil, wrapError(ErrUnsupportedAlgorithm, fmt.Sprintf("COSE_Sign1 does not support alg %d", key.Alg))
	}

	prot := make(map[int]any, 3+len(opt.Protected))
	for k, v := range opt.Protected {
		prot[k] = v
	}
	prot[COSEHeaderAlg] = int64(key.Alg)
	if opt.ContentType != nil {
		prot[COSEHeaderContentType] = opt.ContentType
	}
	if len(key.KID) > 0 {
		if _, exists := prot[COSEHeaderKID]; !exists {
			prot[COSEHeaderKID] = key.KID
		}
	}

	protBytes, err := MarshalDeterministicCBOR(prot)
	if err != nil {
		return nil, err
	}

	unprot := make(map[int]any, len(opt.Unprotected))
	for k, v := range opt.Unprotected {
		if k == COSEHeaderAlg {
			return nil, fmt.Errorf("%w: alg must reside in protected header", ErrInvalidCOSEMessage)
		}
		unprot[k] = v
	}

	sigStruct, err := buildSigStructure(protBytes, externalAAD, payload)
	if err != nil {
		return nil, err
	}

	sig, err := signCOSESigStructure(key, sigStruct)
	if err != nil {
		return nil, err
	}

	arr := []any{protBytes, unprot, payload, sig}
	if opt.Untagged {
		return MarshalDeterministicCBOR(arr)
	}
	return MarshalDeterministicCBOR(CBORTag{Number: COSETagSign1, Content: arr})
}

func signCOSESigStructure(key *COSEKey, toBeSigned []byte) ([]byte, error) {
	switch key.Alg {
	case COSEAlgEdDSA:
		if len(key.edPriv) != ed25519.PrivateKeySize {
			return nil, wrapError(ErrInvalidKey, "COSE EdDSA signing requires private key")
		}
		return ed25519.Sign(key.edPriv, toBeSigned), nil

	case COSEAlgES256:
		if key.ecdsaPriv == nil {
			return nil, wrapError(ErrInvalidKey, "COSE ES256 signing requires P-256 private key")
		}
		digest := sha256.Sum256(toBeSigned)
		r, s, err := ecdsa.Sign(rand.Reader, key.ecdsaPriv, digest[:])
		if err != nil {
			return nil, err
		}
		out := make([]byte, 64)
		r.FillBytes(out[:32])
		s.FillBytes(out[32:])
		return out, nil

	case COSEAlgHMAC256:
		if len(key.k) < 32 {
			return nil, wrapError(ErrWeakKey, "COSE HMAC 256/256 requires >= 32-byte key")
		}
		mac := hmac.New(sha256.New, key.k)
		_, _ = mac.Write(toBeSigned)
		return mac.Sum(nil), nil

	default:
		return nil, wrapError(ErrUnsupportedAlgorithm, fmt.Sprintf("unsupported COSE signature alg %d", key.Alg))
	}
}

// VerifyCOSESign1 parses and cryptographically verifies a CBOR-encoded COSE_Sign1
// message (either CBOR-tagged with tag 18 or untagged 4-element array) against key
// and externalAAD.
func VerifyCOSESign1(coseBytes []byte, key *COSEKey, externalAAD []byte) (*COSESign1Message, error) {
	if key == nil {
		return nil, wrapError(ErrInvalidKey, "COSE verification key is nil")
	}
	decoded, err := DecodeCBORValue(coseBytes)
	if err != nil {
		return nil, err
	}
	if tag, isTag := decoded.(CBORTag); isTag {
		if tag.Number != COSETagSign1 {
			return nil, fmt.Errorf("%w: unexpected CBOR tag %d (want 18)", ErrInvalidCOSEMessage, tag.Number)
		}
		decoded = tag.Content
	}
	arr, ok := decoded.([]any)
	if !ok || len(arr) != 4 {
		return nil, fmt.Errorf("%w: COSE_Sign1 must be a 4-element CBOR array", ErrInvalidCOSEMessage)
	}

	rawProt, ok1 := arr[0].([]byte)
	unprotCM, ok2 := arr[1].(CBORMap)
	payload, ok3 := arr[2].([]byte)
	sig, ok4 := arr[3].([]byte)
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return nil, fmt.Errorf("%w: invalid element types in COSE_Sign1 array", ErrInvalidCOSEMessage)
	}
	if len(rawProt) == 0 {
		return nil, fmt.Errorf("%w: empty protected header; alg is required", ErrInvalidCOSEMessage)
	}
	if err := ValidateDeterministicCBOR(rawProt); err != nil {
		return nil, fmt.Errorf("%w: non-deterministic protected header: %v", ErrInvalidCOSEMessage, err)
	}

	var prot map[int]any
	if err := UnmarshalCBOR(rawProt, &prot); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidCOSEMessage, err)
	}
	algInt, hasAlg := cborAsInt64(prot[COSEHeaderAlg])
	if !hasAlg {
		return nil, fmt.Errorf("%w: missing alg (1) in protected header", ErrInvalidCOSEMessage)
	}
	alg := COSEAlgorithm(algInt)
	if alg != key.Alg {
		return nil, wrapError(ErrAlgorithmMismatch, fmt.Sprintf("COSE header alg %d != key alg %d", alg, key.Alg))
	}

	unprot, err := cborMapToIntMap(unprotCM)
	if err != nil {
		return nil, err
	}
	if _, hasUnprotAlg := unprot[COSEHeaderAlg]; hasUnprotAlg {
		return nil, fmt.Errorf("%w: alg must not appear in unprotected header", ErrInvalidCOSEMessage)
	}

	var msgKID []byte
	if kBytes, ok := prot[COSEHeaderKID].([]byte); ok {
		msgKID = kBytes
	} else if kBytes, ok := unprot[COSEHeaderKID].([]byte); ok {
		msgKID = kBytes
	}
	if len(msgKID) > 0 && len(key.KID) > 0 && !bytes.Equal(msgKID, key.KID) {
		return nil, ErrKeyNotFound
	}

	sigStruct, err := buildSigStructure(rawProt, externalAAD, payload)
	if err != nil {
		return nil, err
	}
	if err := verifyCOSESigStructure(alg, key, sigStruct, sig); err != nil {
		return nil, err
	}

	return &COSESign1Message{
		Protected:    prot,
		RawProtected: append([]byte(nil), rawProt...),
		Unprotected:  unprot,
		Payload:      append([]byte(nil), payload...),
		Signature:    append([]byte(nil), sig...),
		Alg:          alg,
		KID:          append([]byte(nil), msgKID...),
	}, nil
}

func verifyCOSESigStructure(alg COSEAlgorithm, key *COSEKey, toBeSigned, sig []byte) error {
	switch alg {
	case COSEAlgEdDSA:
		if key.Kty != COSEKtyOKP || len(key.edPub) != ed25519.PublicKeySize {
			return wrapError(ErrInvalidKey, "invalid OKP Ed25519 key for verification")
		}
		if len(sig) != ed25519.SignatureSize || !ed25519.Verify(key.edPub, toBeSigned, sig) {
			return ErrInvalidSignature
		}
		return nil

	case COSEAlgES256:
		if key.Kty != COSEKtyEC2 || key.ecdsaPub == nil {
			return wrapError(ErrInvalidKey, "invalid EC2 P-256 key for verification")
		}
		if len(sig) != 64 {
			return ErrInvalidSignature
		}
		r := new(big.Int).SetBytes(sig[:32])
		s := new(big.Int).SetBytes(sig[32:])
		n := elliptic.P256().Params().N
		if r.Sign() <= 0 || s.Sign() <= 0 || r.Cmp(n) >= 0 || s.Cmp(n) >= 0 {
			return ErrInvalidSignature
		}
		digest := sha256.Sum256(toBeSigned)
		if !ecdsa.Verify(key.ecdsaPub, digest[:], r, s) {
			return ErrInvalidSignature
		}
		return nil

	case COSEAlgHMAC256:
		if key.Kty != COSEKtySymmetric || len(key.k) < 32 {
			return wrapError(ErrWeakKey, "COSE HMAC 256/256 requires >= 32-byte symmetric key")
		}
		if len(sig) != 32 {
			return ErrInvalidSignature
		}
		mac := hmac.New(sha256.New, key.k)
		_, _ = mac.Write(toBeSigned)
		expected := mac.Sum(nil)
		if subtle.ConstantTimeCompare(sig, expected) != 1 {
			return ErrInvalidSignature
		}
		return nil

	default:
		return wrapError(ErrUnsupportedAlgorithm, fmt.Sprintf("unsupported COSE verify alg %d", alg))
	}
}

func cborMapToIntMap(cm CBORMap) (map[int]any, error) {
	out := make(map[int]any, len(cm))
	for _, e := range cm {
		ik, ok := cborAsInt64(e.Key)
		if !ok {
			return nil, fmt.Errorf("%w: COSE header label must be integer, got %T", ErrInvalidCOSEMessage, e.Key)
		}
		out[int(ik)] = normalizeCBORAny(e.Value)
	}
	return out, nil
}

// COSEEncrypt0Options configures optional header parameters or custom 12-byte IV for EncryptCOSEEncrypt0.
type COSEEncrypt0Options struct {
	IV          []byte // Optional 12-byte nonce; generated via crypto/rand if empty
	ContentType any
	Untagged    bool
}

// COSEEncrypt0Message holds a decrypted COSE_Encrypt0 envelope and its headers.
type COSEEncrypt0Message struct {
	Protected   map[int]any
	Unprotected map[int]any
	Plaintext   []byte
	IV          []byte
	KID         []byte
}

func buildEncStructure(bodyProtected, externalAAD []byte) ([]byte, error) {
	if bodyProtected == nil {
		bodyProtected = []byte{}
	}
	if externalAAD == nil {
		externalAAD = []byte{}
	}
	return MarshalDeterministicCBOR([]any{
		"Encrypt0",
		bodyProtected,
		externalAAD,
	})
}

// EncryptCOSEEncrypt0 encrypts plaintext using A256GCM (alg = 3) over the canonical
// RFC 9052 Section 5.3 Enc_structure = ["Encrypt0", protected, external_aad].
func EncryptCOSEEncrypt0(plaintext []byte, key *COSEKey, externalAAD []byte, opts ...COSEEncrypt0Options) ([]byte, error) {
	if key == nil || key.Kty != COSEKtySymmetric || key.Alg != COSEAlgA256GCM || len(key.k) != 32 {
		return nil, wrapError(ErrInvalidKey, "COSE_Encrypt0 requires a 32-byte Symmetric A256GCM (alg=3) COSEKey")
	}
	var opt COSEEncrypt0Options
	if len(opts) > 0 {
		opt = opts[0]
	}

	iv := opt.IV
	if len(iv) == 0 {
		iv = make([]byte, 12)
		if _, err := rand.Read(iv); err != nil {
			return nil, err
		}
	} else if len(iv) != 12 {
		return nil, fmt.Errorf("%w: A256GCM requires a 12-byte IV (got %d)", ErrInvalidCOSEMessage, len(iv))
	} else {
		iv = append([]byte(nil), iv...)
	}

	prot := map[int]any{
		COSEHeaderAlg: int64(COSEAlgA256GCM),
	}
	if opt.ContentType != nil {
		prot[COSEHeaderContentType] = opt.ContentType
	}
	protBytes, err := MarshalDeterministicCBOR(prot)
	if err != nil {
		return nil, err
	}

	unprot := map[int]any{
		COSEHeaderIV: iv,
	}
	if len(key.KID) > 0 {
		unprot[COSEHeaderKID] = key.KID
	}

	encStruct, err := buildEncStructure(protBytes, externalAAD)
	if err != nil {
		return nil, err
	}

	block, err := aes.NewCipher(key.k)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	ciphertext := gcm.Seal(nil, iv, plaintext, encStruct)

	arr := []any{protBytes, unprot, ciphertext}
	if opt.Untagged {
		return MarshalDeterministicCBOR(arr)
	}
	return MarshalDeterministicCBOR(CBORTag{Number: COSETagEncrypt0, Content: arr})
}

// DecryptCOSEEncrypt0 authenticates and decrypts a CBOR-encoded COSE_Encrypt0
// message (tagged with tag 16 or untagged) over Enc_structure = ["Encrypt0", protected, external_aad].
func DecryptCOSEEncrypt0(coseBytes []byte, key *COSEKey, externalAAD []byte) ([]byte, error) {
	msg, err := DecryptCOSEEncrypt0Message(coseBytes, key, externalAAD)
	if err != nil {
		return nil, err
	}
	return msg.Plaintext, nil
}

// DecryptCOSEEncrypt0Message authenticates and decrypts a COSE_Encrypt0 message
// and returns both the decrypted plaintext and header metadata.
func DecryptCOSEEncrypt0Message(coseBytes []byte, key *COSEKey, externalAAD []byte) (*COSEEncrypt0Message, error) {
	if key == nil || key.Kty != COSEKtySymmetric || key.Alg != COSEAlgA256GCM || len(key.k) != 32 {
		return nil, wrapError(ErrInvalidKey, "COSE_Encrypt0 requires a 32-byte Symmetric A256GCM (alg=3) COSEKey")
	}

	decoded, err := DecodeCBORValue(coseBytes)
	if err != nil {
		return nil, err
	}
	if tag, isTag := decoded.(CBORTag); isTag {
		if tag.Number != COSETagEncrypt0 {
			return nil, fmt.Errorf("%w: unexpected CBOR tag %d (want 16)", ErrInvalidCOSEMessage, tag.Number)
		}
		decoded = tag.Content
	}
	arr, ok := decoded.([]any)
	if !ok || len(arr) != 3 {
		return nil, fmt.Errorf("%w: COSE_Encrypt0 must be a 3-element CBOR array", ErrInvalidCOSEMessage)
	}

	rawProt, ok1 := arr[0].([]byte)
	unprotCM, ok2 := arr[1].(CBORMap)
	ciphertext, ok3 := arr[2].([]byte)
	if !ok1 || !ok2 || !ok3 || len(rawProt) == 0 {
		return nil, fmt.Errorf("%w: invalid element types in COSE_Encrypt0 array", ErrInvalidCOSEMessage)
	}
	if err := ValidateDeterministicCBOR(rawProt); err != nil {
		return nil, fmt.Errorf("%w: non-deterministic protected header: %v", ErrInvalidCOSEMessage, err)
	}

	var prot map[int]any
	if err := UnmarshalCBOR(rawProt, &prot); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidCOSEMessage, err)
	}
	algInt, hasAlg := cborAsInt64(prot[COSEHeaderAlg])
	if !hasAlg || COSEAlgorithm(algInt) != COSEAlgA256GCM {
		return nil, wrapError(ErrAlgorithmMismatch, "COSE_Encrypt0 protected header must specify alg=3 (A256GCM)")
	}

	unprot, err := cborMapToIntMap(unprotCM)
	if err != nil {
		return nil, err
	}
	var iv []byte
	if b, ok := unprot[COSEHeaderIV].([]byte); ok {
		iv = b
	} else if b, ok := prot[COSEHeaderIV].([]byte); ok {
		iv = b
	}
	if len(iv) != 12 {
		return nil, fmt.Errorf("%w: missing or invalid 12-byte IV in COSE_Encrypt0", ErrInvalidCOSEMessage)
	}

	var msgKID []byte
	if b, ok := unprot[COSEHeaderKID].([]byte); ok {
		msgKID = b
	} else if b, ok := prot[COSEHeaderKID].([]byte); ok {
		msgKID = b
	}
	if len(msgKID) > 0 && len(key.KID) > 0 && !bytes.Equal(msgKID, key.KID) {
		return nil, ErrKeyNotFound
	}

	encStruct, err := buildEncStructure(rawProt, externalAAD)
	if err != nil {
		return nil, err
	}

	block, err := aes.NewCipher(key.k)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plaintext, err := gcm.Open(nil, iv, ciphertext, encStruct)
	if err != nil {
		return nil, ErrCOSEDecryptionFailed
	}

	return &COSEEncrypt0Message{
		Protected:   prot,
		Unprotected: unprot,
		Plaintext:   plaintext,
		IV:          append([]byte(nil), iv...),
		KID:         append([]byte(nil), msgKID...),
	}, nil
}

// =============================================================================
// 3. RFC 8392 CBOR Web Token (CWT) & RFC 8747 PoP Confirmation
// =============================================================================

// Registered RFC 8392 Section 3.1 & RFC 8747 CWT integer claim keys.
const (
	CWTClaimIss int64 = 1 // Issuer (tstr)
	CWTClaimSub int64 = 2 // Subject (tstr)
	CWTClaimAud int64 = 3 // Audience (tstr or array of tstr)
	CWTClaimExp int64 = 4 // Expiration Time (NumericDate)
	CWTClaimNbf int64 = 5 // Not Before (NumericDate)
	CWTClaimIat int64 = 6 // Issued At (NumericDate)
	CWTClaimCti int64 = 7 // CWT ID (bstr)
	CWTClaimCnf int64 = 8 // Proof-of-Possession Confirmation (map, RFC 8747)
)

// RFC 8747 Section 3.1 & RFC 9679 confirmation map keys inside cnf (claim 8).
const (
	CWTCnfCOSEKey          int64 = 1 // Embedded public COSE_Key map
	CWTCnfEncryptedCOSEKey int64 = 2 // Encrypted COSE_Key (COSE_Encrypt0)
	CWTCnfKID              int64 = 3 // PoP key identifier (bstr)
	CWTCnfCOSEKeySha256    int64 = 4 // COSE_Key SHA-256 thumbprint (ckt / bstr)
)

// CWTConfirmation represents an RFC 8747 Proof-of-Possession "cnf" (claim 8) structure.
type CWTConfirmation struct {
	COSEKey       *COSEKey
	KID           []byte
	KeyThumbprint []byte // 32-byte RFC 9679 SHA-256 COSE_Key thumbprint
}

// CWTClaims represents RFC 8392 registered integer claims plus arbitrary custom
// integer and string claims.
type CWTClaims struct {
	Issuer       string
	Subject      string
	Audience     []string
	ExpiresAt    *time.Time
	NotBefore    *time.Time
	IssuedAt     *time.Time
	CTI          []byte
	Confirmation *CWTConfirmation
	CustomInt    map[int64]any
	CustomString map[string]any
}

// CWTValidationPolicy configures cryptographic and temporal/semantic claim
// validation rules for VerifyAndValidateCWT.
type CWTValidationPolicy struct {
	AllowedAlgorithms     []COSEAlgorithm
	Issuer                string
	AllowedIssuers        []string
	Audience              string
	AllowedAudiences      []string
	Subject               string
	ExpectedCTI           []byte
	RequireCTI            bool
	RequireExpiresAt      bool
	RequireNotBefore      bool
	RequireIssuedAt       bool
	ExpectedPoPThumbprint []byte // Expected 32-byte RFC 9679 COSEKeyThumbprint in cnf
	ClockSkew             time.Duration
	Now                   func() time.Time
}

// VerifiedCWT holds a cryptographically verified and claim-validated CWT.
type VerifiedCWT struct {
	Claims      CWTClaims
	COSEMessage *COSESign1Message
}

// MarshalCBOR serializes CWTClaims into a deterministic RFC 8949 CBOR map.
func (c CWTClaims) MarshalCBOR() ([]byte, error) {
	var entries CBORMap

	if c.Issuer != "" {
		entries = append(entries, CBORMapEntry{Key: CWTClaimIss, Value: c.Issuer})
	}
	if c.Subject != "" {
		entries = append(entries, CBORMapEntry{Key: CWTClaimSub, Value: c.Subject})
	}
	if len(c.Audience) == 1 {
		entries = append(entries, CBORMapEntry{Key: CWTClaimAud, Value: c.Audience[0]})
	} else if len(c.Audience) > 1 {
		entries = append(entries, CBORMapEntry{Key: CWTClaimAud, Value: c.Audience})
	}
	if c.ExpiresAt != nil && !c.ExpiresAt.IsZero() {
		entries = append(entries, CBORMapEntry{Key: CWTClaimExp, Value: c.ExpiresAt.UTC().Unix()})
	}
	if c.NotBefore != nil && !c.NotBefore.IsZero() {
		entries = append(entries, CBORMapEntry{Key: CWTClaimNbf, Value: c.NotBefore.UTC().Unix()})
	}
	if c.IssuedAt != nil && !c.IssuedAt.IsZero() {
		entries = append(entries, CBORMapEntry{Key: CWTClaimIat, Value: c.IssuedAt.UTC().Unix()})
	}
	if len(c.CTI) > 0 {
		entries = append(entries, CBORMapEntry{Key: CWTClaimCti, Value: c.CTI})
	}
	if c.Confirmation != nil {
		cnfMap := make(map[int64]any, 3)
		if c.Confirmation.COSEKey != nil {
			pubKey := c.Confirmation.COSEKey
			if pubKey.Kty != COSEKtySymmetric {
				var err error
				pubKey, err = pubKey.Public()
				if err != nil {
					return nil, err
				}
			}
			rawKey, err := pubKey.MarshalCBOR()
			if err != nil {
				return nil, err
			}
			var keyIntMap map[int64]any
			if err := UnmarshalCBOR(rawKey, &keyIntMap); err != nil {
				return nil, err
			}
			cnfMap[CWTCnfCOSEKey] = keyIntMap
		}
		if len(c.Confirmation.KID) > 0 {
			cnfMap[CWTCnfKID] = c.Confirmation.KID
		}
		if len(c.Confirmation.KeyThumbprint) > 0 {
			cnfMap[CWTCnfCOSEKeySha256] = c.Confirmation.KeyThumbprint
		}
		if len(cnfMap) > 0 {
			entries = append(entries, CBORMapEntry{Key: CWTClaimCnf, Value: cnfMap})
		}
	}

	for k, v := range c.CustomInt {
		if k >= 1 && k <= 8 {
			return nil, fmt.Errorf("%w: CustomInt cannot override registered CWT claim %d", ErrInvalidCWT, k)
		}
		entries = append(entries, CBORMapEntry{Key: k, Value: v})
	}
	for k, v := range c.CustomString {
		entries = append(entries, CBORMapEntry{Key: k, Value: v})
	}

	return MarshalDeterministicCBOR(entries)
}

// IssueCWT encodes claims as a deterministic CBOR claim map, signs it with COSE_Sign1
// (tag 18), and wraps it in the RFC 8392 CWT CBOR tag 61 (unless opts.Untagged is true).
func IssueCWT(claims CWTClaims, key *COSEKey, opts ...COSESign1Options) ([]byte, error) {
	payload, err := claims.MarshalCBOR()
	if err != nil {
		return nil, err
	}
	var opt COSESign1Options
	if len(opts) > 0 {
		opt = opts[0]
	}
	untaggedOuter := opt.Untagged
	opt.Untagged = false // Inner COSE_Sign1 inside tag 61 carries tag 18 per RFC 8392 Section 7.

	coseSign1Bytes, err := SignCOSESign1(payload, key, nil, opt)
	if err != nil {
		return nil, err
	}
	if untaggedOuter {
		return coseSign1Bytes, nil
	}
	// Prepend CBOR tag 61 (0xd8 0x3d) directly onto the deterministic COSE_Sign1 bytes.
	out := make([]byte, 2+len(coseSign1Bytes))
	out[0] = 0xd8
	out[1] = byte(COSETagCWT)
	copy(out[2:], coseSign1Bytes)
	return out, nil
}

// VerifyAndValidateCWT verifies the COSE_Sign1 cryptographic signature on tokenBytes
// and validates registered and confirmation claims according to policy.
func VerifyAndValidateCWT(tokenBytes []byte, key *COSEKey, policy CWTValidationPolicy, externalAAD ...[]byte) (*VerifiedCWT, error) {
	if len(tokenBytes) == 0 {
		return nil, ErrInvalidCWT
	}
	innerBytes := tokenBytes
	// Unwrap outer CBOR CWT tag 61 (0xd8 0x3d) if present.
	if len(innerBytes) >= 3 && innerBytes[0] == 0xd8 && uint64(innerBytes[1]) == COSETagCWT {
		innerBytes = innerBytes[2:]
	} else if innerBytes[0]>>5 == 6 {
		tagVal, nextPos, err := readCBORHeaderArg(innerBytes, 0, innerBytes[0]&0x1f, false)
		if err != nil {
			return nil, err
		}
		if tagVal == COSETagCWT {
			innerBytes = innerBytes[nextPos:]
		} else if tagVal != COSETagSign1 {
			return nil, fmt.Errorf("%w: unexpected outer CBOR tag %d", ErrInvalidCWT, tagVal)
		}
	}

	var aad []byte
	if len(externalAAD) > 0 {
		aad = externalAAD[0]
	}

	coseMsg, err := VerifyCOSESign1(innerBytes, key, aad)
	if err != nil {
		return nil, err
	}

	if len(policy.AllowedAlgorithms) > 0 {
		allowed := false
		for _, a := range policy.AllowedAlgorithms {
			if a == coseMsg.Alg {
				allowed = true
				break
			}
		}
		if !allowed {
			return nil, wrapError(ErrUnsupportedAlgorithm, fmt.Sprintf("COSE alg %d not in AllowedAlgorithms", coseMsg.Alg))
		}
	}

	claims, err := parseCWTClaims(coseMsg.Payload)
	if err != nil {
		return nil, err
	}

	if err := validateCWTClaims(claims, policy); err != nil {
		return nil, err
	}

	return &VerifiedCWT{
		Claims:      claims,
		COSEMessage: coseMsg,
	}, nil
}

func parseCWTClaims(payload []byte) (CWTClaims, error) {
	var rawMap CBORMap
	if err := UnmarshalCBOR(payload, &rawMap); err != nil {
		return CWTClaims{}, fmt.Errorf("%w: %v", ErrInvalidCWT, err)
	}

	var out CWTClaims
	for _, entry := range rawMap {
		if strKey, isStr := entry.Key.(string); isStr {
			if out.CustomString == nil {
				out.CustomString = make(map[string]any)
			}
			out.CustomString[strKey] = normalizeCBORAny(entry.Value)
			continue
		}

		intKey, ok := cborAsInt64(entry.Key)
		if !ok {
			return CWTClaims{}, fmt.Errorf("%w: CWT claim key must be integer or text string, got %T", ErrInvalidCWT, entry.Key)
		}

		switch intKey {
		case CWTClaimIss:
			s, ok := entry.Value.(string)
			if !ok {
				return CWTClaims{}, wrapClaimError(ErrInvalidClaimType, "iss(1)", "must be tstr")
			}
			out.Issuer = s
		case CWTClaimSub:
			s, ok := entry.Value.(string)
			if !ok {
				return CWTClaims{}, wrapClaimError(ErrInvalidClaimType, "sub(2)", "must be tstr")
			}
			out.Subject = s
		case CWTClaimAud:
			switch av := entry.Value.(type) {
			case string:
				if av == "" {
					return CWTClaims{}, wrapClaimError(ErrInvalidClaimType, "aud(3)", "empty audience string")
				}
				out.Audience = []string{av}
			case []any:
				if len(av) == 0 {
					return CWTClaims{}, wrapClaimError(ErrInvalidClaimType, "aud(3)", "empty audience array")
				}
				audList := make([]string, 0, len(av))
				for _, elem := range av {
					s, ok := elem.(string)
					if !ok || s == "" {
						return CWTClaims{}, wrapClaimError(ErrInvalidClaimType, "aud(3)", "audience elements must be non-empty tstr")
					}
					audList = append(audList, s)
				}
				out.Audience = audList
			default:
				return CWTClaims{}, wrapClaimError(ErrInvalidClaimType, "aud(3)", "must be tstr or array of tstr")
			}
		case CWTClaimExp:
			tm, err := parseCWTNumericDate(entry.Value, "exp(4)")
			if err != nil {
				return CWTClaims{}, err
			}
			out.ExpiresAt = &tm
		case CWTClaimNbf:
			tm, err := parseCWTNumericDate(entry.Value, "nbf(5)")
			if err != nil {
				return CWTClaims{}, err
			}
			out.NotBefore = &tm
		case CWTClaimIat:
			tm, err := parseCWTNumericDate(entry.Value, "iat(6)")
			if err != nil {
				return CWTClaims{}, err
			}
			out.IssuedAt = &tm
		case CWTClaimCti:
			b, ok := entry.Value.([]byte)
			if !ok {
				return CWTClaims{}, wrapClaimError(ErrInvalidClaimType, "cti(7)", "must be bstr")
			}
			out.CTI = b
		case CWTClaimCnf:
			cnf, err := parseCWTConfirmation(entry.Value)
			if err != nil {
				return CWTClaims{}, err
			}
			out.Confirmation = cnf
		default:
			if out.CustomInt == nil {
				out.CustomInt = make(map[int64]any)
			}
			out.CustomInt[intKey] = normalizeCBORAny(entry.Value)
		}
	}
	return out, nil
}

func parseCWTNumericDate(v any, claimLabel string) (time.Time, error) {
	if tag, isTag := v.(CBORTag); isTag {
		if tag.Number != CBORTagEpochDateTime {
			return time.Time{}, wrapClaimError(ErrInvalidClaimType, claimLabel, "unsupported date tag")
		}
		v = tag.Content
	}
	if sec, ok := cborAsInt64(v); ok {
		return time.Unix(sec, 0).UTC(), nil
	}
	if f, ok := v.(float64); ok && !math.IsNaN(f) && !math.IsInf(f, 0) {
		sec, frac := math.Modf(f)
		return time.Unix(int64(sec), int64(math.Round(frac*1e9))).UTC(), nil
	}
	return time.Time{}, wrapClaimError(ErrInvalidClaimType, claimLabel, "must be CBOR integer or float NumericDate")
}

func parseCWTConfirmation(v any) (*CWTConfirmation, error) {
	cm, ok := v.(CBORMap)
	if !ok {
		return nil, fmt.Errorf("%w: cnf (8) claim must be a CBOR map", ErrInvalidCWTConfirmation)
	}
	out := &CWTConfirmation{}
	for _, entry := range cm {
		ik, ok := cborAsInt64(entry.Key)
		if !ok {
			continue
		}
		switch ik {
		case CWTCnfCOSEKey:
			subCM, ok := entry.Value.(CBORMap)
			if !ok {
				return nil, fmt.Errorf("%w: cnf COSE_Key (1) must be a CBOR map", ErrInvalidCWTConfirmation)
			}
			intMap := make(map[int64]any, len(subCM))
			for _, ke := range subCM {
				kik, ok := cborAsInt64(ke.Key)
				if !ok {
					return nil, fmt.Errorf("%w: invalid key label in cnf COSE_Key", ErrInvalidCWTConfirmation)
				}
				intMap[kik] = ke.Value
			}
			ck, err := parseCOSEKeyFromIntMap(intMap)
			if err != nil {
				return nil, err
			}
			out.COSEKey = ck
		case CWTCnfKID:
			b, ok := entry.Value.([]byte)
			if !ok {
				return nil, fmt.Errorf("%w: cnf kid (3) must be bstr", ErrInvalidCWTConfirmation)
			}
			out.KID = b
		case CWTCnfCOSEKeySha256:
			b, ok := entry.Value.([]byte)
			if !ok {
				return nil, fmt.Errorf("%w: cnf COSE_Key thumbprint (4) must be bstr", ErrInvalidCWTConfirmation)
			}
			out.KeyThumbprint = b
		}
	}
	return out, nil
}

func validateCWTClaims(c CWTClaims, policy CWTValidationPolicy) error {
	nowFn := policy.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().UTC()
	skew := policy.ClockSkew
	if skew < 0 {
		skew = 0
	}

	if policy.RequireExpiresAt && c.ExpiresAt == nil {
		return wrapClaimError(ErrMissingRequiredClaim, "exp(4)", "expiration claim is required")
	}
	if c.ExpiresAt != nil && !now.Add(-skew).Before(*c.ExpiresAt) {
		return wrapClaimError(ErrTokenExpired, "exp(4)", "CWT has expired")
	}

	if policy.RequireNotBefore && c.NotBefore == nil {
		return wrapClaimError(ErrMissingRequiredClaim, "nbf(5)", "not-before claim is required")
	}
	if c.NotBefore != nil && now.Add(skew).Before(*c.NotBefore) {
		return wrapClaimError(ErrTokenNotValidYet, "nbf(5)", "CWT is not valid yet")
	}

	if policy.RequireIssuedAt && c.IssuedAt == nil {
		return wrapClaimError(ErrMissingRequiredClaim, "iat(6)", "issued-at claim is required")
	}

	if policy.Issuer != "" || len(policy.AllowedIssuers) > 0 {
		if c.Issuer == "" {
			return wrapClaimError(ErrMissingRequiredClaim, "iss(1)", "issuer claim is missing")
		}
		matched := policy.Issuer != "" && constantTimeStringEqual(c.Issuer, policy.Issuer)
		for _, iss := range policy.AllowedIssuers {
			if constantTimeStringEqual(c.Issuer, iss) {
				matched = true
				break
			}
		}
		if !matched {
			return wrapClaimError(ErrInvalidIssuer, "iss(1)", "untrusted CWT issuer")
		}
	}

	if policy.Audience != "" || len(policy.AllowedAudiences) > 0 {
		if len(c.Audience) == 0 {
			return wrapClaimError(ErrMissingRequiredClaim, "aud(3)", "audience claim is missing")
		}
		cs := ClaimStrings(c.Audience)
		matched := policy.Audience != "" && cs.Contains(policy.Audience)
		for _, aud := range policy.AllowedAudiences {
			if cs.Contains(aud) {
				matched = true
				break
			}
		}
		if !matched {
			return wrapClaimError(ErrInvalidAudience, "aud(3)", "CWT audience mismatch")
		}
	}

	if policy.Subject != "" {
		if c.Subject == "" {
			return wrapClaimError(ErrMissingRequiredClaim, "sub(2)", "subject claim is missing")
		}
		if !constantTimeStringEqual(c.Subject, policy.Subject) {
			return wrapClaimError(ErrInvalidSubject, "sub(2)", "CWT subject mismatch")
		}
	}

	if policy.RequireCTI && len(c.CTI) == 0 {
		return wrapClaimError(ErrMissingRequiredClaim, "cti(7)", "CWT ID (cti) is required")
	}
	if len(policy.ExpectedCTI) > 0 {
		if len(c.CTI) == 0 || subtle.ConstantTimeCompare(c.CTI, policy.ExpectedCTI) != 1 {
			return ErrInvalidCTI
		}
	}

	if len(policy.ExpectedPoPThumbprint) > 0 {
		if c.Confirmation == nil {
			return wrapClaimError(ErrInvalidThumbprint, "cnf(8)", "missing cnf PoP claim")
		}
		matched := false
		if len(c.Confirmation.KeyThumbprint) > 0 && subtle.ConstantTimeCompare(c.Confirmation.KeyThumbprint, policy.ExpectedPoPThumbprint) == 1 {
			matched = true
		}
		if !matched && c.Confirmation.COSEKey != nil {
			tp, err := COSEKeyThumbprint(c.Confirmation.COSEKey)
			if err == nil && subtle.ConstantTimeCompare(tp, policy.ExpectedPoPThumbprint) == 1 {
				matched = true
			}
		}
		if !matched {
			return wrapClaimError(ErrInvalidThumbprint, "cnf(8)", "PoP COSE_Key thumbprint mismatch")
		}
	}

	return nil
}
