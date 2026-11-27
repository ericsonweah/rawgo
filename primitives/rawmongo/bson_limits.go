// Provenance: First-party RawGo BSON 1.1 implementation incorporated from primitives/bson/limits.go
// and maintained independently within github.com/ericsonweah/rawgo/primitives/rawmongo per AGENTS.md.
package rawmongo

// Default security and specification limits for BSON validation, decoding, and encoding.
const (
	// DefaultMaxDocumentSize is 16 MiB (16,777,216 bytes), matching MongoDB's standard BSON document size limit.
	DefaultMaxDocumentSize = 16 * 1024 * 1024

	// DefaultMaxDepth is the default maximum nested document/array recursion depth (100 levels, matching MongoDB).
	DefaultMaxDepth = 100

	// DefaultMaxElements is the default maximum element count per document/array.
	DefaultMaxElements = 100_000

	// DefaultMaxAllocationBytes bounds single-value heap allocations during decoding (16 MiB default).
	DefaultMaxAllocationBytes = 16 * 1024 * 1024
)

// Limits configures structural, security, and coercion policies for BSON validation,
// decoding, and encoding. A zero-value Limits is normalized via normalized() to safe defaults.
type Limits struct {
	// MaxDocumentSize bounds the maximum byte length of a BSON document (default: 16 MiB).
	MaxDocumentSize int

	// MaxDepth bounds nested document/array/pointer depth during validation, decoding, and encoding (default: 100).
	MaxDepth int

	// MaxElements bounds the number of elements in any single BSON document or array (default: 100,000).
	MaxElements int

	// MaxAllocationBytes bounds individual slice/string/map allocation sizes during decoding (default: 16 MiB).
	MaxAllocationBytes int

	// DisableUTF8Validation disables strict UTF-8 checking on BSON strings, keys, symbols, and JS code.
	// By default (false), all strings and keys are strictly validated as valid UTF-8 per BSON 1.1.
	DisableUTF8Validation bool

	// RejectDuplicateKeys causes validation and decoding to reject documents containing duplicate element keys.
	RejectDuplicateKeys bool

	// AllowTrailingBytes allows Unmarshal and Raw.ValidateWithLimits to stop at the end of the first
	// root document without rejecting extra bytes following it in the input slice.
	AllowTrailingBytes bool

	// ValidateUUIDLength requires Binary SubtypeUUID (0x04) payloads to be strictly 16 bytes.
	ValidateUUIDLength bool

	// AllowTruncatingDoubles permits decoding fractional float64 BSON Doubles into Go integer targets
	// by truncating toward zero (equivalent to applying the `,truncate` struct tag globally).
	AllowTruncatingDoubles bool

	// RejectUnknownFields causes struct decoding to return an error when an incoming BSON element
	// does not match any exported struct field or inline map/struct target.
	RejectUnknownFields bool

	// SortMapKeys sorts Go map keys lexicographically during Marshal for deterministic binary output.
	SortMapKeys bool

	// DefaultIntsToMinSize encodes int/int64/uint/uint32/uint64 values that fit in int32 as BSON Int32 (0x10).
	DefaultIntsToMinSize bool

	// NilMapAsEmpty encodes nil Go maps as empty BSON documents ({}) instead of BSON Null (0x0A).
	NilMapAsEmpty bool

	// NilSliceAsEmpty encodes nil Go slices (except []byte) as empty BSON arrays ([]) instead of BSON Null (0x0A).
	NilSliceAsEmpty bool

	// NilByteSliceAsEmpty encodes nil []byte as empty Binary(0x00, "") instead of BSON Null (0x0A).
	NilByteSliceAsEmpty bool

	// ZeroStructsOnDecode zeroes destination struct values before applying BSON elements.
	ZeroStructsOnDecode bool
}

// DefaultLimits returns the standard MongoDB-compatible security and serialization limits:
// 16 MiB MaxDocumentSize, 100 MaxDepth, 100,000 MaxElements, 16 MiB MaxAllocationBytes,
// strict UTF-8 validation enabled, strict boolean validation, and trailing-byte rejection.
func DefaultLimits() Limits {
	return Limits{
		MaxDocumentSize:    DefaultMaxDocumentSize,
		MaxDepth:           DefaultMaxDepth,
		MaxElements:        DefaultMaxElements,
		MaxAllocationBytes: DefaultMaxAllocationBytes,
	}
}

// StrictLimits returns hardened limits suited for untrusted internet-facing endpoints:
// 4 MiB MaxDocumentSize, 32 MaxDepth, 10,000 MaxElements, duplicate-key rejection,
// unknown-field rejection, and strict 16-byte Subtype 0x04 UUID enforcement.
func StrictLimits() Limits {
	return Limits{
		MaxDocumentSize:     4 * 1024 * 1024,
		MaxDepth:            32,
		MaxElements:         10_000,
		MaxAllocationBytes:  4 * 1024 * 1024,
		RejectDuplicateKeys: true,
		ValidateUUIDLength:  true,
		RejectUnknownFields: true,
	}
}

func (l Limits) normalized() Limits {
	if l.MaxDocumentSize <= 0 {
		l.MaxDocumentSize = DefaultMaxDocumentSize
	}
	if l.MaxDepth <= 0 {
		l.MaxDepth = DefaultMaxDepth
	}
	if l.MaxElements <= 0 {
		l.MaxElements = DefaultMaxElements
	}
	if l.MaxAllocationBytes <= 0 {
		l.MaxAllocationBytes = l.MaxDocumentSize
	}
	return l
}
