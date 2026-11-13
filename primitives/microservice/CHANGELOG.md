# Changelog — `rawgo-microservice` (`github.com/ericsonweah/rawgo/primitives/microservice`)

## `v0.2.0` (2026-11-03)

### Added
- **Service Lifecycle & Contracts (`service.go`)**:
  - `Service` with lifecycle transitions (`StateCreated` -> `StateStarting` -> `StateRunning` -> `StateDraining` -> `StateStopped`), liveness/readiness/dependency checks, `/_ms/healthz`, `/_ms/readyz`, `/_ms/info`, `/_ms/metrics`.
  - Versioned typed endpoints (`RegisterTypedEndpoint`), NDJSON streaming (`RegisterStreamEndpoint`), idempotency response cache, and hybrid in-process execution (`CallLocal`, `CallLocalTyped`).
- **Service Discovery & Load Balancing (`discovery_and_lb.go`)**:
  - `StaticResolver`, `InMemoryRegistry` (with HTTP registry handler + `HTTPRegistryClient` + `StartHealthProber`), and `DNSResolver`.
  - `RoundRobinBalancer`, `WeightedRoundRobinBalancer`, `LeastLoadedBalancer`, `RandomBalancer`, and `ZoneAwareBalancer`.
- **Resilience & Pooled Client (`resilience_and_client.go`)**:
  - `Bulkhead`, `CircuitBreaker`, `RetryBudget`, `RetryPolicy`, and pooled `Client` (`Call`, `CallTyped`, `CallStream`).
- **Asynchronous Event Broker & Sagas (`messaging_and_saga.go`)**:
  - `EventBroker` with `Ack`/`Nack`, partition-key ordered lanes, deduplication, optional durable `SpoolDir`, and DLQ replay.
  - `SagaOrchestrator` with reverse-order compensating actions (`SagaCompleted`, `SagaCompensated`, `SagaCompensationFailed`).
- **Security & Telemetry (`security_and_telemetry.go`)**:
  - `ServiceAuthenticator` (`HMAC-SHA256` keyring + nonce replay detection), `GenerateSelfSignedServiceCert`, `BuildMTLSConfig`, W3C `TraceContext`, and lock-free `TelemetryCollector`.
