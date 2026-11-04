# `rawgo-hash` Performance & Benchmark Evidence

## Design Optimizations

1. **Zero-Allocation Fast Paths**: One-shot digest helpers (`SHA256Bytes`, `SHA384Bytes`, `SHA512Bytes`, `SHA3_256Bytes`, `SumBLAKE2b256`, `SumBLAKE2b512`) and `MapHasher.Sum64` operate on stack-allocated state with `0 B/op` and `0 allocs/op`.
2. **Pooled 32 KiB Streaming Buffers**: `HashReader` and `MultiHashReader` reuse 32 KiB buffers via `sync.Pool` while checking `context.Context` cancellation per chunk.
3. **Unrolled Pure-Go BLAKE2b Compression**: `blake2bCompress` uses register-friendly local `uint64` variables and `math/bits.RotateLeft64`, achieving >320 MB/s with zero heap allocations.
4. **Parallel Lane Execution in Argon2**: When `Argon2Params.Threads > 1`, `argon2Derive` processes slice segments across lanes concurrently using `sync.WaitGroup` and scrubs the memory matrix on completion.

## Empirical Benchmark Results

- **Environment**: `go1.27.3 darwin/amd64`, `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz`
- **Command**:
  ```bash
  cd primitives/hash
  GOWORK=off GOPROXY=off GOSUMDB=off go test -run=^$ -bench=. -benchmem -benchtime=200ms ./...
  ```

| Benchmark | Latency (`ns/op`) | Throughput (`MB/s`) | Bytes/Op | Allocs/Op |
|---|---:|---:|---:|---:|
| `BenchmarkSHA256_1KiB-12` | `3,334 ns/op` | `307.13 MB/s` | `0 B/op` | `0 allocs/op` |
| `BenchmarkSHA256_1MiB-12` | `3,046,564 ns/op` | `344.18 MB/s` | `0 B/op` | `0 allocs/op` |
| `BenchmarkSHA512_1MiB-12` | `2,415,389 ns/op` | `434.12 MB/s` | `0 B/op` | `0 allocs/op` |
| `BenchmarkSHA3_256_1MiB-12` | `4,060,585 ns/op` | `258.23 MB/s` | `0 B/op` | `0 allocs/op` |
| `BenchmarkBLAKE2b256_1KiB-12` | `3,152 ns/op` | `324.92 MB/s` | `0 B/op` | `0 allocs/op` |
| `BenchmarkBLAKE2b512_1MiB-12` | `3,245,595 ns/op` | `323.08 MB/s` | `0 B/op` | `0 allocs/op` |
| `BenchmarkCRC32C_1MiB-12` | `53,514 ns/op` | `19,594.25 MB/s` | `24 B/op` | `2 allocs/op` |
| `BenchmarkMapHasher_64B-12` | `10.93 ns/op` | `5,853.30 MB/s` | `0 B/op` | `0 allocs/op` |
| `BenchmarkHMACSHA256_1KiB-12` | `4,220 ns/op` | `242.64 MB/s` | `640 B/op` | `7 allocs/op` |
| `BenchmarkBLAKE2bMAC_1KiB-12` | `3,437 ns/op` | `297.93 MB/s` | `416 B/op` | `2 allocs/op` |
| `BenchmarkHKDFSHA256_32B-12` | `2,982 ns/op` | — | `1,369 B/op` | `18 allocs/op` |
| `BenchmarkArgon2id_Interactive19MiB-12` | `34,467,330 ns/op` (`34.5 ms`) | — | `19,926,613 B/op` | `41 allocs/op` |
| `BenchmarkPBKDF2SHA256_600k-12` | `397,452,278 ns/op` (`397 ms`) | — | `1,064 B/op` | `15 allocs/op` |
| `BenchmarkMultiHashReader_1MiB-12` | `7,292,969 ns/op` | `143.78 MB/s` | `3,161 B/op` | `19 allocs/op` |
