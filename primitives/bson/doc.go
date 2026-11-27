// Package bson implements a complete, high-performance, security-hardened,
// 100% zero-third-party-dependency BSON 1.1 and MongoDB Extended JSON v2
// serialization engine for Go.
//
// As an independent RawGo standalone primitive ("Go Extended"), package bson
// relies exclusively on the Go standard library and operates with zero sibling
// RawGo dependencies, zero package init() side effects, and zero background
// goroutines.
//
// # Core Capabilities
//
//   - Complete BSON 1.1 wire type coverage: Double (0x01), UTF-8 String (0x02),
//     Embedded Document (0x03), Array (0x04), Binary (0x05, subtypes 0x00–0x09
//     and user-defined 0x80–0xFF, including Subtype 0x02 legacy inner-length
//     framing and RFC 4122 UUIDs), Undefined (0x06), ObjectID (0x07), Boolean
//     (0x08), UTC DateTime (0x09), Null (0x0A), Regular Expression (0x0B),
//     DBPointer (0x0C), JavaScript (0x0D), Symbol (0x0E), CodeWithScope (0x0F),
//     Int32 (0x10), Timestamp (0x11), Int64 (0x12), IEEE 754-2008 Decimal128
//     BID (0x13), MinKey (0xFF), and MaxKey (0x7F).
//   - Document and value serialization: Marshal, MarshalAppend, Unmarshal,
//     MarshalValue, UnmarshalValue, ordered D/E documents, unordered M maps,
//     A arrays, reflection-cached Go struct mapping with configurable tags
//     (`bson:"name,omitempty,omitzero,minsize,truncate,inline"`), custom
//     Marshaler/Unmarshaler and ValueMarshaler/ValueUnmarshaler interfaces, and
//     custom Registry type codecs.
//   - Zero-copy Raw BSON operations: Raw, RawElement, RawValue, allocation-free
//     RawIterator, nested path Lookup, array Index, selective decoding, and
//     RawBuilder single-pass wire construction.
//   - Canonical and Relaxed Extended JSON v2: MarshalExtJSON,
//     MarshalExtJSONIndent, UnmarshalExtJSON, Raw.ToExtJSON, and
//     ParseExtJSONToRaw preserving document field order and duplicate-key
//     fidelity.
//   - Untrusted input hardening: configurable Limits (MaxDocumentSize default
//     16 MiB, MaxDepth default 100, MaxElements, MaxAllocationBytes, strict
//     cstring NUL validation, UTF-8 validation, strict 0x00/0x01 booleans, and
//     recursion/cycle detection).
//
// # Buffer Ownership and Lifetime
//
// Functions returning RawValue or borrowed string/byte slices on Raw (such as
// Raw.Lookup, RawIterator, and RawValue.StringBytes) reference the underlying
// Raw byte slice without copying for zero-allocation inspection. Callers that
// retain extracted values after mutating or recycling the backing buffer must
// call Raw.Clone(), RawValue.Clone(), or decode into owned Go types (such as
// RawValue.StringValue() or Unmarshal).
package bson
