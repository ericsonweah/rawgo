# Performance & Resource Bounds — `rawgo-resilience`

## Measurement Environment

- **OS / Architecture**: `darwin/amd64`
- **CPU**: `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz` (12 logical threads)
- **Go Toolchain**: `go version go1.27.3 darwin/amd64`
- **Command**:
  ```sh
  cd primitives/resilience && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -run=^$ -bench=. -benchmem .
  ```

## Benchmark Results

| Benchmark | Iterations | Latency (`ns/op`) | Bytes (`B/op`) | Allocations (`allocs/op`) | Notes |
|---|---:|---:|---:|---:|---|
| `BenchmarkDirectExecution-12` | `1000000000` | `0.4370 ns/op` | `0 B/op` | `0 allocs/op` | Baseline unguarded function call |
| `BenchmarkBulkheadHealthy-12` | `6743977` | `149.6 ns/op` | `32 B/op` | `2 allocs/op` | Uncontended permit acquire + release |
| `BenchmarkCircuitBreakerOpenReject-12` | `5509304` | `193.2 ns/op` | `0 B/op` | `0 allocs/op` | Fast-fail open circuit rejection (zero allocations) |
| `BenchmarkRateLimiterAllow-12` | `5039554` | `307.9 ns/op` | `96 B/op` | `1 allocs/op` | Immediate token-bucket admission |
| `BenchmarkCircuitBreakerHealthy-12` | `3632211` | `409.5 ns/op` | `24 B/op` | `1 allocs/op` | Generation-fenced lease + sliding-window bucket update |
| `BenchmarkBulkheadContended-12` | `2116642` | `683.3 ns/op` | `148 B/op` | `3 allocs/op` | Parallel contended FIFO admission (`RunParallel`) |
| `BenchmarkRetryerHealthy-12` | `1125782` | `956.7 ns/op` | `696 B/op` | `7 allocs/op` | Context ownership + phase tracker + budget check |
| `BenchmarkPipelineComposedHealthy-12` | `428611` | `3324 ns/op` | `896 B/op` | `13 allocs/op` | Full 4-stage pipeline (`Retry -> Breaker -> Rate -> Bulkhead`) |
| `BenchmarkPipelineComposedFailing-12` | `339189` | `3462 ns/op` | `1007 B/op` | `24 allocs/op` | Transient failure on Attempt 1 + backoff + recovery on Attempt 2 |
| `BenchmarkKeyedRateLimiterFlood-12` | `78378` | `15771 ns/op` | `392 B/op` | `3 allocs/op` | 1,024 rotating keys against `MaxKeys=256` with active-protection preservation |

## Fuzzing Verification

Executed with `GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -run=^$ -fuzz=<Target> -fuzztime=2s .`:

- `FuzzParseRetryAfter`: `82,028` executions (`33,369/sec`), 0 failures. Verifies RFC 9110 delta-seconds and `HTTP-date` parsing never panics or returns negative durations.
- `FuzzCircuitBreakerTransitions`: `35,403` executions (`11,801/sec`), 0 failures. Verifies `HalfOpenInFlightProbes` never drops below `0` or exceeds `HalfOpenMaxProbes` across arbitrary sequences of successes, failures, clock advances, cancellations, double-releases, and resets.
- `FuzzRateLimiterReservations`: `75,804` executions (`36,930/sec`), 0 failures. Verifies token bucket balance invariants hold across arbitrary reservation and cancellation sequences.
- `FuzzRetryBackoffBounds`: `77,378` executions (`35,874/sec`), 0 failures. Verifies all 4 jitter strategies (`JitterFull`, `JitterEqual`, `JitterDecorrelated`, `JitterNone`) strictly stay within `[0, MaxDelay]` without integer overflow.

## Bounded Memory & Resource Guarantees

1. **Zero Background Goroutines**: Importing `github.com/ericsonweah/rawgo/primitives/resilience` or constructing any policy (`Retryer`, `CircuitBreaker`, `Bulkhead`, `RateLimiter`, `Pipeline`, `Keyed*`) starts zero background goroutines and opens zero network connections.
2. **Pre-Allocated Ring Window in `CircuitBreaker`**: Rolling failure rates use a fixed-size ring of `BucketCount` (`1..120`, default `10`) time buckets allocated once at construction time—never an unbounded per-request event slice.
3. **Bounded Waiters**: `Bulkhead` enforces `MaxWaiters` (`0` = fail-fast; `> 0` = bounded FIFO queue). `RateLimiter` enforces `MaxWaiters` and `MaxWaitDuration`.
4. **Bounded Keyed Registries**: `KeyedRateLimiter`, `KeyedCircuitBreakers`, and `KeyedBulkheads` cap tracked keys at `MaxKeys` (`DefaultMaxKeys = 4096`) and refuse to evict actively constrained keys during untrusted key floods.
5. **Bounded Discarded HTTP Response Cleanup**: `HTTPRoundTripper` drains at most `MaxDiscardDrainBytes` (default `8 KiB`) before closing discarded retryable HTTP responses.
