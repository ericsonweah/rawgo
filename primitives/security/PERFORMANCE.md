# `rawgo-security` Performance & Benchmark Evidence (`v0.2.0`)

## Environment

- **Go Toolchain**: `go1.27.3 darwin/amd64`
- **CPU**: `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz` (12 hardware threads)
- **OS**: `darwin/amd64` (macOS)
- **Command**:
  ```bash
  cd primitives/security && GOWORK=off go test -bench=. -benchmem -run=^$ .
  ```

---

## Measured Benchmark Results

| Benchmark | Iterations | Latency (`ns/op`) | Bytes (`B/op`) | Allocations (`allocs/op`) | Notes |
| :--- | ---: | ---: | ---: | ---: | :--- |
| `BenchmarkRateLimiter_LegacyHighCardinality-12` | `186,337` | `19,516 ns/op` | `46 B/op` | `2 allocs/op` | Baseline v0.1.0 single-mutex `RateLimiter` ($O(N)$ map eviction scan under 8,192-key flood) |
| `BenchmarkTokenBucketLimiter_ShardedHighCardinality-12` | `8,009,679` | `162.2 ns/op` | `97 B/op` | `3 allocs/op` | **v0.2.0 32-shard FNV-1a `TokenBucketLimiter` with $O(1)$ per-shard LRU eviction (120.3x speedup)** |
| `BenchmarkCSRFProtector_MaskedVerification-12` | `306,808` | `4,595 ns/op` | `1,584 B/op` | `22 allocs/op` | One-time-pad BREACH unmasking + dual constant-time HMAC-SHA256 verification |
| `BenchmarkCORSPolicy_SimpleRequest-12` | `1,000,000` | `1,412 ns/op` | `1,008 B/op` | `10 allocs/op` | Wildcard subdomain matching (`https://*.rawgo.local`) + `Vary: Origin` header hygiene |
| `BenchmarkWebhookVerifier_HMACSHA256-12` | `388,998` | `2,688 ns/op` | `745 B/op` | `13 allocs/op` | Header parsing + clock-skew check + constant-time HMAC-SHA256 verification |
| `BenchmarkAESCipher_SealOpen-12` | `814,929` | `1,640 ns/op` | `496 B/op` | `6 allocs/op` | AES-256-GCM authenticated encryption + decryption with AAD |
| `BenchmarkJWTSignAndVerifyHS256-12` | `124,406` | `8,099 ns/op` | `3,578 B/op` | `25 allocs/op` | Generic `SignJWT` + `VerifyJWT` with HS256 |
| `BenchmarkJWTSignAndVerifyEdDSA-12` | `11,385` | `107,317 ns/op` | `2,728 B/op` | `14 allocs/op` | Generic `SignJWT` + `VerifyJWT` with Ed25519 |

---

## Fuzz Testing Evidence

All 4 native Go fuzz targets in [`fuzz_bench_test.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/fuzz_bench_test.go) were executed in isolated mode (`GOWORK=off`):

- `FuzzValidateRedirectTarget`: 62,384 executions (`21,102/sec`) — 0 failures.
- `FuzzValidateSafeRelativePath`: 61,733 executions (`20,577/sec`) — uncovered `..0` hidden dot-segment edge case during initial fuzzing; fixed in [`outbound_and_upload.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/outbound_and_upload.go) and re-verified with 0 failures.
- `FuzzWebhookSignatureParse`: 60,493 executions (`23,878/sec`) — 0 failures.
- `FuzzCSRFMaskUnmask`: 61,579 executions (`20,525/sec`) — 0 failures.
