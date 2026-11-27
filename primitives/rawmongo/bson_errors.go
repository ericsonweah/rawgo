// Provenance: First-party RawGo BSON 1.1 implementation incorporated from primitives/bson/errors.go
// and maintained independently within github.com/ericsonweah/rawgo/primitives/rawmongo per AGENTS.md.
package rawmongo

import (
	"errors"
	"fmt"
	"reflect"
)

// Sentinel errors returned by BSON validation, encoding, decoding, and Extended JSON operations.
// Callers can inspect errors programmatically using errors.Is and errors.As.
var (
	// ErrInvalidDocument indicates malformed BSON document framing, length header, or missing 0x00 terminator.
	ErrInvalidDocument = errors.New("bson: invalid document framing")

	// ErrTruncatedInput indicates a BSON payload or element ended before its declared length or terminator.
	ErrTruncatedInput = errors.New("bson: unexpected end of input")

	// ErrTrailingBytes indicates extra unread bytes followed a top-level BSON document when AllowTrailingBytes is false.
	ErrTrailingBytes = errors.New("bson: unexpected trailing bytes after document")

	// ErrDocumentTooLarge indicates a document exceeded Limits.MaxDocumentSize.
	ErrDocumentTooLarge = errors.New("bson: document exceeds maximum allowed size")

	// ErrMaxDepthExceeded indicates nested documents/arrays or Go values exceeded Limits.MaxDepth.
	ErrMaxDepthExceeded = errors.New("bson: nesting depth exceeds maximum allowed limit")

	// ErrMaxElementsExceeded indicates a document or array exceeded Limits.MaxElements.
	ErrMaxElementsExceeded = errors.New("bson: element count exceeds maximum allowed limit")

	// ErrAllocationLimitExceeded indicates decoding would allocate more than Limits.MaxAllocationBytes.
	ErrAllocationLimitExceeded = errors.New("bson: payload exceeds maximum allowed allocation size")

	// ErrEmbeddedNull indicates a BSON cstring (field name, regex pattern, or regex options) contained a 0x00 byte.
	ErrEmbeddedNull = errors.New("bson: embedded NUL byte in cstring")

	// ErrInvalidUTF8 indicates a BSON string, symbol, JavaScript code, or key contained invalid UTF-8 bytes.
	ErrInvalidUTF8 = errors.New("bson: invalid UTF-8 sequence")

	// ErrInvalidBoolean indicates a BSON boolean byte was neither 0x00 nor 0x01.
	ErrInvalidBoolean = errors.New("bson: invalid boolean byte (must be 0x00 or 0x01)")

	// ErrInvalidType indicates an unknown or unsupported BSON element type code.
	ErrInvalidType = errors.New("bson: unsupported or invalid BSON type code")

	// ErrInvalidBinarySubtype indicates a malformed BSON binary payload (e.g., negative length, invalid 0x02 inner length, or non-16-byte UUID when strict).
	ErrInvalidBinarySubtype = errors.New("bson: invalid binary subtype payload")

	// ErrDuplicateKey indicates duplicate field names were encountered when Limits.RejectDuplicateKeys is enabled.
	ErrDuplicateKey = errors.New("bson: duplicate document key")

	// ErrIntegerOverflow indicates an integer or float conversion would overflow or silently lose fractional precision.
	ErrIntegerOverflow = errors.New("bson: numeric conversion overflow or precision loss")

	// ErrCycleDetected indicates a self-referential pointer, map, or slice cycle during encoding.
	ErrCycleDetected = errors.New("bson: pointer cycle detected in Go value")

	// ErrNilDecodeTarget indicates Unmarshal or UnmarshalValue was given a nil or non-pointer destination.
	ErrNilDecodeTarget = errors.New("bson: decode target must be a non-nil pointer or map")

	// ErrNonDocumentValue indicates Marshal or Unmarshal was given a scalar/array Go type that cannot represent a BSON document.
	ErrNonDocumentValue = errors.New("bson: top-level value must represent a BSON document (use MarshalValue/UnmarshalValue for scalars or arrays)")

	// ErrKeyNotFound indicates Raw.Lookup or D.Lookup did not find the requested element path.
	ErrKeyNotFound = errors.New("bson: element key not found")

	// ErrIndexOutOfBounds indicates Raw.Index was given a negative or out-of-range array index.
	ErrIndexOutOfBounds = errors.New("bson: array index out of bounds")

	// ErrTypeMismatch indicates a RawValue accessor or Unmarshal target was incompatible with the BSON wire type.
	ErrTypeMismatch = errors.New("bson: BSON type incompatible with target Go type")

	// ErrInvalidHexObjectID indicates an ObjectID hex string was not exactly 24 valid hexadecimal characters.
	ErrInvalidHexObjectID = errors.New("bson: ObjectID hex string must be exactly 24 hexadecimal characters")

	// ErrInvalidUUID indicates a UUID string or binary payload was not a valid 16-byte RFC 4122 UUID.
	ErrInvalidUUID = errors.New("bson: invalid RFC 4122 UUID")

	// ErrDecimal128Syntax indicates a Decimal128 string had invalid syntax.
	ErrDecimal128Syntax = errors.New("bson: invalid Decimal128 string syntax")

	// ErrDecimal128Range indicates a Decimal128 value overflowed or underflowed IEEE 754-2008 decimal128 exponent bounds.
	ErrDecimal128Range = errors.New("bson: Decimal128 value out of representable exponent range")

	// ErrDecimal128Inexact indicates exact Decimal128 parsing would lose non-zero significant digits beyond 34 digits.
	ErrDecimal128Inexact = errors.New("bson: Decimal128 string exceeds 34 significant digits (inexact)")

	// ErrExtJSONSyntax indicates malformed JSON or invalid Extended JSON v2 type wrapper structure.
	ErrExtJSONSyntax = errors.New("bson: invalid Extended JSON syntax or wrapper")
)

// WireError provides byte-offset and element-path context for wire validation and decoding failures.
type WireError struct {
	Offset int
	Key    string
	Type   Type
	Kind   error
	Detail string
}

func (e *WireError) Error() string {
	if e.Key != "" {
		if e.Detail != "" {
			return fmt.Sprintf("%v at offset %d (key %q, type 0x%02x): %s", e.Kind, e.Offset, e.Key, byte(e.Type), e.Detail)
		}
		return fmt.Sprintf("%v at offset %d (key %q, type 0x%02x)", e.Kind, e.Offset, e.Key, byte(e.Type))
	}
	if e.Detail != "" {
		return fmt.Sprintf("%v at offset %d: %s", e.Kind, e.Offset, e.Detail)
	}
	return fmt.Sprintf("%v at offset %d", e.Kind, e.Offset)
}

func (e *WireError) Unwrap() error { return e.Kind }

// DecodeError describes a failure to decode a BSON value into a specific Go type or struct field.
type DecodeError struct {
	Field    string
	BSONType Type
	GoType   reflect.Type
	Kind     error
	Detail   string
}

func (e *DecodeError) Error() string {
	prefix := "bson: decode"
	if e.Field != "" {
		prefix = fmt.Sprintf("bson: decode field %q", e.Field)
	}
	if e.GoType != nil {
		prefix = fmt.Sprintf("%s (BSON %s -> Go %s)", prefix, e.BSONType, e.GoType)
	} else if e.BSONType != 0 {
		prefix = fmt.Sprintf("%s (BSON %s)", prefix, e.BSONType)
	}
	if e.Detail != "" {
		return fmt.Sprintf("%s: %v (%s)", prefix, e.Kind, e.Detail)
	}
	return fmt.Sprintf("%s: %v", prefix, e.Kind)
}

func (e *DecodeError) Unwrap() error { return e.Kind }

// EncodeError describes a failure to encode a Go value or struct field into BSON.
type EncodeError struct {
	Field  string
	GoType reflect.Type
	Kind   error
	Detail string
}

func (e *EncodeError) Error() string {
	prefix := "bson: encode"
	if e.Field != "" {
		prefix = fmt.Sprintf("bson: encode field %q", e.Field)
	}
	if e.GoType != nil {
		prefix = fmt.Sprintf("%s (%s)", prefix, e.GoType)
	}
	if e.Detail != "" {
		return fmt.Sprintf("%s: %v (%s)", prefix, e.Kind, e.Detail)
	}
	return fmt.Sprintf("%s: %v", prefix, e.Kind)
}

func (e *EncodeError) Unwrap() error { return e.Kind }
