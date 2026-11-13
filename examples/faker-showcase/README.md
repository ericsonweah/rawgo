# `examples/faker-showcase` — Standalone `rawgo-faker` Application

This standalone Go application demonstrates using [`github.com/ericsonweah/rawgo/primitives/faker`](../../primitives/faker) directly with the Go standard library (`net/http`, `encoding/json`, `encoding/csv`, `context`) **without** importing `github.com/ericsonweah/rawgo/mvc` or any sibling RawGo primitive.

## Capabilities Demonstrated

1. **Deterministic & Seedable Fixture Generation** (`GET /api/profiles?seed=4242&locale=fr_FR&count=6`)
2. **Parallel Deterministic Model Factories (`Factory[T].MakeParallel`)**
3. **Referentially Consistent Relational Datasets (`BuildRelationalDataset` + `VerifyIntegrity`)** (`GET /api/dataset`)
4. **Zero-Buffering Streaming Exports (`StreamJSONLines` & `StreamCSV`)** (`GET /api/export.jsonl`, `GET /api/export.csv`)

## Verification

```bash
cd examples/faker-showcase
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -v ./...
```
