# MongoDB Extended JSON v2 Guide (`rawgo-bson`)

`rawgo-bson` implements complete **Canonical** and **Relaxed** [MongoDB Extended JSON v2](https://www.mongodb.com/docs/manual/reference/mongodb-extended-json/) conversion in [`extjson.go`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/bson/extjson.go).

---

## 1. Public API

- `MarshalExtJSON(val any, canonical bool) ([]byte, error)`
- `MarshalExtJSONIndent(val any, canonical bool, prefix, indent string) ([]byte, error)`
- `UnmarshalExtJSON(data []byte, canonical bool, dst any) error`
- `UnmarshalExtJSONWithOptions(data []byte, canonical bool, dst any, limits Limits, reg *Registry) error`
- `ParseExtJSONToRaw(data []byte, canonical bool) (Raw, error)`
- `ParseExtJSONToRawWithLimits(data []byte, canonical bool, limits Limits) (Raw, error)`
- `(r Raw) ToExtJSON(canonical bool) ([]byte, error)`
- `(r Raw) ToExtJSONIndent(canonical bool, prefix, indent string) ([]byte, error)`

---

## 2. Canonical vs. Relaxed Representation Matrix

| BSON Type | Canonical Extended JSON v2 (`canonical = true`) | Relaxed Extended JSON v2 (`canonical = false`) |
| :--- | :--- | :--- |
| `ObjectID` (`0x07`) | `{"$oid":"507f1f77bcf86cd799439011"}` | Same as Canonical |
| `Int32` (`0x10`) | `{"$numberInt":"42"}` | `42` *(lossy: indistinguishable from Int64/Double in JSON)* |
| `Int64` (`0x12`) | `{"$numberLong":"9000000000"}` | `9000000000` *(lossy: JSON numbers have no int32/int64 tag)* |
| `Double` (`0x01`) finite | `{"$numberDouble":"3.14"}` (always includes decimal/exponent) | `3.14` |
| `Double` (`0x01`) `NaN` / `±Inf` | `{"$numberDouble":"NaN"}`, `"Infinity"`, `"-Infinity"` | Same as Canonical (JSON forbids bare NaN/Infinity) |
| `Decimal128` (`0x13`) | `{"$numberDecimal":"1499.95"}` | Same as Canonical (never degraded to float64!) |
| `DateTime` (`0x09`) `1970..9999` | `{"$date":{"$numberLong":"1762160000000"}}` | `{"$date":"2025-11-03T08:53:20Z"}` (RFC 3339 millisecond precision) |
| `DateTime` (`0x09`) `<1970` or `>9999` | `{"$date":{"$numberLong":"-86400000"}}` | `{"$date":{"$numberLong":"-86400000"}}` (exact epoch fallback) |
| `Binary` (`0x05`) | `{"$binary":{"base64":"...","subType":"04"}}` | Same as Canonical |
| `UUID` input shorthand | Accepts `{"$uuid":"550e8400-e29b-41d4-a716-446655440000"}` on parse -> Binary Subtype `0x04` | Emits standard `$binary` Subtype `"04"` |
| `Regex` (`0x0B`) | `{"$regularExpression":{"pattern":"^err","options":"im"}}` | Same as Canonical |
| `Timestamp` (`0x11`) | `{"$timestamp":{"t":1700000000,"i":1}}` | Same as Canonical |
| `JavaScript` (`0x0D`) | `{"$code":"function(){return 1;}"}` | Same as Canonical |
| `CodeWithScope` (`0x0F`) | `{"$code":"...","$scope":{...}}` | Same as Canonical |
| `DBPointer` (`0x0C`) | `{"$dbPointer":{"$ref":"ns","$id":{"$oid":"..."}}}` | Same as Canonical |
| `Symbol` (`0x0E`) | `{"$symbol":"sym"}` | Same as Canonical |
| `Undefined` (`0x06`) | `{"$undefined":true}` | Same as Canonical |
| `MinKey` / `MaxKey` | `{"$minKey":1}` / `{"$maxKey":1}` | Same as Canonical |

---

## 3. Where Relaxed Extended JSON Is Intentionally Lossy

Relaxed Extended JSON v2 prioritizes human readability over exact numeric wire tags:
1. **`Int32` vs. `Int64`**: Both emit plain JSON integers (`42`). When parsed back via `ParseExtJSONToRaw` or `UnmarshalExtJSON`, integers fitting `[math.MinInt32, math.MaxInt32]` become `TypeInt32` and wider integers become `TypeInt64`. Use **Canonical** mode (`canonical = true`) whenever exact `Int32` vs `Int64` vs integral `Double` preservation is required.
2. **Integral `Double`**: In Relaxed mode, `float64(10.0)` emits `10` or `10.0`; in Canonical mode, it always wraps in `{"$numberDouble":"10.0"}`.
3. **`Decimal128` Is Always Lossless**: Both Canonical and Relaxed modes wrap `Decimal128` in `{"$numberDecimal":"..."}` so 34-digit financial values never suffer binary floating-point rounding.

---

## 4. Document Ordering, Duplicate Keys & Query Operator Pass-Through

- **No Intermediate `map[string]any` Destruction**: `ParseExtJSONToRaw` streams tokens via `encoding/json.Decoder` directly into `wireWriter`. Field order and duplicate keys in JSON objects are preserved verbatim in `bson.Raw` and `bson.D` (unless `Limits.RejectDuplicateKeys` is enabled).
- **MongoDB Query Operator Compatibility**: Objects starting with `$` keys that are **not** Extended JSON type wrappers (such as `{"$match":{"qty":{"$gt":5}}}`) are automatically preserved as ordinary BSON embedded documents. Malformed Extended JSON type wrappers (such as `{"$oid": 123}` or `{"$numberInt":"42","extra":1}`) fail deterministically with `ErrInvalidExtJSON`.
