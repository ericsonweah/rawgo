# Origin, Provenance & First-Party Code Tracking (`rawgo-rawmongo`)

## 1. Zero Third-Party Code Guarantee

All source code in `primitives/rawmongo` (`github.com/ericsonweah/rawgo/primitives/rawmongo`) is 100% original RawGo-owned implementation written against the Go standard library and publicly documented specifications:
- [BSON 1.1 Specification](https://bsonspec.org/spec.html)
- [MongoDB Extended JSON v2 Specification](https://github.com/mongodb/specifications/blob/master/source/extended-json/extended-json.md)
- [MongoDB Wire Protocol (`OP_MSG`, `OP_COMPRESSED`)](https://github.com/mongodb/specifications/blob/master/source/message/OP_MSG.md)
- [RFC 5802 (SCRAM-SHA-1) & RFC 7677 (SCRAM-SHA-256)](https://datatracker.ietf.org/doc/html/rfc7677)
- [IEEE 754-2008 Binary Integer Decimal (`Decimal128`)](https://ieeexplore.ieee.org/document/4610935)

No code was copied, vendored, renamed, or adapted from `go.mongodb.org/mongo-driver`, `gopkg.in/mgo.v2`, `golang.org/x/*`, or any other third-party library.

---

## 2. Incorporated First-Party RawGo BSON Implementation

Per `AGENTS.md` ("True primitive independence"):
> *"A standalone primitive must not import, call, require, or depend on another RawGo primitive, shared RawGo runtime, mandatory common contracts package, or MVC infrastructure... RawGo-owned implementation may be incorporated from one primitive into another as native code owned and maintained by the receiving primitive. The resulting copy must be complete and independently usable, not a symlink, generated fetch, or runtime call back to the original. Track origins so relevant fixes can be evaluated across copies."*

To ensure `rawgo-rawmongo` builds and functions as a 100% standalone module with zero `require` and zero `replace` directives in `primitives/rawmongo/go.mod`, the first-party RawGo BSON 1.1 & Extended JSON v2 engine originally authored in `primitives/bson` (`github.com/ericsonweah/rawgo/primitives/bson v0.1.0`) is incorporated directly as native, owned source files inside `primitives/rawmongo`:

| `primitives/rawmongo` File | First-Party Origin in `primitives/bson` | Notes & Enhancements in `rawmongo` |
| :--- | :--- | :--- |
| `bson_types.go` | `primitives/bson/types.go` | Added `D.Delete(key)` and `M.ToD()` helpers for wire command & ORM filter manipulation |
| `bson_objectid.go` | `primitives/bson/objectid.go` | 12-byte ObjectID generation, hex parsing, JSON/Text marshaling |
| `bson_decimal128.go` | `primitives/bson/decimal128.go` | IEEE 754-2008 128-bit Binary Integer Decimal (`BID`) |
| `bson_limits.go` | `primitives/bson/limits.go` | Security and resource limits (`DefaultLimits`, `StrictLimits`) |
| `bson_errors.go` | `primitives/bson/errors.go` | Structured `DecodeError`, `EncodeError`, `ValidationError` |
| `bson_writer.go` | `primitives/bson/writer.go` | Pooled `sync.Pool` BSON byte buffer and size backpatching |
| `bson_raw.go` | `primitives/bson/raw.go` | Zero-copy `Raw`, `RawElement`, `RawValue` + added typed `*OK()` accessors (`StringValueOK`, `Int32OK`, `Int64OK`, `BooleanOK`, `DocumentOK`, `ArrayOK`, `AsFloat64`) for wire reply inspection |
| `bson_codec.go` | `primitives/bson/codec.go` | Binary BSON 1.1 encoder/decoder for `D`, `M`, `A`, maps, slices, and scalars |
| `bson_struct_codec.go` | `primitives/bson/struct_codec.go` | Reflection struct codec with `sync.Map` metadata cache |
| `bson_extjson.go` | `primitives/bson/extjson.go` | Canonical and Relaxed Extended JSON v2 marshaling and parsing |
| `bson_stream.go` | `primitives/bson/stream.go` | Streaming `io.Reader` / `io.Writer` `.bson` `Decoder` and `Encoder` |

---

## 3. Cross-Primitive Fix Evaluation Workflow

Whenever a bug fix, security hardening change, or BSON 1.1 edge-case improvement is made to either `primitives/bson` or `primitives/rawmongo/bson_*.go`:
1. Evaluate the diff across the corresponding file in the table above (`diff -u primitives/bson/<file>.go primitives/rawmongo/bson_<file>.go`).
2. Apply any applicable codec, limit, or parser fix to both modules while preserving each module's package declaration (`package bson` vs `package rawmongo`).
3. Run isolated verification in both modules:
   ```sh
   (cd primitives/bson && GOWORK=off GOPROXY=off GOSUMDB=off go test -v -race ./...)
   (cd primitives/rawmongo && GOWORK=off GOPROXY=off GOSUMDB=off go test -v -race ./...)
   ```
