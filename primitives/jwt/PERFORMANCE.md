# `rawgo-jwt` Performance & Benchmark Evidence

## 1. Benchmark Environment

- **Toolchain**: `go1.27.3 darwin/amd64`
- **CPU**: `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz` (12 logical CPUs)
- **OS/Arch**: `darwin/amd64`
- **Command**:
  ```sh
  cd primitives/jwt && GOWORK=off GOPROXY=off GOSUMDB=off go test -run=^$ -bench=. -benchmem -benchtime=200ms ./...
  ```

## 2. Optimization: Zero-Allocation Byte-Level Strict JSON Object Scanner

During engineering of `rawgo-jwt`, we replaced the initial `encoding/json.NewDecoder` token-stream duplicate-key validator (`91 allocs/op` on `Sign(HS256)`, `135 allocs/op` on `Verify(HS256)`) with an in-place recursive-descent byte scanner (`checkStrictJSONObject` in [`json_strict.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/jwt/json_strict.go)) that uses a stack-allocated key table (`[24]jsonKeyEntry`) for unescaped keys and only invokes string unescaping when a key contains `\`.

### Before vs. After Optimization

| Benchmark | Before (`json.NewDecoder`) | After (`checkStrictJSONObject`) | Improvement |
|---|---|---|---|
| `BenchmarkSign_AllAlgorithms/HS256-12` | `32,000 ns/op`, `6,101 B/op`, `91 allocs/op` | `13,503 ns/op`, `3,138 B/op`, `30 allocs/op` | **2.37x faster, 67% fewer allocs** |
| `BenchmarkVerify_AllAlgorithms/HS256-12` | `54,127 ns/op`, `7,105 B/op`, `135 allocs/op` | `32,369 ns/op`, `4,581 B/op`, `69 allocs/op` | **1.67x faster, 49% fewer allocs** |
| `BenchmarkVerify_PayloadSizesAndRejection/SmallClaims_HS256-12` | `34,384 ns/op`, `4,779 B/op`, `95 allocs/op` | `20,371 ns/op`, `3,076 B/op`, `50 allocs/op` | **1.69x faster, 47% fewer allocs** |
| `BenchmarkVerify_PayloadSizesAndRejection/MalformedToken_FastReject-12` | `5,131 ns/op`, `1,315 B/op`, `19 allocs/op` | `1,373 ns/op`, `628 B/op`, `6 allocs/op` | **3.74x faster, 68% fewer allocs** |
| `BenchmarkVerify_ConcurrentKeyRing_Ed25519-12` | `29,024 ns/op`, `4,355 B/op`, `88 allocs/op` | `23,587 ns/op`, `2,600 B/op`, `43 allocs/op` | **1.23x faster, 51% fewer allocs** |

## 3. Full Benchmark Suite Results

| Benchmark | Latency (`ns/op`) | Memory (`B/op`) | Allocations (`allocs/op`) |
|---|---:|---:|---:|
| `BenchmarkBaseline_ManualStdlibHS256-12` *(unhardened raw stdlib)* | `6,626 ns/op` | `2,658 B/op` | `25 allocs/op` |
| `BenchmarkSign_AllAlgorithms/HS256-12` | `13,503 ns/op` | `3,138 B/op` | `30 allocs/op` |
| `BenchmarkSign_AllAlgorithms/HS384-12` | `17,066 ns/op` | `3,555 B/op` | `30 allocs/op` |
| `BenchmarkSign_AllAlgorithms/HS512-12` | `15,911 ns/op` | `3,586 B/op` | `30 allocs/op` |
| `BenchmarkSign_AllAlgorithms/Ed25519-12` | `73,505 ns/op` | `2,771 B/op` | `24 allocs/op` |
| `BenchmarkSign_AllAlgorithms/ES256-12` | `105,333 ns/op` | `9,354 B/op` | `91 allocs/op` |
| `BenchmarkSign_AllAlgorithms/ES384-12` | `599,192 ns/op` | `9,938 B/op` | `99 allocs/op` |
| `BenchmarkSign_AllAlgorithms/ES512-12` | `2,020,886 ns/op` | `11,109 B/op` | `100 allocs/op` |
| `BenchmarkSign_AllAlgorithms/RS256-12` | `2,503,952 ns/op` | `3,749 B/op` | `26 allocs/op` |
| `BenchmarkSign_AllAlgorithms/PS256-12` | `2,517,963 ns/op` | `3,968 B/op` | `32 allocs/op` |
| `BenchmarkVerify_AllAlgorithms/HS256-12` | `32,369 ns/op` | `4,581 B/op` | `69 allocs/op` |
| `BenchmarkVerify_AllAlgorithms/HS384-12` | `33,072 ns/op` | `4,936 B/op` | `69 allocs/op` |
| `BenchmarkVerify_AllAlgorithms/HS512-12` | `32,131 ns/op` | `4,966 B/op` | `69 allocs/op` |
| `BenchmarkVerify_AllAlgorithms/Ed25519-12` | `169,418 ns/op` | `4,088 B/op` | `62 allocs/op` |
| `BenchmarkVerify_AllAlgorithms/ES256-12` | `168,686 ns/op` | `5,453 B/op` | `85 allocs/op` |
| `BenchmarkVerify_AllAlgorithms/ES384-12` | `1,332,208 ns/op` | `6,049 B/op` | `96 allocs/op` |
| `BenchmarkVerify_AllAlgorithms/ES512-12` | `4,378,195 ns/op` | `6,759 B/op` | `96 allocs/op` |
| `BenchmarkVerify_AllAlgorithms/RS256-12` | `81,375 ns/op` | `5,642 B/op` | `72 allocs/op` |
| `BenchmarkVerify_AllAlgorithms/PS256-12` | `104,890 ns/op` | `5,595 B/op` | `76 allocs/op` |
| `BenchmarkVerify_PayloadSizesAndRejection/SmallClaims_HS256-12` | `20,371 ns/op` | `3,076 B/op` | `50 allocs/op` |
| `BenchmarkVerify_PayloadSizesAndRejection/LargeClaims_32Meta_HS256-12` | `85,039 ns/op` | `16,093 B/op` | `173 allocs/op` |
| `BenchmarkVerify_PayloadSizesAndRejection/MalformedToken_FastReject-12` | `1,373 ns/op` | `628 B/op` | `6 allocs/op` |
| `BenchmarkVerify_ConcurrentKeyRing_Ed25519-12` | `23,587 ns/op` | `2,600 B/op` | `43 allocs/op` |
