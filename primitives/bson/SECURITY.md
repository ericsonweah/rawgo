# Security, Robustness & Untrusted Input Hardening (`rawgo-bson`)

`rawgo-bson` treats every incoming BSON byte slice, `io.Reader` stream, and Extended JSON payload as untrusted external input. No malformed wire input can trigger a panic, out-of-bounds slice read, unbounded pre-allocation OOM, or infinite recursion.

---

## 1. Threat Model & Protections Implemented

| Threat / Malformed Input Vector | Mitigation in `rawgo-bson` | Returned Error |
| :--- | :--- | :--- |
| **Spoofed 2 GiB wire document size header** (`0x7FFFFFFF`) on streaming `Decoder` | `Decoder` reads only the 4-byte `int32` size header first, checks `[5, MaxDocumentSize]`, and rejects oversized headers **before** allocating buffer capacity. Remainder reads are chunked (up to 64 KiB growth steps) so truncated TCP streams cannot pre-allocate 16 MiB upfront. | `ErrDocumentTooLarge` / `ErrInvalidLength` |
| **Deeply nested documents/arrays** causing Go goroutine stack exhaustion | Explicit `depth` counter enforced on every `Raw.ValidateWithLimits`, `UnmarshalWithLimits`, `MarshalWithOptions`, and `ParseExtJSONToRaw` recursion step. | `ErrMaxDepthExceeded` |
| **Element-flood ("billion fields" small-doc DoS)** | `MaxElementCount` caps total elements visited across a document tree (`100,000` default; `10,000` in `StrictLimits()`). | `ErrMaxElements` |
| **Negative or integer-overflowing inner string/binary/CodeWithScope lengths** | 64-bit bounds arithmetic checks `offset + length <= docEnd` and rejects negative `int32` lengths before slicing. | `ErrInvalidLength` / `ErrUnexpectedEOF` |
| **Missing trailing `0x00` or trailing garbage bytes** | Document size must match `len(data)` (for `Unmarshal`/`Validate`) and end with `0x00`. | `ErrTrailingBytes` / `ErrInvalidDocument` |
| **Embedded NUL (`\x00`) in element keys or regex patterns/options** | Validated during encoding (`writeCString`) to prevent wire key-splitting injection, and scanned during wire decoding. | `ErrEmbeddedNullKey` / `ErrEmbeddedNullRegex` |
| **Invalid UTF-8 in keys, strings, symbols, or JS code** | Enforced by default (`ValidateStringsUTF8: true`) via stdlib `unicode/utf8.Valid`. | `ErrInvalidUTF8` |
| **Non-canonical boolean wire byte (`0x02`–`0xFF`)** | Strictly rejects any byte other than `0x00` or `0x01`. | `ErrInvalidBoolean` |
| **Malformed `SubtypeBinaryOld` (`0x02`) inner length** | Verifies outer `len >= 4` and inner `int32 == outer - 4`. | `ErrInvalidBinarySub02` |
| **Duplicate keys exploited for ACL/validator confusion** | `StrictLimits()` sets `RejectDuplicateKeys: true`, rejecting duplicate keys at any document depth. | `ErrDuplicateKey` |
| **Silent numeric truncation / uint64 overflow** | `uint64 > math.MaxInt64`, `int64` overflowing `int32`/`int16`/`int8`, or fractional `float64` into integer (without `,truncate`) fail explicitly. | `ErrIntegerOverflow` |
| **Cyclic Go pointers, maps, or slices during `Marshal`** | Depth-indexed active pointer stack (`pushPtr`/`popPtr`) detects cycles across pointers, `map[string]any`, and slices deterministically. | `ErrCycleDetected` |

---

## 2. `DefaultLimits()` vs. `StrictLimits()`

Configure boundaries per call (`ValidateWithLimits`, `UnmarshalWithLimits`, `MarshalWithOptions`) or on streaming `Encoder`/`Decoder`:

| Limit Field | `DefaultLimits()` | `StrictLimits()` |
| :--- | :--- | :--- |
| `MaxDocumentSize` | `16 MiB` (`16,777,216` B) | `4 MiB` (`4,194,304` B) |
| `MaxDepth` | `100` | `32` |
| `MaxElementCount` | `100,000` | `10,000` |
| `ValidateStringsUTF8` | `true` | `true` |
| `RejectDuplicateKeys` | `false` | `true` |
| `DisallowUnknownFields` | `false` | `true` |
| `ValidateUUIDLength` | `false` | `true` (Subtype `0x04` must be 16 B) |

---

## 3. Continuous Fuzzing Verification

`primitives/bson/fuzz_test.go` includes three native Go fuzz targets exercising untrusted binary wire frames, `Decimal128` strings/16-byte payloads, and Extended JSON v2 inputs:

```sh
cd primitives/bson
GOWORK=off GOPROXY=off go test -fuzz=FuzzRawValidateAndDecode -fuzztime=10s .
GOWORK=off GOPROXY=off go test -fuzz=FuzzDecimal128ParseAndWire -fuzztime=10s .
GOWORK=off GOPROXY=off go test -fuzz=FuzzExtJSONParse -fuzztime=10s .
```
