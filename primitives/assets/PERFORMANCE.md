# Performance & Resource Profile — `rawgo-assets`

## 1. Benchmark Methodology & Environment

- **Platform**: `darwin/amd64` — Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz (12 logical CPUs)
- **Toolchain**: `go1.27.3` (`GOWORK=off`)
- **Reproducible Command**:
  ```bash
  cd primitives/assets && GOWORK=off go test -run='^$' -bench=. -benchmem -benchtime=200ms .
  ```

## 2. Measured Results

| Benchmark | Workload Description | Latency (`ns/op`) | Throughput (`MB/s`) | Bytes/Op (`B/op`) | Allocs/Op |
|---|---|---:|---:|---:|---:|
| `BenchmarkServeDiskSmallWarm-12` | Disk-backed 2.2 KiB fingerprinted JS asset (includes segment-by-segment `Lstat` + `SameFile` TOCTOU check) | `72,504 ns/op` | `30.62 MB/s` | `10,596 B/op` | `47` |
| `BenchmarkServeDiskLargeStreaming-12` | Disk-backed 256 KiB binary asset streamed via pooled 32 KiB buffer | `620,720 ns/op` | `435.52 MB/s` | `1,029,601 B/op`* | `53` |
| `BenchmarkServeEmbeddedWarm-12` | In-memory `fs.FS` fingerprinted asset with precomputed manifest metadata | `12,229 ns/op` | `157.00 MB/s` | `8,790 B/op` | `32` |
| `BenchmarkServeConditional304-12` | `If-None-Match` hit returning `304 Not Modified` without body transfer | `55,921 ns/op` | — | `8,389 B/op` | `45` |
| `BenchmarkServeRange206-12` | `Range: bytes=0-1023` returning `206 Partial Content` on 256 KiB file | `70,381 ns/op` | `14.55 MB/s` | `10,887 B/op` | `61` |
| `BenchmarkServePrecompressedGzip-12` | `Accept-Encoding: gzip` serving precompressed `.gz` sidecar (zero runtime compression CPU) | `123,935 ns/op` | `0.63 MB/s` | `11,366 B/op` | `68` |
| `BenchmarkStdlibHTTPFileServerBaseline-12` | Native `http.FileServer(http.Dir(...))` baseline (no manifest, no SRI, no symlink `Lstat`/`SameFile` guard) | `43,893 ns/op` | `50.58 MB/s` | `12,092 B/op` | `36` |
| `BenchmarkPreparePipeline-12` | Full `Prepare` pipeline (4 CSS/JS files, lexical reference graph rewriting, SRI, deterministic gzip) | `538,520 ns/op` | — | `1,275,177 B/op` | `922` |

*\*Note: In `httptest.NewRecorder()` benchmarks, `httptest.ResponseRecorder` buffers the written response body in memory (`bytes.Buffer` growth accounts for ~1 MiB in the 256 KiB test). Over a real `net.Conn`, `copyWithContext` reuses a pooled 32 KiB buffer (`streamCopyBufPool`) with O(1) memory overhead regardless of file size.*

## 3. Design Optimizations & Practical Limits

1. **Pooled Transfer Buffers (`streamCopyBufPool`)**:
   - Streaming full and partial responses uses a `sync.Pool` of 32 KiB buffers, reducing per-request allocation on small disk assets from `44,652 B/op` to `10,596 B/op` (lower than `http.FileServer`'s `12,092 B/op`).
2. **Precomputed Manifest Metadata & Lazy Sidecar Opening**:
   - When serving with a `Manifest`, `ETag`, `Content-Type`, and available `Encodings` (`gzip`, `deflate`) are read in O(1) from the immutable in-memory manifest map without hashing bytes or probing `.gz`/`.zz` existence on disk when `Accept-Encoding` is absent.
3. **Bounded Non-Manifest LRU Cache (`metadataCache`)**:
   - When serving un-manifested files (e.g., in `ModeDevelopment` or `embed.FS` without modification times), content-derived `ETag`s are cached in an LRU bounded by `MaxMetadataCacheEntries` (default 1024), keyed by `(source, path, size, modTimeNano)`. `404 Not Found` misses are never cached.
4. **OS Symlink Verification Cost**:
   - On local disk sources (`NewDirSource`) with default strict symlink rejection (`AllowInTreeSymlinks: false`), each path segment performs an `os.Lstat` call followed by `os.Open` and `os.SameFile`. This adds ~28 µs per request compared to `http.FileServer` on `darwin/amd64` in exchange for eliminating symlink escape and TOCTOU swap vulnerabilities. Embedded sources (`NewFSSource`) bypass OS `Lstat` calls and serve in `12.2 µs/op`.
