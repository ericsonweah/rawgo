# `examples/microservice-showcase` — Standalone `rawgo-microservice` Application

Demonstrates consuming `github.com/ericsonweah/rawgo/primitives/microservice` (`v0.2.0`) directly in an ordinary Go application without RawGo MVC or any sibling primitives:

1. Dynamic service registration & discovery (`InMemoryRegistry`).
2. Mutual TLS (`mTLS`) + `HMAC-SHA256` request signing (`ServiceAuthenticator`) with replay protection.
3. Versioned typed service contracts (`RegisterTypedEndpoint`, `CallTyped`, `CallLocalTyped`).
4. Resilience (`CircuitBreaker`, idempotency-safe retry with `RetryBudget`, `LeastLoadedBalancer`).
5. Durable asynchronous messaging (`EventBroker`) and compensating workflows (`SagaOrchestrator`).

## Run

```sh
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -v ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go run .
```
