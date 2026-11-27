# Changelog — `rawgo-bson`

All notable changes to `rawgo-bson` are documented in this file.
This module adheres to [Semantic Versioning 2.0.0](https://semver.org/).

## [v0.1.0] — 2026-11-03 (Local Release Candidate — Pre-Publication)

### Added
- **Complete BSON 1.1 Wire Engine**: Binary encoding, decoding, and strict wire validation across all 21 BSON 1.1 element types (`0x01`–`0x13`, `0xFF`, `0x7F`), including deprecated legacy types (`Undefined`, `DBPointer`, `Symbol`, `CodeWithScope`) and binary subtypes `0x00`–`0x09` and `0x80`–`0xFF`.
- **12-Byte `ObjectID` (`objectid.go`)**: Lazy `sync.Once` CSPRNG process-unique initialization, atomic 24-bit counter, zero-allocation hex parsing/formatting, and `TextMarshaler`/`JSON`/`BinaryMarshaler` support.
- **IEEE 754-2008 `Decimal128` (`decimal128.go`)**: Pure-stdlib 128-bit Binary Integer Decimal implementation via `math/bits` supporting exact 34-digit parsing (`ParseDecimal128`), half-even rounding (`ParseDecimal128Rounded`), `to-scientific-string` formatting, `BigInt` conversion, total numeric comparison (`Cmp`), `NaN`/`sNaN`/`±Infinity`, signed zero, clamping, and non-canonical BID handling.
- **Zero-Allocation Raw Operations (`raw.go`, `writer.go`)**: `Raw`, `RawElement`, `RawValue`, `RawIterator`, nested `Lookup`, `Index`, `Validate`/`ValidateWithLimits`, `BinaryView` (`0x02` unwrapping), and zero-reflection stack-framed `RawBuilder`.
- **Struct & Custom Codecs (`codec.go`, `struct_codec.go`)**: `Marshal`, `MarshalAppend`, `MarshalWithOptions`, `MarshalValue`, `Unmarshal`, `UnmarshalWithLimits`, `UnmarshalWithOptions`, `UnmarshalValue`, `structPlan` caching (`omitempty`, `omitzero`, `minsize`, `truncate`, `inline`, `-`), cycle detection (`ErrCycleDetected`), `Marshaler`/`Unmarshaler`, `ValueMarshaler`/`ValueUnmarshaler`, and thread-safe `*Registry` + `ValueCodec`/`ValueCodecFuncs`.
- **Streaming I/O (`stream.go`)**: `Encoder` and pre-allocation-guarded chunked `Decoder` over `io.Writer` and `io.Reader`.
- **MongoDB Extended JSON v2 (`extjson.go`)**: Order-preserving and duplicate-key-preserving Canonical and Relaxed Extended JSON v2 (`MarshalExtJSON`, `MarshalExtJSONIndent`, `UnmarshalExtJSON`, `ParseExtJSONToRaw`, `Raw.ToExtJSON`).
- **Security & Qualification Suite**: `DefaultLimits()` and `StrictLimits()`, official BSON corpus & Decimal128 test vectors, 3 fuzz targets, concurrency/race tests, and standard-library comparative benchmarks.
