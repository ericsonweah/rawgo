# Performance & Benchmark Report (`rawgo-rawmongo`)

## 1. Performance Design

1. **Pooled BSON Encoding Buffers**: `bson_writer.go` pools encoder buffers via `sync.Pool` and backpatches 4-byte little-endian document and array byte lengths in-place without intermediate subdocument slice allocations.
2. **Zero-Copy `Raw` Wire Inspection**: Wire command responses (`ok`, `code`, `errmsg`, `cursor.firstBatch`, `cursor.id`, `$clusterTime`, `writeErrors`) are inspected directly on `Raw` byte slices via `Lookup` in **0 heap allocations** (`126.7 ns/op`, `0 B/op`, `0 allocs/op`).
3. **Cached Reflection Struct Metadata**: Both `bson_struct_codec.go` and `orm_model.go` cache struct field layouts, tag options, and index/relationship descriptors in lock-free `sync.Map` registries keyed by `reflect.Type`.
4. **Concurrency-Safe Connection Pool with `MaxConnecting` Semaphore**: Idle connections are reused LIFO with zero dial overhead; concurrent connection establishment is bounded by `MaxConnecting` (default `2`) to prevent connection storms under spike load.

---

## 2. Measured Benchmarks

Executed in complete module isolation with:

```sh
cd primitives/rawmongo
GOWORK=off GOPROXY=off GOSUMDB=off go test -run=^$ -bench=. -benchmem -benchtime=200ms ./...
```

- **Environment**: `go1.27.3 darwin/amd64`, Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz (12 logical CPUs)

| Benchmark | Iterations | Latency (`ns/op`) | Bytes (`B/op`) | Allocations (`allocs/op`) |
| :--- | ---: | ---: | ---: | ---: |
| `BenchmarkBSONMarshalStruct-12` | 105,672 | `2,358 ns/op` | `296 B/op` | `5 allocs/op` |
| `BenchmarkBSONUnmarshalStruct-12` | 127,828 | `1,900 ns/op` | `312 B/op` | `10 allocs/op` |
| `BenchmarkBSONRawLookup-12` | 1,899,498 | `126.7 ns/op` | `0 B/op` | `0 allocs/op` |
| `BenchmarkWireOpMsgRoundTrip-12` | 538,440 | `441.5 ns/op` | `224 B/op` | `3 allocs/op` |
| `BenchmarkORMCreateAndFind-12` | 3,020 | `74,020 ns/op` | `7,955 B/op` | `118 allocs/op` |
| `BenchmarkConcurrentPoolCommands-12` | 17,910 | `13,025 ns/op` | `3,102 B/op` | `48 allocs/op` |
