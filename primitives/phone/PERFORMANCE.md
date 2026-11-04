# Performance & Benchmark Evidence — `rawgo-phone` (`v0.2.0`)

## Architectural Optimizations

1. **Zero-Allocation Calling-Code Existence Lookup (`MetadataRegistry.HasCallingCode`)**
   - `extractCallingCode` queries `reg.HasCallingCode(cc)` under an `RLock` without copying the underlying `[]RegionPlan` slice. Adding `HasCallingCode` reduced `BenchmarkParseE164` memory allocations from `4,912 B/op` down to **`48 B/op` (`3 allocs/op`)** — a **99.0% allocation reduction**.
2. **Pre-Sized Builders & Single-Pass Rune Normalization**
   - `normalizeRunes` and `cleanDialCharacters` pre-size `strings.Builder` buffers to the input length and avoid regular-expression compilation or backtracking on the hot path.
3. **O(1) Shared Calling-Code Prefix Disambiguation**
   - `MetadataRegistry` indexes territory area codes in `areaCodeMap[callingCode][prefix]` so disambiguating `+1` (NANP), `+7` (`RU`/`KZ`), and `+44` (`GB`/`JE`/`GG`/`IM`) completes in at most 5 map lookups.

---

## Measured Benchmark Results

- **Environment**: `go1.27.3 darwin/amd64`
- **CPU**: `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz`
- **Command**:
  ```sh
  cd primitives/phone && GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -bench=. -benchmem -run=^$ ./...
  ```

| Benchmark | Iterations | Latency (`ns/op`) | Bytes (`B/op`) | Allocs (`allocs/op`) |
|---|---:|---:|---:|---:|
| `BenchmarkParseE164-12` | `277,186` | `3,637 ns/op` | `48 B/op` | `3 allocs/op` |
| `BenchmarkParseNationalFormatted-12` | `505,423` | `2,805 ns/op` | `56 B/op` | `3 allocs/op` |
| `BenchmarkValidate-12` | `374,527` | `3,288 ns/op` | `64 B/op` | `4 allocs/op` |
| `BenchmarkFormatAllStyles-12` | `448,370` | `2,329 ns/op` | `304 B/op` | `16 allocs/op` |
| `BenchmarkParseBatch10-12` | `51,609` | `21,961 ns/op` | `2,528 B/op` | `31 allocs/op` |
| `BenchmarkVerificationOTPFlow-12` | `14,733` | `94,474 ns/op` | `4,727 B/op` | `64 allocs/op` |
