# `resilience-showcase` — Standalone `rawgo-resilience` Consumer

Demonstrates using `github.com/ericsonweah/rawgo/primitives/resilience` directly in an ordinary Go application without RawGo MVC:

1. **Uncertain Outcome Protection**: A payment capture that loses its response (`io.ErrUnexpectedEOF`) after dispatch refuses automatic replay (`UncertainPaymentAttempts == 1`) and returns `*resilience.OutcomeError` with `ErrUncertainOutcome` and a reconciliation hint.
2. **Verified External Deduplication Replay**: Authorizes replay with `DeduplicationContract{VerifiedServerContract: true}` and converges across transient transport failures.
3. **Standard Pipeline Composition & HTTP Integration**: Composes `Retryer`, `CircuitBreaker`, `RateLimiter`, and `Bulkhead` under `OrderStandard` (verifying `Bulkhead.InFlight == 0` during retry backoff sleeps), honors `Retry-After`, bounded-drains discarded HTTP bodies (`2048` bytes), and protects an inbound HTTP endpoint with `HTTPAdmissionMiddleware` + `KeyedRateLimiter` under untrusted tenant key floods.

## Run & Test

```sh
cd examples/resilience-showcase
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -race -v ./...
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go run .
```
