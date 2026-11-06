# `rawgo-mime` Performance & Allocation Report

All benchmarks were executed on `darwin/amd64` (`Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz`, Go `go1.27.3`) using:

```bash
cd primitives/mime
go test -bench=. -benchmem -benchtime=250ms .
```

---

## 1. Measured Benchmark Results

| Benchmark | Iterations | Latency (`ns/op`) | Throughput | Bytes (`B/op`) | Allocs (`allocs/op`) | Notes |
| :--- | ---: | ---: | ---: | ---: | ---: | :--- |
| `BenchmarkParseMediaType_RawGo-12` | 292,314 | `875.7 ns/op` | — | `400 B/op` | `6 allocs/op` | Full RFC 6838/9110 parse + facet/suffix split + parameter case preservation + CR/LF check |
| `BenchmarkParseMediaType_Stdlib-12` | 400,228 | `903.0 ns/op` | — | `400 B/op` | `6 allocs/op` | Standard library `mime.ParseMediaType` baseline |
| `BenchmarkLookupExtension_CompoundAndSingle-12` | 397,851 | `824.9 ns/op` | — | `112 B/op` | `5 allocs/op` | Two lookups per op: `.tar.gz` compound match + `.pdf` single-dot match |
| `BenchmarkIdentifyBytes_PNG-12` | 246,399 | `1,187 ns/op` | — | `320 B/op` | `6 allocs/op` | Full magic-byte + `DeclaredType` + `FilenameType` reconciliation & conflict check |
| `BenchmarkIdentifyBytes_StdlibDetectContentType-12` | 1,847,715 | `168.0 ns/op` | — | `0 B/op` | `0 allocs/op` | `http.DetectContentType` baseline (512-byte browser table only; no filename/declared reconciliation or ZIP container inspection) |
| `BenchmarkNegotiateAccept-12` | 99,433 | `2,779 ns/op` | — | `1,384 B/op` | `17 allocs/op` | 5-range RFC 9110 `Accept` header against 4 server offers |
| `BenchmarkMultipartStream_RoundTrip-12` | 28,333 | `10,105 ns/op` | `101.14 MB/s` | `15,397 B/op` | `58 allocs/op` | Full `MultipartWriter` + bounded `MultipartReader` stream over 3 parts |

---

## 2. Optimization Record

- **Zero-Allocation ASCII Lowercasing & Canonical Essence Fast Path**:
  - Added [`toLowerASCII`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/media_type_and_registry.go) and [`parseCanonicalEssenceFast`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/media_type_and_registry.go) so already-lowercase tokens and internal canonical registry essences avoid heap allocations.
- **Read-Locked Internal Registry Fast Paths**:
  - Added `lookupExtensionEssenceFast`, `resolveAliasFast`, and `isActiveContentFast` on [`Registry`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/media_type_and_registry.go) so [`IdentifyBytes`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/sniff_and_policy.go) reconciles declared, filename, and content-detected types without cloning slice metadata on every check.
  - This reduced `BenchmarkIdentifyBytes_PNG` from `4,376 ns/op (688 B/op, 29 allocs/op)` to `1,187 ns/op (320 B/op, 6 allocs/op)`.
