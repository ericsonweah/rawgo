# `rawgo-payment` Performance & Fuzzing Report (`v0.1.0`)

## Environment

- **Go Toolchain**: `go1.27.3 darwin/amd64`
- **CPU**: `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz` (`12` logical cores)
- **Isolation**: `GOWORK=off GOPROXY=off`

## Benchmark Results

Reproduce with:
```bash
cd primitives/payment
GOWORK=off GOPROXY=off go test -run=^$ -bench=. -benchmem .
```

| Benchmark | Iterations | Latency (`ns/op`) | Bytes (`B/op`) | Allocations (`allocs/op`) |
|---|---:|---:|---:|---:|
| `BenchmarkMoneyArithmeticAndAllocate-12` | `893,872` | `1,169 ns/op` | `440 B/op` | `16 allocs/op` |
| `BenchmarkCreateAndCapturePayment-12` | `4,135` | `313,606 ns/op` | `32,841 B/op` | `406 allocs/op` |
| `BenchmarkIdempotencyHit-12` | `26,347` | `41,729 ns/op` | `5,744 B/op` | `27 allocs/op` |
| `BenchmarkWebhookVerifyAndProcess-12` | `54,902` | `21,487 ns/op` | `2,472 B/op` | `18 allocs/op` |

## Fuzzing Verification

Reproduce with:
```bash
cd primitives/payment
GOWORK=off GOPROXY=off go test -run=^$ -fuzz=^FuzzParseDecimalMoney$ -fuzztime=2s .
GOWORK=off GOPROXY=off go test -run=^$ -fuzz=^FuzzMoneyAllocate$ -fuzztime=2s .
GOWORK=off GOPROXY=off go test -run=^$ -fuzz=^FuzzValidateNoRawCardData$ -fuzztime=2s .
GOWORK=off GOPROXY=off go test -run=^$ -fuzz=^FuzzVerifyHMACWebhookHeader$ -fuzztime=2s .
```

| Fuzz Target | Executions | Interesting Corpus Additions | Invariant Verified |
|---|---:|---:|---|
| `FuzzParseDecimalMoney` | `20,564` | `74` | Exact decimal string parsing & `FormatDecimal()` round-trip conservation |
| `FuzzMoneyAllocate` | `38,422` | `7` | Foemmel penny allocation sum conservation (`sum(shares) == total`) |
| `FuzzValidateNoRawCardData` | `10,885` | `49` | Zero panics on arbitrary PAN/CVV/metadata inputs |
| `FuzzVerifyHMACWebhookHeader` | `26,592` | `55` | Constant-time HMAC header parser resilience against malformed headers |
