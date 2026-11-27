# Origin and Provenance — `rawgo-resilience`

## Authorship and Ownership

`github.com/ericsonweah/rawgo/primitives/resilience` (`rawgo-resilience`) is a first-party, clean-room Go standard-library-only implementation created specifically for the RawGo ecosystem.

- **Third-Party Code**: None (`0` external module dependencies, `0` vendored/copied third-party packages, `0` `golang.org/x/...` imports, `0` CGo dependencies).
- **Sibling Primitive Imports**: None. `github.com/ericsonweah/rawgo/primitives/resilience` does not import any other RawGo primitive (`rawgo-concurrency`, `rawgo-microservice`, `rawgo-reconcile`, `rawgo-security`, etc.) or MVC package.

## Relationship to Existing RawGo Code

Prior to the creation of `github.com/ericsonweah/rawgo/primitives/resilience`, narrower domain-specific helpers existed inside other isolated modules:

| Location | Scope in Original Module | Relationship to `rawgo-resilience` |
|---|---|---|
| `primitives/microservice/resilience_and_client.go` | RPC-specific breaker/bulkhead/retry wrapper coupled to `rawgo-microservice` client metadata | Retained intact in `rawgo-microservice` for backward compatibility. `rawgo-resilience` is a clean-room, general-purpose foundational primitive with generation-fenced circuit breakers, 3-axis outcome/replay classification, permit-retaining early-return bulkheads, token-bucket reservations, and RFC 9110 `Retry-After` HTTP round-trippers. |
| `primitives/concurrency` | Bounded worker pools, pipelines, and errgroups | Separate problem domain (structured task concurrency vs. fault-tolerance policies). Zero code copied. |
| `primitives/reconcile` | Durable idempotency ledger and outbox pattern | Complementary domain. `rawgo-resilience` accepts `DeduplicationContract` metadata from callers that verify server-side deduplication via systems like `rawgo-reconcile`, without importing `rawgo-reconcile`. |

## Standards and Specifications Consulted

- **RFC 9110 (HTTP Semantics)**: Section 9.2.2 (Idempotent Methods) and Section 10.2.3 (`Retry-After` header field delta-seconds and `HTTP-date` parsing).
- **Go Standard Library (`context`, `net/http`, `sync`, `sync/atomic`, `time`, `errors`, `math`)**: Native contracts used directly at all public boundaries.
