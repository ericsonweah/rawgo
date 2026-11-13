# `rawgo-bson` — Zero-Dependency BSON 1.1 & Extended JSON v2 Serialization Primitive

`rawgo-bson` (`package bson`, local module `github.com/ericsonweah/rawgo/primitives/bson`) is a comprehensive, standards-compliant, high-performance, 100% zero-third-party-dependency BSON 1.1 and MongoDB Extended JSON v2 serialization engine for Go.

Built on the **RawGo ("Go Extended")** philosophy, `rawgo-bson` extends Go's native standard library with complete BSON binary wire serialization, IEEE 754-2008 128-bit Binary Integer Decimal (`Decimal128`), 12-byte MongoDB `ObjectID`, zero-allocation raw document inspection and construction, reflection-cached struct codecs, streaming `io.Reader`/`io.Writer` pipelines, and Canonical/Relaxed Extended JSON v2—all with **zero external runtime, test, or build dependencies**.

---

## Philosophy & Architectural Guarantees

1. **100% Zero Third-Party Dependencies**: Uses exclusively the Go standard library (`go 1.27`) and RawGo-owned code. Does not import `go.mongodb.org/mongo-driver`, `golang.org/x/*`, CGo, or vendored external packages.
2. **Complete Standalone Independence**: Operates without RawGo MVC, sibling RawGo primitives, DI containers, or hidden runtime state. Zero `init()` side effects and zero background goroutines.
3. **Guaranteed Binary Interoperability + Developer Freedom**: Produces and consumes exact BSON 1.1 wire bytes and Extended JSON v2 documents compatible with MongoDB servers, `mongodump`/`bsondump`, and the official MongoDB Go driver. Applications remain completely free to use `go.mongodb.org/mongo-driver` alongside `rawgo-bson`.
4. **Same Primitive Everywhere**: RawGo MVC composes this exact standalone module via its public API (`BSONCacheCodec`, HTTP `application/bson` negotiation, table BSON import/export, and `rawgo bson-inspect`) with zero forked code.

---

## Installation & Standalone Usage

Until public module hosting is finalized by the repository owner, consume `rawgo-bson` locally via Go module resolution or build directly inside the module:

```go
// In a consuming Go application's go.mod (local pre-publication resolution):
require github.com/ericsonweah/rawgo/primitives/bson v0.1.0
replace github.com/ericsonweah/rawgo/primitives/bson => ../path/to/RawGo/primitives/bson
```

Verify standalone isolation with no workspace, network, or CGo:

```sh
cd primitives/bson
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -race ./...
```

---

## Quick Start

### 1. Struct Encoding & Decoding (`Marshal` / `Unmarshal`)

```go
package main

import (
	"fmt"
	"time"

	"github.com/ericsonweah/rawgo/primitives/bson"
)

type Order struct {
	ID        bson.ObjectID   `bson:"_id"`
	SKU       string          `bson:"sku"`
	Quantity  int             `bson:"qty,minsize"`
	Total     bson.Decimal128 `bson:"total"`
	Tags      []string        `bson:"tags,omitempty"`
	CreatedAt time.Time       `bson:"created_at"`
}

func main() {
	in := Order{
		ID:        bson.NewObjectID(),
		SKU:       "RG-900",
		Quantity:  4,
		Total:     bson.MustParseDecimal128("1499.95"),
		Tags:      []string{"priority", "verified"},
		CreatedAt: time.Now().UTC(),
	}

	wire, err := bson.Marshal(in)
	if err != nil {
		panic(err)
	}

	var out Order
	if err := bson.Unmarshal(wire, &out); err != nil {
		panic(err)
	}
	fmt.Println(out.ID.Hex(), out.SKU, out.Total.String())
}
```

### 2. Zero-Allocation Raw Document Inspection & Construction

```go
// Construct BSON directly without reflection (0 heap allocations with preallocated slice):
rb := bson.NewRawBuilder(make([]byte, 0, 128))
rb.AppendString("service", "payments")
rb.BeginDocument("metrics")
rb.AppendInt64("p99_us", 840)
rb.EndDocument()
raw, err := rb.Finish()

// Validate untrusted wire bytes before field extraction (0 B/op, 0 allocs/op):
if err := raw.Validate(); err != nil {
	panic(err)
}

// Nested lookup without decoding intermediate maps or structs (0 B/op, 0 allocs/op):
val, err := raw.Lookup("metrics", "p99_us")
if err == nil {
	us, _ := val.Int64()
	_ = us // 840
}
```

---

## Complete BSON 1.1 Type Reference

`rawgo-bson` implements all 21 BSON 1.1 element types (current and deprecated legacy types for lossless wire round-tripping):

| Wire Byte | Constant | BSON Type | Idiomatic Go Representation |
| :--- | :--- | :--- | :--- |
| `0x01` | `TypeDouble` | 64-bit IEEE 754 float | `float64` (`float32` encodes as `TypeDouble`) |
| `0x02` | `TypeString` | UTF-8 string | `string`, `*url.URL`, `encoding.TextMarshaler` |
| `0x03` | `TypeEmbeddedDoc` | Embedded document | `struct`, `bson.D`, `bson.M`, `map[string]T`, `bson.Raw` |
| `0x04` | `TypeArray` | Array | `[]T`, `[N]T`, `bson.A` |
| `0x05` | `TypeBinary` | Binary data + subtype | `[]byte` (Subtype `0x00`), `bson.Binary`, `bson.UUID` (`0x04`) |
| `0x06` | `TypeUndefined` | Undefined *(deprecated)* | `bson.Undefined` |
| `0x07` | `TypeObjectID` | 12-byte ObjectID | `bson.ObjectID` |
| `0x08` | `TypeBoolean` | Boolean (`0x00` / `0x01`) | `bool` |
| `0x09` | `TypeDateTime` | UTC milliseconds since epoch | `time.Time` (truncated to ms UTC), `bson.DateTime` |
| `0x0A` | `TypeNull` | Null | `bson.Null`, `nil` pointers/maps/slices (configurable) |
| `0x0B` | `TypeRegex` | Regular expression (C-strings) | `bson.Regex` (validates embedded NULs; `CanonicalOptions()`) |
| `0x0C` | `TypeDBPointer` | DBPointer *(deprecated)* | `bson.DBPointer` (UTF-8 namespace + 12-byte `ObjectID`) |
| `0x0D` | `TypeJavaScript` | JavaScript code | `bson.JavaScript` |
| `0x0E` | `TypeSymbol` | Symbol *(deprecated)* | `bson.Symbol` |
| `0x0F` | `TypeCodeWithScope` | JS code with scope *(deprecated)* | `bson.CodeWithScope` |
| `0x10` | `TypeInt32` | 32-bit signed integer | `int32`, `int8`, `int16`, `uint8`, `uint16` |
| `0x11` | `TypeTimestamp` | 64-bit internal MongoDB timestamp | `bson.Timestamp{T, I}` |
| `0x12` | `TypeInt64` | 64-bit signed integer | `int64`, `int`, `uint32`, `uint64` (checked `<= math.MaxInt64`) |
| `0x13` | `TypeDecimal128` | 128-bit IEEE 754-2008 decimal | `bson.Decimal128` |
| `0xFF` | `TypeMinKey` | MinKey | `bson.MinKey` |
| `0x7F` | `TypeMaxKey` | MaxKey | `bson.MaxKey` |

### Binary Subtypes (`0x00`–`0x09`, `0x80`–`0xFF`)

- `SubtypeGeneric` (`0x00`), `SubtypeFunction` (`0x01`), `SubtypeBinaryOld` (`0x02` — validated & unwrapped automatically by `RawValue.BinaryView()`), `SubtypeUUIDOld` (`0x03`), `SubtypeUUID` (`0x04` — enforced 16-byte length under `StrictLimits()`), `SubtypeMD5` (`0x05`), `SubtypeEncrypted` (`0x06`), `SubtypeColumn` (`0x07`), `SubtypeSensitive` (`0x08`), `SubtypeVector` (`0x09`), and user-defined subtypes `0x80`–`0xFF` (`SubtypeUserDefined`). Specialized subtypes (`0x06`–`0x09`) preserve opaque binary payloads losslessly per the BSON specification.

---

## Document-Level vs. Value-Level Encoding

BSON distinguishes root documents (`int32 size + elements + 0x00`) from individual element payloads:

- **Document-level**: `Marshal`, `MarshalAppend`, `MarshalWithOptions`, `Unmarshal`, `UnmarshalWithLimits`, `UnmarshalWithOptions`. Top-level input/output must represent a document (`struct`, `bson.D`, `bson.M`, `map[string]T`, `bson.Raw`, or `Marshaler`/`Unmarshaler`); passing a standalone scalar returns `ErrTopLevelDocument`.
- **Value-level**: `MarshalValue`, `MarshalValueWithOptions`, `UnmarshalValue`, `UnmarshalValueWithOptions` encode and decode standalone scalars, arrays, or embedded documents as `(bson.Type, []byte)` pairs.

---

## Struct Mapping & Tags

Struct plans are compiled once per `reflect.Type` and cached lock-free in `sync.Map`. Supported `bson:"..."` tags:

| Tag Option | Behavior |
| :--- | :--- |
| `bson:"field_name"` | Custom BSON element key (defaults to lowercased Go field name when omitted). |
| `bson:"-"` | Skip field during both encoding and decoding. |
| `bson:",omitempty"` | Omit zero-value booleans, numbers, strings, empty slices/maps, nil pointers, zero `ObjectID`, or zero `time.Time`. |
| `bson:",omitzero"` | Omit values whose `IsZero() bool` method returns `true` or that equal the Go type's zero value (`reflect.Value.IsZero()`). |
| `bson:",minsize"` | Encode `int`/`int64`/`uint` values as `TypeInt32` whenever they fit in `[math.MinInt32, math.MaxInt32]`. |
| `bson:",truncate"` | Permit truncating fractional `TypeDouble` values into integer fields during `Unmarshal` (rejected with `ErrIntegerOverflow` by default). |
| `bson:",inline"` | Flatten embedded struct or `map[string]T` fields into the parent document; compile-time duplicate keys return `ErrStructTagConflict`. |

---

## Raw BSON Operations & Borrowed Buffer Lifetime

- `Raw` (`[]byte`), `RawElement`, `RawValue`, and `RawIterator` operate directly over wire slices without intermediate allocations.
- `Raw.Validate()` / `Raw.ValidateWithLimits(lim)` verifies total size, element framing, C-string keys (no internal NULs, valid UTF-8), string UTF-8 & trailing `0x00`, strict boolean bytes (`0x00` or `0x01`), `SubtypeBinaryOld` inner length framing, `CodeWithScope` inner offsets, and recursive array index continuity (`"0"`, `"1"`, ...).
- **Buffer Ownership Contract**: `RawElement.KeyBytes()`, `RawValue.Value`, `RawValue.StringBytes()`, `RawValue.BinaryView()`, `RawValue.Document()`, and `RawValue.Array()` alias the underlying `Raw` byte slice for zero-copy speed. **Callers must not mutate or reuse the backing slice while borrowed views remain live.** Call `Raw.Clone()`, `RawValue.Clone()`, `RawValue.StringValue()`, or `RawValue.Binary()` to detach onto a freshly owned heap allocation.

---

## Extended JSON v2 (`EXTENDED_JSON.md`)

- `MarshalExtJSON(val, canonical)` / `MarshalExtJSONIndent(val, canonical, prefix, indent)`
- `UnmarshalExtJSON(data, canonical, dst)` / `ParseExtJSONToRaw(data, canonical)` / `Raw.ToExtJSON(canonical)`
- Supports **Canonical** (`{"$numberInt":"42"}`, `{"$date":{"$numberLong":"..."}}`) and **Relaxed** (`42`, ISO-8601 dates for years `1970..9999`, native finite floats) modes.
- Uses an order-preserving token stream parser rather than `map[string]any` so `bson.D` and `bson.Raw` preserve exact element order and duplicate keys. See [EXTENDED_JSON.md](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/bson/EXTENDED_JSON.md).

---

## `ObjectID` & `Decimal128`

### `ObjectID`
- 12-byte identifier (`[4]byte` big-endian Unix timestamp + `[5]byte` CSPRNG process-unique + `[3]byte` big-endian atomic counter).
- Process-unique bytes initialize lazily via `sync.Once` on the first `NewObjectID()` call—zero `init()` entropy consumption on package import.
- Implements `Hex()`, `ObjectIDFromHex(s)` (0 allocs), `Timestamp()`, `IsZero()`, `encoding.TextMarshaler`/`TextUnmarshaler`, `json.Marshaler`/`Unmarshaler`, and `encoding.BinaryMarshaler`/`BinaryUnmarshaler`.

### `Decimal128` (IEEE 754-2008 Binary Integer Decimal)
- Full 34-digit precision and exponent range `[-6176, +6111]` implemented natively via 128-bit `math/bits` arithmetic.
- `ParseDecimal128(s)` rejects unrepresentable precision (`>34` digits) with `ErrDecimal128Inexact` rather than silently losing digits; `ParseDecimal128Rounded(s)` performs explicit IEEE 754 round-ties-to-even.
- Handles `NaN`, signaling `sNaN`, `+Infinity`, `-Infinity`, signed zero (`-0`, `-0.00`), subnormals, high-exponent clamping, and non-canonical BID payloads (`> 10^34 - 1`).

---

## Custom Codecs & Streaming

### Custom Marshaling & `Registry`
1. **Self-describing types**: Implement `Marshaler`/`Unmarshaler` (full document) or `ValueMarshaler`/`ValueUnmarshaler` (element type + payload), or `encoding.TextMarshaler`/`TextUnmarshaler`.
2. **External/domain types**: Create an isolated `reg := bson.NewRegistry()`, register `reg.RegisterTypeCodec(reflect.TypeFor[MyType](), bson.ValueCodecFuncs{...})`, and pass `reg` to `MarshalWithOptions` / `UnmarshalWithOptions` / `Encoder.SetRegistry` / `Decoder.SetRegistry`. When no custom codecs are registered on a `Registry`, an `atomic.Bool` fast path bypasses lock acquisition completely.

### Streaming (`Encoder` / `Decoder`) & Buffer Reuse
- `NewEncoder(w io.Writer)` writes back-to-back BSON documents using pooled scratch buffers.
- `NewDecoder(r io.Reader)` reads back-to-back BSON documents (`Decode(&dst)` or `ReadRaw()`), validating the 4-byte wire header `[5, MaxDocumentSize]` **before** allocating document memory so malicious 2 GiB headers fail in 4 bytes with `ErrDocumentTooLarge`.
- `MarshalAppend(dst[:0], val)` reuses caller-owned byte slices across tight encoding loops.

---

## MongoDB Go Driver Interoperability & RawGo MVC Integration

- **Binary Wire Interoperability (Guaranteed)**: `rawgo-bson` wire bytes and Extended JSON v2 payloads are byte-for-byte compatible with `go.mongodb.org/mongo-driver/v2/bson` and MongoDB `mongod`. Pass `[]byte` produced by `bson.Marshal` directly to MongoDB driver raw commands/inserts, or pass `mongo.SingleResult.Raw()` bytes directly to `rawgo-bson`'s `bson.Raw` or `bson.Unmarshal`. See [SPEC_COMPLIANCE_AND_INTEROP.md](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/bson/SPEC_COMPLIANCE_AND_INTEROP.md) for optional application-space adapter patterns.
- **RawGo MVC Integration**: `github.com/ericsonweah/rawgo/mvc` composes `rawgo-bson` via:
  - `mvc.BSONCacheCodec` (type-preserving L2 `FileBackend` / L3 `Redis` cache serialization for structs containing `ObjectID`, `Decimal128`, `time.Time`, or scalar envelopes)
  - `mvc.BindBSON`, `mvc.WriteBSON`, `mvc.WriteExtJSON`, and `mvc.NegotiateBSON` (`application/bson` and `application/vnd.mongodb.extjson+json`)
  - `app.ExportTableBSON` and `app.ImportTableBSON` for streaming BSON table backups
  - `rawgo bson-inspect` developer CLI diagnostic command

---

## Error Handling, Security, Compatibility & Documentation Index

- **Errors**: Sentinel errors (`ErrInvalidDocument`, `ErrUnexpectedEOF`, `ErrDocumentTooLarge`, `ErrMaxDepthExceeded`, `ErrInvalidUTF8`, `ErrEmbeddedNullKey`, `ErrInvalidBoolean`, `ErrDuplicateKey`, `ErrUnknownField`, `ErrIntegerOverflow`, `ErrCycleDetected`, `ErrDecimal128Inexact`, etc.) wrapped in `*WireError`, `*DecodeError`, or `*EncodeError` supporting `errors.Is` and `errors.As`.
- **Supported Go Version & SemVer**: Targets `go 1.27+`. Follows Semantic Versioning (`v0.1.0` pre-publication candidate; breaking changes prior to `v1.0.0` documented in [CHANGELOG.md](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/bson/CHANGELOG.md)).
- **Further Reading**:
  - [SPEC_COMPLIANCE_AND_INTEROP.md](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/bson/SPEC_COMPLIANCE_AND_INTEROP.md) — BSON 1.1 & MongoDB interoperability matrix
  - [EXTENDED_JSON.md](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/bson/EXTENDED_JSON.md) — Canonical vs. Relaxed Extended JSON v2 guide
  - [SECURITY.md](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/bson/SECURITY.md) — Untrusted wire hardening & `Limits` reference
  - [PERFORMANCE.md](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/bson/PERFORMANCE.md) — Architecture optimizations & reproducible benchmarks
  - [PUBLICATION_CHECKLIST.md](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/bson/PUBLICATION_CHECKLIST.md) — Standalone release readiness & pending public metadata
