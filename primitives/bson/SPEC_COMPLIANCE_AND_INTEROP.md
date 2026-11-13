# BSON 1.1 Specification Compliance & MongoDB Interoperability

`rawgo-bson` implements the published [BSON Specification v1.1](https://bsonspec.org/spec.html), IEEE 754-2008 128-bit Binary Integer Decimal (`Decimal128`), and [MongoDB Extended JSON v2](https://www.mongodb.com/docs/manual/reference/mongodb-extended-json/) from first principles using only Go's standard library.

---

## 1. Wire-Level BSON 1.1 Compliance Matrix

| Specification Requirement | Status | Implementation & Verification Notes |
| :--- | :--- | :--- |
| Little-endian `int32` root & embedded document total byte size | Verified | Minimum valid document is 5 bytes (`\x05\x00\x00\x00\x00`). Trailing `0x00` byte enforced at exact declared end offset. |
| Element `ename` C-string (`cstring`) | Verified | Must contain zero `0x00` bytes prior to terminator and valid UTF-8 (`ValidateStringsUTF8: true` by default). Embedded NUL keys during encoding fail with `ErrEmbeddedNullKey`. |
| String (`0x02`), JavaScript (`0x0D`), Symbol (`0x0E`) | Verified | `int32` byte length includes trailing `0x00` (`len >= 1`), trailing byte must equal `0x00`, payload validated as UTF-8. |
| Array (`0x04`) sequential ASCII index keys | Verified | Encodes `"0"`, `"1"`, ... (0-alloc lookup table for `0..1023`). Strict validation verifies contiguous numeric keys starting at `"0"`. |
| Binary (`0x05`) subtypes `0x00`–`0x09` & `0x80`–`0xFF` | Verified | Preserves exact subtype byte. Subtype `0x02` (`BinaryOld`) validates inner `int32 == outer - 4` and unwraps cleanly via `RawValue.BinaryView()`. Subtype `0x04` (`UUID`) optionally enforces 16-byte payload (`ValidateUUIDLength` in `StrictLimits()`). |
| Specialized binary subtypes (`0x06` Encrypted, `0x07` Column, `0x08` Sensitive, `0x09` Vector) | Verified | Preserved losslessly as opaque binary payloads in wire BSON and `$binary` Extended JSON v2 without introducing external encryption or compression dependencies. |
| Boolean (`0x08`) strict byte values | Verified | Only `0x00` (`false`) and `0x01` (`true`) are valid; `0x02`–`0xFF` are rejected with `ErrInvalidBoolean`. |
| UTC DateTime (`0x09`) | Verified | Signed `int64` milliseconds since Unix epoch (`1970-01-01T00:00:00Z`), supporting pre-1970 negative timestamps and post-9999 dates. |
| Regular Expression (`0x0B`) | Verified | Two consecutive C-strings (`pattern`, `options`). Rejects embedded NULs (`ErrEmbeddedNullRegex`); `Regex.CanonicalOptions()` sorts flags alphabetically (`i`, `m`, `s`, `u`, `x`) per MongoDB canonical form. |
| Deprecated types (`0x06` Undefined, `0x0C` DBPointer, `0x0E` Symbol, `0x0F` CodeWithScope) | Verified | Full binary encode, decode, `Raw` validation (including `CodeWithScope` outer/code/scope exact byte math), and Extended JSON v2 round-tripping. |
| IEEE 754-2008 `Decimal128` (`0x13`) | Verified | Little-endian 16-byte BID layout (`low` uint64 at `[0..7]`, `high` uint64 at `[8..15]`), Combination `11` (`G0..G4`) 2-bit shift, `11110` `±Infinity`, `11111` `NaN`/`sNaN`, non-canonical significand (`> 10^34 - 1`) treated as zero, exact `to-scientific-string` formatting. |

---

## 2. Guaranteed Binary Interoperability vs. Driver API Compatibility

Per `AGENTS.md` and RawGo's zero-dependency architecture, `rawgo-bson` **never** imports `go.mongodb.org/mongo-driver`. It is important to distinguish two layers of interoperability:

### A. Guaranteed Binary & Extended JSON Interoperability (Zero Adapters Required)
`rawgo-bson` produces and consumes standard BSON 1.1 `[]byte` slices and Extended JSON v2 documents. Any application that uses `go.mongodb.org/mongo-driver` (v1 or v2) can exchange raw BSON bytes directly:

```go
// 1. Encode with rawgo-bson -> pass []byte directly into mongo-driver InsertOne / RunCommand:
docBytes, err := rawgobson.Marshal(order)
_, err = mongoCollection.InsertOne(ctx, docBytes) // mongo-driver accepts []byte as raw BSON!

// 2. Read raw BSON bytes from mongo-driver -> inspect zero-copy or decode with rawgo-bson:
rawBytes, err := mongoCollection.FindOne(ctx, filterBytes).Raw()
view := rawgobson.Raw(rawBytes)
if err := view.Validate(); err != nil {
    return err
}
totalVal, _ := view.Lookup("total")
```

### B. Consuming-Application Type Adapters (When Mixing Driver Go Types)
Because Go treats `github.com/ericsonweah/rawgo/primitives/bson.ObjectID` and `go.mongodb.org/mongo-driver/v2/bson.ObjectID` as distinct named types (even though both have underlying type `[12]byte`), direct Go struct assignment between the two packages lives in the **consuming application**:

```go
// In your application package (outside RawGo's dependency graph):
func ToDriverObjectID(id rawgobson.ObjectID) mongobson.ObjectID {
    return mongobson.ObjectID(id) // zero-cost [12]byte type conversion!
}

func FromDriverDecimal128(d mongobson.Decimal128) rawgobson.Decimal128 {
    hi, lo := d.GetBytes()
    return rawgobson.NewDecimal128(hi, lo) // zero-cost uint64 pair conversion!
}
```
