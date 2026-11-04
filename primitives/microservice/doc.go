// Package microservice provides RawGo's zero-dependency, self-contained distributed
// services foundation (`rawgo-microservice`).
//
// It extends Go's standard library (`net/http`, `net`, `crypto/tls`, `crypto/hmac`,
// `context`, `log/slog`) with:
//   - Explicit service lifecycle management, readiness/liveness probes, dependency
//     readiness gates, and graceful request draining (`Service`).
//   - Versioned request/response and streaming NDJSON contracts, automatic input
//     validation, and hybrid in-process (`CallLocal`) vs network (`Client.Call`) execution.
//   - Service discovery (`StaticResolver`, `InMemoryRegistry`, `HTTPRegistryResolver`,
//     and `DNSResolver`) and load balancing (`RoundRobinBalancer`, `WeightedRoundRobinBalancer`,
//     `LeastLoadedBalancer`, `RandomBalancer`, `ZoneAwareBalancer`).
//   - Fault tolerance and resilience: per-endpoint/instance `CircuitBreaker`, bounded
//     `Bulkhead` admission control, idempotency-safe exponential backoff retries with
//     full jitter, and token-bucket `RetryBudget` storm protection.
//   - Asynchronous event-driven messaging (`EventBroker`) with Ack/Nack, consumer
//     concurrency, partition-key ordering, deduplication, optional disk spooling,
//     and dead-letter replay, plus multi-step `SagaOrchestrator` compensating workflows.
//   - Distributed security: mutual TLS (`mTLS`) configuration and `ServiceAuthenticator`
//     HMAC-SHA256 request signing with nonce replay protection.
//   - W3C `traceparent` propagation and lock-free service/client telemetry (`TelemetryCollector`).
//
// Importing this package never starts background goroutines, opens network listeners,
// or mutates global state.
package microservice
