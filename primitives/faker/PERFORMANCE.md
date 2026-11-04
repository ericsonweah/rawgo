# `rawgo-faker` Performance & Benchmark Evidence

## Environment

- **Go Toolchain**: `go1.27.3 darwin/amd64`
- **CPU**: Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz (12 hardware threads)
- **Isolation Flags**: `GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0`

## Reproducible Command

```bash
cd primitives/faker
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -run=^$ -bench=. -benchmem ./...
```

## Observed Results

| Benchmark | Latency (`ns/op`) | Throughput | Bytes/Op (`B/op`) | Allocs/Op (`allocs/op`) |
|---|---:|---:|---:|---:|
| `BenchmarkPRNGUint64-12` | `6.49 ns/op` | `~154.1M ops/s` | `0 B/op` | `0 allocs/op` |
| `BenchmarkULID-12` | `159.5 ns/op` | `~6.27M ops/s` | `32 B/op` | `1 allocs/op` |
| `BenchmarkUUIDv4-12` | `213.2 ns/op` | `~4.69M ops/s` | `48 B/op` | `1 allocs/op` |
| `BenchmarkAddressProfile-12` | `2,063 ns/op` | `~484.7K ops/s` | `121 B/op` | `9 allocs/op` |
| `BenchmarkOrderAndInvoice-12` | `3,449 ns/op` | `~289.9K ops/s` | `463 B/op` | `11 allocs/op` |
| `BenchmarkPersonProfile-12` | `5,171 ns/op` | `~193.4K ops/s` | `394 B/op` | `25 allocs/op` |
| `BenchmarkPopulateStruct-12` | `9,258 ns/op` | `~108.0K ops/s` | `756 B/op` | `28 allocs/op` |
| `BenchmarkFactoryMake1000-12` | `10,024,966 ns/op` (`10.02 ms`) | `~99.8K profiles/s` | `1,598,310 B/op` | `31,477 allocs/op` |
| `BenchmarkFactoryMakeParallel1000-12` | `4,196,812 ns/op` (`4.20 ms`) | `~238.3K profiles/s` | `1,600,710 B/op` | `31,510 allocs/op` |
| `BenchmarkStreamJSONLines1000-12` | `3,308,360 ns/op` (`3.31 ms`) | `~302.3K records/s` | `285,181 B/op` | `5,001 allocs/op` |
