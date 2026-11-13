// Provenance: First-party RawGo BSON 1.1 implementation incorporated from primitives/bson/raw.go
// and maintained independently within github.com/ericsonweah/rawgo/primitives/rawmongo per AGENTS.md.
package rawmongo

import (
	"bytes"
	"encoding/binary"
	"math"
	"time"
	"unicode/utf8"
)

func equalBytesString(b []byte, s string) bool {
	return len(b) == len(s) && string(b) == s
}

// Raw represents an encoded BSON 1.1 document (or BSON array document) as a raw byte slice.
// Methods on Raw inspect wire bytes in place without decoding unrelated fields.
//
// Borrowed Lifetime Contract: RawElement and RawValue values obtained from Raw share the
// underlying backing array of Raw. Call Raw.Clone() or RawValue.Clone() before retaining
// slices past the lifetime or mutation of the source buffer.
type Raw []byte

// Clone returns an independent copy of r backed by a newly allocated byte slice.
func (r Raw) Clone() Raw {
	if r == nil {
		return nil
	}
	cp := make(Raw, len(r))
	copy(cp, r)
	return cp
}

// Validate verifies that r is a structurally valid, self-contained BSON 1.1 document
// conforming to DefaultLimits() (16 MiB max size, 100 max depth, valid UTF-8, valid booleans,
// valid binary subtypes, and no trailing bytes).
func (r Raw) Validate() error {
	return r.ValidateWithLimits(DefaultLimits())
}

// ValidateWithLimits verifies r against caller-specified security and structural limits.
func (r Raw) ValidateWithLimits(limits Limits) error {
	lim := limits.normalized()
	docLen, err := validateDocumentAt(r, 0, 0, &lim)
	if err != nil {
		return err
	}
	if !lim.AllowTrailingBytes && docLen != len(r) {
		return &WireError{
			Offset: docLen,
			Kind:   ErrTrailingBytes,
			Detail: "extra bytes follow root BSON document",
		}
	}
	return nil
}

func validateDocumentAt(buf []byte, start int, depth int, lim *Limits) (int, error) {
	if depth > lim.MaxDepth {
		return 0, &WireError{Offset: start, Kind: ErrMaxDepthExceeded}
	}
	rem := len(buf) - start
	if rem < 5 {
		return 0, &WireError{Offset: start, Kind: ErrTruncatedInput, Detail: "document header requires at least 5 bytes"}
	}
	rawLen := int32(binary.LittleEndian.Uint32(buf[start : start+4]))
	if rawLen < 5 {
		return 0, &WireError{Offset: start, Kind: ErrInvalidDocument, Detail: "declared document length < 5"}
	}
	docLen := int(rawLen)
	if docLen > lim.MaxDocumentSize {
		return 0, &WireError{Offset: start, Kind: ErrDocumentTooLarge}
	}
	if docLen > rem {
		return 0, &WireError{Offset: start, Kind: ErrTruncatedInput, Detail: "declared document length exceeds available buffer"}
	}
	end := start + docLen
	if buf[end-1] != 0x00 {
		return 0, &WireError{Offset: end - 1, Kind: ErrInvalidDocument, Detail: "missing trailing 0x00 document terminator"}
	}

	var stackKeys [16]string
	var heapKeys map[string]struct{}

	pos := start + 4
	elemCount := 0
	bodyEnd := end - 1 // position of document terminator 0x00

	for pos < bodyEnd {
		elemCount++
		if elemCount > lim.MaxElements {
			return 0, &WireError{Offset: pos, Kind: ErrMaxElementsExceeded}
		}

		elemOffset := pos
		t := Type(buf[pos])
		if !t.IsValid() {
			return 0, &WireError{Offset: elemOffset, Type: t, Kind: ErrInvalidType}
		}
		pos++

		// Read element key cstring within [pos, bodyEnd).
		nulIdx := bytes.IndexByte(buf[pos:bodyEnd], 0x00)
		if nulIdx < 0 {
			return 0, &WireError{Offset: pos, Type: t, Kind: ErrTruncatedInput, Detail: "unterminated element key cstring"}
		}
		keyBytes := buf[pos : pos+nulIdx]
		if !lim.DisableUTF8Validation && !utf8.Valid(keyBytes) {
			return 0, &WireError{Offset: pos, Key: string(keyBytes), Type: t, Kind: ErrInvalidUTF8}
		}
		if lim.RejectDuplicateKeys {
			keyStr := string(keyBytes)
			if elemCount <= len(stackKeys) {
				for i := 0; i < elemCount-1; i++ {
					if stackKeys[i] == keyStr {
						return 0, &WireError{Offset: elemOffset, Key: keyStr, Type: t, Kind: ErrDuplicateKey}
					}
				}
				stackKeys[elemCount-1] = keyStr
			} else {
				if heapKeys == nil {
					heapKeys = make(map[string]struct{}, 32)
					for i := 0; i < len(stackKeys); i++ {
						heapKeys[stackKeys[i]] = struct{}{}
					}
				}
				if _, exists := heapKeys[keyStr]; exists {
					return 0, &WireError{Offset: elemOffset, Key: keyStr, Type: t, Kind: ErrDuplicateKey}
				}
				heapKeys[keyStr] = struct{}{}
			}
		}
		pos += nulIdx + 1

		valLen, err := validateValueAt(buf, pos, bodyEnd, t, depth, lim, keyBytes)
		if err != nil {
			return 0, err
		}
		pos += valLen
	}

	if pos != bodyEnd {
		return 0, &WireError{Offset: pos, Kind: ErrInvalidDocument, Detail: "element overflowed document terminator"}
	}
	return docLen, nil
}

func validateValueAt(buf []byte, pos int, limitEnd int, t Type, depth int, lim *Limits, keyBytes []byte) (int, error) {
	avail := limitEnd - pos
	switch t {
	case TypeDouble, TypeDateTime, TypeTimestamp, TypeInt64:
		if avail < 8 {
			return 0, &WireError{Offset: pos, Key: string(keyBytes), Type: t, Kind: ErrTruncatedInput}
		}
		return 8, nil

	case TypeInt32:
		if avail < 4 {
			return 0, &WireError{Offset: pos, Key: string(keyBytes), Type: t, Kind: ErrTruncatedInput}
		}
		return 4, nil

	case TypeObjectID:
		if avail < 12 {
			return 0, &WireError{Offset: pos, Key: string(keyBytes), Type: t, Kind: ErrTruncatedInput}
		}
		return 12, nil

	case TypeDecimal128:
		if avail < 16 {
			return 0, &WireError{Offset: pos, Key: string(keyBytes), Type: t, Kind: ErrTruncatedInput}
		}
		return 16, nil

	case TypeBoolean:
		if avail < 1 {
			return 0, &WireError{Offset: pos, Key: string(keyBytes), Type: t, Kind: ErrTruncatedInput}
		}
		if buf[pos] > 0x01 {
			return 0, &WireError{Offset: pos, Key: string(keyBytes), Type: t, Kind: ErrInvalidBoolean}
		}
		return 1, nil

	case TypeUndefined, TypeNull, TypeMinKey, TypeMaxKey:
		return 0, nil

	case TypeString, TypeJavaScript, TypeSymbol:
		return validateBSONStringAt(buf, pos, limitEnd, t, lim, keyBytes)

	case TypeEmbeddedDoc, TypeArray:
		subSlice := buf[:limitEnd]
		subLen, err := validateDocumentAt(subSlice, pos, depth+1, lim)
		if err != nil {
			return 0, err
		}
		return subLen, nil

	case TypeBinary:
		if avail < 5 {
			return 0, &WireError{Offset: pos, Key: string(keyBytes), Type: t, Kind: ErrTruncatedInput}
		}
		rawBinLen := int32(binary.LittleEndian.Uint32(buf[pos : pos+4]))
		if rawBinLen < 0 {
			return 0, &WireError{Offset: pos, Key: string(keyBytes), Type: t, Kind: ErrInvalidBinarySubtype, Detail: "negative binary length"}
		}
		binLen := int(rawBinLen)
		if binLen > avail-5 {
			return 0, &WireError{Offset: pos, Key: string(keyBytes), Type: t, Kind: ErrTruncatedInput}
		}
		if binLen > lim.MaxAllocationBytes {
			return 0, &WireError{Offset: pos, Key: string(keyBytes), Type: t, Kind: ErrAllocationLimitExceeded}
		}
		subtype := buf[pos+4]
		payload := buf[pos+5 : pos+5+binLen]
		if subtype == SubtypeBinaryOld {
			if binLen < 4 {
				return 0, &WireError{Offset: pos, Key: string(keyBytes), Type: t, Kind: ErrInvalidBinarySubtype, Detail: "subtype 0x02 requires 4-byte inner length"}
			}
			innerLen := int32(binary.LittleEndian.Uint32(payload[0:4]))
			if int(innerLen) != binLen-4 {
				return 0, &WireError{Offset: pos, Key: string(keyBytes), Type: t, Kind: ErrInvalidBinarySubtype, Detail: "subtype 0x02 inner length mismatch"}
			}
		} else if subtype == SubtypeUUID && lim.ValidateUUIDLength && binLen != 16 {
			return 0, &WireError{Offset: pos, Key: string(keyBytes), Type: t, Kind: ErrInvalidUUID, Detail: "subtype 0x04 UUID must be 16 bytes"}
		}
		return 5 + binLen, nil

	case TypeRegex:
		patNul := bytes.IndexByte(buf[pos:limitEnd], 0x00)
		if patNul < 0 {
			return 0, &WireError{Offset: pos, Key: string(keyBytes), Type: t, Kind: ErrTruncatedInput, Detail: "unterminated regex pattern"}
		}
		patBytes := buf[pos : pos+patNul]
		if !lim.DisableUTF8Validation && !utf8.Valid(patBytes) {
			return 0, &WireError{Offset: pos, Key: string(keyBytes), Type: t, Kind: ErrInvalidUTF8}
		}
		optStart := pos + patNul + 1
		optNul := bytes.IndexByte(buf[optStart:limitEnd], 0x00)
		if optNul < 0 {
			return 0, &WireError{Offset: optStart, Key: string(keyBytes), Type: t, Kind: ErrTruncatedInput, Detail: "unterminated regex options"}
		}
		optBytes := buf[optStart : optStart+optNul]
		if !lim.DisableUTF8Validation && !utf8.Valid(optBytes) {
			return 0, &WireError{Offset: optStart, Key: string(keyBytes), Type: t, Kind: ErrInvalidUTF8}
		}
		return patNul + 1 + optNul + 1, nil

	case TypeDBPointer:
		strWireLen, err := validateBSONStringAt(buf, pos, limitEnd, t, lim, keyBytes)
		if err != nil {
			return 0, err
		}
		if limitEnd-(pos+strWireLen) < 12 {
			return 0, &WireError{Offset: pos + strWireLen, Key: string(keyBytes), Type: t, Kind: ErrTruncatedInput, Detail: "truncated DBPointer ObjectID"}
		}
		return strWireLen + 12, nil

	case TypeCodeWithScope:
		if avail < 14 {
			return 0, &WireError{Offset: pos, Key: string(keyBytes), Type: t, Kind: ErrInvalidDocument, Detail: "code_w_s minimum wire length is 14 bytes"}
		}
		totalLenRaw := int32(binary.LittleEndian.Uint32(buf[pos : pos+4]))
		if totalLenRaw < 14 {
			return 0, &WireError{Offset: pos, Key: string(keyBytes), Type: t, Kind: ErrInvalidDocument, Detail: "code_w_s declared length < 14"}
		}
		totalLen := int(totalLenRaw)
		if totalLen > avail {
			return 0, &WireError{Offset: pos, Key: string(keyBytes), Type: t, Kind: ErrTruncatedInput}
		}
		cwsEnd := pos + totalLen
		strWireLen, err := validateBSONStringAt(buf, pos+4, cwsEnd, t, lim, keyBytes)
		if err != nil {
			return 0, err
		}
		scopeStart := pos + 4 + strWireLen
		scopeLen, err := validateDocumentAt(buf[:cwsEnd], scopeStart, depth+1, lim)
		if err != nil {
			return 0, err
		}
		if 4+strWireLen+scopeLen != totalLen {
			return 0, &WireError{Offset: pos, Key: string(keyBytes), Type: t, Kind: ErrInvalidDocument, Detail: "code_w_s component lengths do not match declared size"}
		}
		return totalLen, nil

	default:
		return 0, &WireError{Offset: pos, Key: string(keyBytes), Type: t, Kind: ErrInvalidType}
	}
}

func validateBSONStringAt(buf []byte, pos int, limitEnd int, t Type, lim *Limits, keyBytes []byte) (int, error) {
	avail := limitEnd - pos
	if avail < 5 {
		return 0, &WireError{Offset: pos, Key: string(keyBytes), Type: t, Kind: ErrTruncatedInput}
	}
	rawStrLen := int32(binary.LittleEndian.Uint32(buf[pos : pos+4]))
	if rawStrLen < 1 {
		return 0, &WireError{Offset: pos, Key: string(keyBytes), Type: t, Kind: ErrInvalidDocument, Detail: "BSON string length must be >= 1"}
	}
	strLen := int(rawStrLen)
	if strLen > avail-4 {
		return 0, &WireError{Offset: pos, Key: string(keyBytes), Type: t, Kind: ErrTruncatedInput}
	}
	if strLen > lim.MaxAllocationBytes {
		return 0, &WireError{Offset: pos, Key: string(keyBytes), Type: t, Kind: ErrAllocationLimitExceeded}
	}
	strEnd := pos + 4 + strLen
	if buf[strEnd-1] != 0x00 {
		return 0, &WireError{Offset: strEnd - 1, Key: string(keyBytes), Type: t, Kind: ErrInvalidDocument, Detail: "missing trailing NUL byte on BSON string"}
	}
	content := buf[pos+4 : strEnd-1]
	if !lim.DisableUTF8Validation && !utf8.Valid(content) {
		return 0, &WireError{Offset: pos + 4, Key: string(keyBytes), Type: t, Kind: ErrInvalidUTF8}
	}
	return 4 + strLen, nil
}

// stepRawValue computes the wire byte length of a single BSON value starting at buf[pos:limitEnd]
// without full UTF-8 scanning, used by fast RawIterator / Lookup paths after structural checks.
func stepRawValue(buf []byte, pos int, limitEnd int, t Type) (int, error) {
	avail := limitEnd - pos
	switch t {
	case TypeDouble, TypeDateTime, TypeTimestamp, TypeInt64:
		if avail < 8 {
			return 0, ErrTruncatedInput
		}
		return 8, nil
	case TypeInt32:
		if avail < 4 {
			return 0, ErrTruncatedInput
		}
		return 4, nil
	case TypeObjectID:
		if avail < 12 {
			return 0, ErrTruncatedInput
		}
		return 12, nil
	case TypeDecimal128:
		if avail < 16 {
			return 0, ErrTruncatedInput
		}
		return 16, nil
	case TypeBoolean:
		if avail < 1 {
			return 0, ErrTruncatedInput
		}
		if buf[pos] > 0x01 {
			return 0, ErrInvalidBoolean
		}
		return 1, nil
	case TypeUndefined, TypeNull, TypeMinKey, TypeMaxKey:
		return 0, nil
	case TypeString, TypeJavaScript, TypeSymbol:
		if avail < 5 {
			return 0, ErrTruncatedInput
		}
		n := int(int32(binary.LittleEndian.Uint32(buf[pos : pos+4])))
		if n < 1 || n > avail-4 {
			return 0, ErrInvalidDocument
		}
		if buf[pos+4+n-1] != 0x00 {
			return 0, ErrInvalidDocument
		}
		return 4 + n, nil
	case TypeEmbeddedDoc, TypeArray:
		if avail < 5 {
			return 0, ErrTruncatedInput
		}
		n := int(int32(binary.LittleEndian.Uint32(buf[pos : pos+4])))
		if n < 5 || n > avail || buf[pos+n-1] != 0x00 {
			return 0, ErrInvalidDocument
		}
		return n, nil
	case TypeBinary:
		if avail < 5 {
			return 0, ErrTruncatedInput
		}
		n := int(int32(binary.LittleEndian.Uint32(buf[pos : pos+4])))
		if n < 0 || n > avail-5 {
			return 0, ErrInvalidBinarySubtype
		}
		if buf[pos+4] == SubtypeBinaryOld {
			if n < 4 || int(int32(binary.LittleEndian.Uint32(buf[pos+5:pos+9]))) != n-4 {
				return 0, ErrInvalidBinarySubtype
			}
		}
		return 5 + n, nil
	case TypeRegex:
		p := bytes.IndexByte(buf[pos:limitEnd], 0x00)
		if p < 0 {
			return 0, ErrTruncatedInput
		}
		o := bytes.IndexByte(buf[pos+p+1:limitEnd], 0x00)
		if o < 0 {
			return 0, ErrTruncatedInput
		}
		return p + 1 + o + 1, nil
	case TypeDBPointer:
		if avail < 17 {
			return 0, ErrTruncatedInput
		}
		n := int(int32(binary.LittleEndian.Uint32(buf[pos : pos+4])))
		if n < 1 || n > avail-16 || buf[pos+4+n-1] != 0x00 {
			return 0, ErrInvalidDocument
		}
		return 4 + n + 12, nil
	case TypeCodeWithScope:
		if avail < 14 {
			return 0, ErrInvalidDocument
		}
		n := int(int32(binary.LittleEndian.Uint32(buf[pos : pos+4])))
		if n < 14 || n > avail {
			return 0, ErrInvalidDocument
		}
		return n, nil
	default:
		return 0, ErrInvalidType
	}
}

// RawElement represents a single BSON element (type + key + value wire slice) within a Raw document.
type RawElement struct {
	elemType Type
	key      []byte
	val      []byte
}

// Type returns the BSON wire type of the element.
func (e RawElement) Type() Type { return e.elemType }

// KeyBytes returns the borrowed UTF-8 element key slice without allocating a Go string.
func (e RawElement) KeyBytes() []byte { return e.key }

// Key returns the element key as a Go string.
func (e RawElement) Key() string { return string(e.key) }

// Value returns the element's RawValue view.
func (e RawElement) Value() RawValue {
	return RawValue{Type: e.elemType, Value: e.val}
}

// RawIterator iterates sequentially over the top-level elements of a Raw document
// with zero heap allocations.
type RawIterator struct {
	buf     []byte
	pos     int
	bodyEnd int
	cur     RawElement
	err     error
}

// Iter returns a zero-allocation RawIterator over the elements of r.
func (r Raw) Iter() RawIterator {
	if len(r) < 5 {
		return RawIterator{err: ErrTruncatedInput}
	}
	docLen := int(int32(binary.LittleEndian.Uint32(r[0:4])))
	if docLen < 5 || docLen > len(r) || r[docLen-1] != 0x00 {
		return RawIterator{err: ErrInvalidDocument}
	}
	return RawIterator{
		buf:     r[:docLen],
		pos:     4,
		bodyEnd: docLen - 1,
	}
}

// Next advances the iterator to the next element, returning false at end-of-document or error.
// Always check it.Err() after Next returns false.
func (it *RawIterator) Next() bool {
	if it.err != nil || it.pos >= it.bodyEnd {
		return false
	}
	t := Type(it.buf[it.pos])
	if !t.IsValid() {
		it.err = ErrInvalidType
		return false
	}
	keyStart := it.pos + 1
	nulIdx := bytes.IndexByte(it.buf[keyStart:it.bodyEnd], 0x00)
	if nulIdx < 0 {
		it.err = ErrTruncatedInput
		return false
	}
	keyBytes := it.buf[keyStart : keyStart+nulIdx]
	valStart := keyStart + nulIdx + 1
	valLen, err := stepRawValue(it.buf, valStart, it.bodyEnd, t)
	if err != nil {
		it.err = err
		return false
	}
	it.cur = RawElement{
		elemType: t,
		key:      keyBytes,
		val:      it.buf[valStart : valStart+valLen],
	}
	it.pos = valStart + valLen
	return true
}

// Element returns the current RawElement positioned by Next.
func (it *RawIterator) Element() RawElement { return it.cur }

// Err returns the first structural wire error encountered during iteration, or nil.
func (it *RawIterator) Err() error { return it.err }

// Elements returns all top-level RawElement entries of r as a slice.
func (r Raw) Elements() ([]RawElement, error) {
	it := r.Iter()
	if it.Err() != nil {
		return nil, it.Err()
	}
	var out []RawElement
	for it.Next() {
		out = append(out, it.Element())
	}
	if it.Err() != nil {
		return nil, it.Err()
	}
	return out, nil
}

// Lookup traverses nested documents and arrays along keys without decoding unrelated fields,
// returning a zero-copy RawValue view of the first matching element at each level.
func (r Raw) Lookup(keys ...string) (RawValue, error) {
	if len(keys) == 0 {
		return RawValue{}, ErrKeyNotFound
	}
	curDoc := r
	for depth, key := range keys {
		if depth > DefaultMaxDepth {
			return RawValue{}, ErrMaxDepthExceeded
		}
		it := curDoc.Iter()
		if it.Err() != nil {
			return RawValue{}, it.Err()
		}
		found := false
		var matched RawValue
		for it.Next() {
			elem := it.Element()
			if equalBytesString(elem.key, key) {
				matched = elem.Value()
				found = true
				break
			}
		}
		if it.Err() != nil {
			return RawValue{}, it.Err()
		}
		if !found {
			return RawValue{}, ErrKeyNotFound
		}
		if depth == len(keys)-1 {
			return matched, nil
		}
		if matched.Type != TypeEmbeddedDoc && matched.Type != TypeArray {
			return RawValue{}, ErrTypeMismatch
		}
		curDoc = Raw(matched.Value)
	}
	return RawValue{}, ErrKeyNotFound
}

// Index returns the n-th top-level element (0-indexed) of r without allocating.
func (r Raw) Index(n int) (RawElement, error) {
	if n < 0 {
		return RawElement{}, ErrIndexOutOfBounds
	}
	it := r.Iter()
	if it.Err() != nil {
		return RawElement{}, it.Err()
	}
	idx := 0
	for it.Next() {
		if idx == n {
			return it.Element(), nil
		}
		idx++
	}
	if it.Err() != nil {
		return RawElement{}, it.Err()
	}
	return RawElement{}, ErrIndexOutOfBounds
}

// RawValue represents an individual encoded BSON value tagged with its 1-byte Type code.
type RawValue struct {
	Type  Type
	Value []byte
}

// IsZero reports whether rv holds an uninitialized zero RawValue.
func (rv RawValue) IsZero() bool {
	return rv.Type == 0 && len(rv.Value) == 0
}

// IsNull reports whether rv has TypeNull (0x0A) or TypeUndefined (0x06).
func (rv RawValue) IsNull() bool {
	return rv.Type == TypeNull
}

// Clone returns an independent copy of rv backed by a newly allocated byte slice.
func (rv RawValue) Clone() RawValue {
	if rv.Value == nil {
		return RawValue{Type: rv.Type}
	}
	cp := make([]byte, len(rv.Value))
	copy(cp, rv.Value)
	return RawValue{Type: rv.Type, Value: cp}
}

// Double decodes a TypeDouble (0x01) RawValue into a float64.
func (rv RawValue) Double() (float64, error) {
	if rv.Type != TypeDouble {
		return 0, ErrTypeMismatch
	}
	if len(rv.Value) != 8 {
		return 0, ErrTruncatedInput
	}
	return math.Float64frombits(binary.LittleEndian.Uint64(rv.Value)), nil
}

// StringBytes returns the borrowed UTF-8 payload slice of a TypeString (0x02) without copying.
func (rv RawValue) StringBytes() ([]byte, error) {
	if rv.Type != TypeString {
		return nil, ErrTypeMismatch
	}
	if len(rv.Value) < 5 {
		return nil, ErrTruncatedInput
	}
	n := int(int32(binary.LittleEndian.Uint32(rv.Value[0:4])))
	if n < 1 || 4+n != len(rv.Value) || rv.Value[len(rv.Value)-1] != 0x00 {
		return nil, ErrInvalidDocument
	}
	return rv.Value[4 : 4+n-1], nil
}

// StringValue decodes a TypeString (0x02) RawValue into an owned Go string.
func (rv RawValue) StringValue() (string, error) {
	b, err := rv.StringBytes()
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// Boolean decodes a TypeBoolean (0x08) RawValue into a bool, strictly requiring 0x00 or 0x01.
func (rv RawValue) Boolean() (bool, error) {
	if rv.Type != TypeBoolean {
		return false, ErrTypeMismatch
	}
	if len(rv.Value) != 1 {
		return false, ErrTruncatedInput
	}
	switch rv.Value[0] {
	case 0x00:
		return false, nil
	case 0x01:
		return true, nil
	default:
		return false, ErrInvalidBoolean
	}
}

// Int32 decodes a TypeInt32 (0x10) RawValue into an int32.
func (rv RawValue) Int32() (int32, error) {
	if rv.Type != TypeInt32 {
		return 0, ErrTypeMismatch
	}
	if len(rv.Value) != 4 {
		return 0, ErrTruncatedInput
	}
	return int32(binary.LittleEndian.Uint32(rv.Value)), nil
}

// Int64 decodes a TypeInt64 (0x12) RawValue into an int64.
func (rv RawValue) Int64() (int64, error) {
	if rv.Type != TypeInt64 {
		return 0, ErrTypeMismatch
	}
	if len(rv.Value) != 8 {
		return 0, ErrTruncatedInput
	}
	return int64(binary.LittleEndian.Uint64(rv.Value)), nil
}

// AsInt64 losslessly extracts an int64 from TypeInt64, TypeInt32, or integral TypeDouble.
func (rv RawValue) AsInt64() (int64, error) {
	switch rv.Type {
	case TypeInt64:
		return rv.Int64()
	case TypeInt32:
		v, err := rv.Int32()
		return int64(v), err
	case TypeDouble:
		f, err := rv.Double()
		if err != nil {
			return 0, err
		}
		if math.IsNaN(f) || math.IsInf(f, 0) || math.Trunc(f) != f || f < -9007199254740992 || f > 9007199254740992 {
			// Beyond 2^53 float64 cannot represent all consecutive integers unambiguously; check exact round-trip.
			if f < float64(math.MinInt64) || f >= 9223372036854775808.0 || math.Trunc(f) != f {
				return 0, ErrIntegerOverflow
			}
		}
		return int64(f), nil
	default:
		return 0, ErrTypeMismatch
	}
}

// AsFloat64 extracts a float64 from TypeDouble, TypeInt32, or TypeInt64.
func (rv RawValue) AsFloat64() (float64, error) {
	switch rv.Type {
	case TypeDouble:
		return rv.Double()
	case TypeInt32:
		v, err := rv.Int32()
		return float64(v), err
	case TypeInt64:
		v, err := rv.Int64()
		return float64(v), err
	default:
		return 0, ErrTypeMismatch
	}
}

// ObjectID decodes a TypeObjectID (0x07) RawValue.
func (rv RawValue) ObjectID() (ObjectID, error) {
	if rv.Type != TypeObjectID {
		return ObjectID{}, ErrTypeMismatch
	}
	if len(rv.Value) != 12 {
		return ObjectID{}, ErrTruncatedInput
	}
	var id ObjectID
	copy(id[:], rv.Value)
	return id, nil
}

// DateTime decodes a TypeDateTime (0x09) RawValue.
func (rv RawValue) DateTime() (DateTime, error) {
	if rv.Type != TypeDateTime {
		return 0, ErrTypeMismatch
	}
	if len(rv.Value) != 8 {
		return 0, ErrTruncatedInput
	}
	return DateTime(int64(binary.LittleEndian.Uint64(rv.Value))), nil
}

// Time decodes a TypeDateTime (0x09) RawValue as a UTC time.Time.
func (rv RawValue) Time() (time.Time, error) {
	dt, err := rv.DateTime()
	if err != nil {
		return time.Time{}, err
	}
	return dt.Time(), nil
}

// Timestamp decodes a TypeTimestamp (0x11) RawValue.
func (rv RawValue) Timestamp() (Timestamp, error) {
	if rv.Type != TypeTimestamp {
		return Timestamp{}, ErrTypeMismatch
	}
	if len(rv.Value) != 8 {
		return Timestamp{}, ErrTruncatedInput
	}
	inc := binary.LittleEndian.Uint32(rv.Value[0:4])
	sec := binary.LittleEndian.Uint32(rv.Value[4:8])
	return Timestamp{T: sec, I: inc}, nil
}

// Decimal128 decodes a TypeDecimal128 (0x13) RawValue.
func (rv RawValue) Decimal128() (Decimal128, error) {
	if rv.Type != TypeDecimal128 {
		return Decimal128{}, ErrTypeMismatch
	}
	if len(rv.Value) != 16 {
		return Decimal128{}, ErrTruncatedInput
	}
	var b [16]byte
	copy(b[:], rv.Value)
	return Decimal128FromWireBytes(b), nil
}

// BinaryView returns a Binary whose Data slice borrows directly from rv.Value without copying.
// Automatically unwraps the 4-byte inner length header for SubtypeBinaryOld (0x02).
func (rv RawValue) BinaryView() (Binary, error) {
	if rv.Type != TypeBinary {
		return Binary{}, ErrTypeMismatch
	}
	if len(rv.Value) < 5 {
		return Binary{}, ErrTruncatedInput
	}
	n := int(int32(binary.LittleEndian.Uint32(rv.Value[0:4])))
	if n < 0 || 5+n != len(rv.Value) {
		return Binary{}, ErrInvalidBinarySubtype
	}
	sub := rv.Value[4]
	payload := rv.Value[5 : 5+n]
	if sub == SubtypeBinaryOld {
		if n < 4 || int(int32(binary.LittleEndian.Uint32(payload[0:4]))) != n-4 {
			return Binary{}, ErrInvalidBinarySubtype
		}
		payload = payload[4:]
	}
	return Binary{Subtype: sub, Data: payload}, nil
}

// Binary decodes a TypeBinary (0x05) RawValue into an owned Binary value.
func (rv RawValue) Binary() (Binary, error) {
	bv, err := rv.BinaryView()
	if err != nil {
		return Binary{}, err
	}
	return bv.Clone(), nil
}

// Regex decodes a TypeRegex (0x0B) RawValue.
func (rv RawValue) Regex() (Regex, error) {
	if rv.Type != TypeRegex {
		return Regex{}, ErrTypeMismatch
	}
	p := bytes.IndexByte(rv.Value, 0x00)
	if p < 0 {
		return Regex{}, ErrTruncatedInput
	}
	rest := rv.Value[p+1:]
	o := bytes.IndexByte(rest, 0x00)
	if o < 0 || p+1+o+1 != len(rv.Value) {
		return Regex{}, ErrInvalidDocument
	}
	return Regex{
		Pattern: string(rv.Value[:p]),
		Options: string(rest[:o]),
	}, nil
}

// JavaScript decodes a TypeJavaScript (0x0D) RawValue.
func (rv RawValue) JavaScript() (JavaScript, error) {
	if rv.Type != TypeJavaScript {
		return "", ErrTypeMismatch
	}
	if len(rv.Value) < 5 {
		return "", ErrTruncatedInput
	}
	n := int(int32(binary.LittleEndian.Uint32(rv.Value[0:4])))
	if n < 1 || 4+n != len(rv.Value) || rv.Value[len(rv.Value)-1] != 0x00 {
		return "", ErrInvalidDocument
	}
	return JavaScript(rv.Value[4 : 4+n-1]), nil
}

// Symbol decodes a deprecated TypeSymbol (0x0E) RawValue.
func (rv RawValue) Symbol() (Symbol, error) {
	if rv.Type != TypeSymbol {
		return "", ErrTypeMismatch
	}
	if len(rv.Value) < 5 {
		return "", ErrTruncatedInput
	}
	n := int(int32(binary.LittleEndian.Uint32(rv.Value[0:4])))
	if n < 1 || 4+n != len(rv.Value) || rv.Value[len(rv.Value)-1] != 0x00 {
		return "", ErrInvalidDocument
	}
	return Symbol(rv.Value[4 : 4+n-1]), nil
}

// DBPointer decodes a deprecated TypeDBPointer (0x0C) RawValue.
func (rv RawValue) DBPointer() (DBPointer, error) {
	if rv.Type != TypeDBPointer {
		return DBPointer{}, ErrTypeMismatch
	}
	if len(rv.Value) < 17 {
		return DBPointer{}, ErrTruncatedInput
	}
	n := int(int32(binary.LittleEndian.Uint32(rv.Value[0:4])))
	if n < 1 || 4+n+12 != len(rv.Value) || rv.Value[4+n-1] != 0x00 {
		return DBPointer{}, ErrInvalidDocument
	}
	var oid ObjectID
	copy(oid[:], rv.Value[4+n:4+n+12])
	return DBPointer{
		DB:      string(rv.Value[4 : 4+n-1]),
		Pointer: oid,
	}, nil
}

// CodeWithScopeRaw extracts the JavaScript string and raw scope document from a TypeCodeWithScope (0x0F).
func (rv RawValue) CodeWithScopeRaw() (code string, scope Raw, err error) {
	if rv.Type != TypeCodeWithScope {
		return "", nil, ErrTypeMismatch
	}
	if len(rv.Value) < 14 {
		return "", nil, ErrTruncatedInput
	}
	totalLen := int(int32(binary.LittleEndian.Uint32(rv.Value[0:4])))
	if totalLen != len(rv.Value) {
		return "", nil, ErrInvalidDocument
	}
	strLen := int(int32(binary.LittleEndian.Uint32(rv.Value[4:8])))
	if strLen < 1 || 8+strLen > len(rv.Value)-5 || rv.Value[8+strLen-1] != 0x00 {
		return "", nil, ErrInvalidDocument
	}
	code = string(rv.Value[8 : 8+strLen-1])
	scope = Raw(rv.Value[8+strLen:])
	return code, scope, nil
}

// Document returns the borrowed Raw view of a TypeEmbeddedDoc (0x03), or nil if not an embedded document.
func (rv RawValue) Document() Raw {
	if rv.Type != TypeEmbeddedDoc || len(rv.Value) < 5 {
		return nil
	}
	return Raw(rv.Value)
}

// DocumentOK returns the borrowed Raw view of a TypeEmbeddedDoc (0x03) and true, or (nil, false).
func (rv RawValue) DocumentOK() (Raw, bool) {
	if rv.Type != TypeEmbeddedDoc || len(rv.Value) < 5 {
		return nil, false
	}
	return Raw(rv.Value), true
}

// Array returns the borrowed Raw view of a TypeArray (0x04), or nil if not an array.
func (rv RawValue) Array() Raw {
	if rv.Type != TypeArray || len(rv.Value) < 5 {
		return nil
	}
	return Raw(rv.Value)
}

// ArrayOK returns the borrowed Raw view of a TypeArray (0x04) and true, or (nil, false).
func (rv RawValue) ArrayOK() (Raw, bool) {
	if rv.Type != TypeArray || len(rv.Value) < 5 {
		return nil, false
	}
	return Raw(rv.Value), true
}

// StringValueOK decodes a TypeString (0x02) RawValue into a Go string and true, or ("", false).
func (rv RawValue) StringValueOK() (string, bool) {
	s, err := rv.StringValue()
	return s, err == nil
}

// BooleanOK decodes a TypeBoolean (0x08) RawValue into a bool and true, or (false, false).
func (rv RawValue) BooleanOK() (bool, bool) {
	b, err := rv.Boolean()
	return b, err == nil
}

// Int32OK decodes a TypeInt32 (0x10) RawValue into an int32 and true, or (0, false).
func (rv RawValue) Int32OK() (int32, bool) {
	v, err := rv.Int32()
	return v, err == nil
}

// Int64OK decodes a TypeInt64 (0x12) RawValue into an int64 and true, or (0, false).
func (rv RawValue) Int64OK() (int64, bool) {
	v, err := rv.Int64()
	return v, err == nil
}

// DoubleOK decodes a TypeDouble (0x01) RawValue into a float64 and true, or (0, false).
func (rv RawValue) DoubleOK() (float64, bool) {
	v, err := rv.Double()
	return v, err == nil
}

// ObjectIDOK decodes a TypeObjectID (0x07) RawValue and true, or (NilObjectID, false).
func (rv RawValue) ObjectIDOK() (ObjectID, bool) {
	v, err := rv.ObjectID()
	return v, err == nil
}

// DateTimeOK decodes a TypeDateTime (0x09) RawValue and true, or (0, false).
func (rv RawValue) DateTimeOK() (DateTime, bool) {
	v, err := rv.DateTime()
	return v, err == nil
}

// TimestampOK decodes a TypeTimestamp (0x11) RawValue and true, or (Timestamp{}, false).
func (rv RawValue) TimestampOK() (Timestamp, bool) {
	v, err := rv.Timestamp()
	return v, err == nil
}

// Unmarshal decodes rv directly into dst using DefaultRegistry and DefaultLimits.
func (rv RawValue) Unmarshal(dst any) error {
	return UnmarshalValue(rv.Type, rv.Value, dst)
}
