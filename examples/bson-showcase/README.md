# `bson-showcase` — Standalone `rawgo-bson` Reference Application

Demonstrates consuming `github.com/ericsonweah/rawgo/primitives/bson` directly inside an ordinary Go application with **zero RawGo MVC dependencies** and **zero third-party dependencies**:

- Struct mapping with `ObjectID`, RFC 4122 `UUID` (`Subtype 0x04`), 34-digit IEEE 754 `Decimal128`, `,minsize`, `,omitzero`, `,omitempty`, and `,inline` extension maps.
- Multi-document `.bson` streaming with `bson.NewEncoder` and `bson.NewDecoder`.
- Zero-allocation selective wire filtering via `raw.Lookup("settlement", "status")` prior to struct decoding.
- Canonical and Relaxed MongoDB Extended JSON v2 serialization (`MarshalExtJSON`).

## Run & Test

```sh
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go run .
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -race -v ./...
```
