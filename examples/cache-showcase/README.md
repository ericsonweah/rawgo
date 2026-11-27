# RawGo Cache Standalone Showcase (`examples/cache-showcase`)

Demonstrates consuming **`rawgo-cache`** (`github.com/ericsonweah/rawgo/primitives/cache`) directly inside an ordinary Go standard-library `net/http` service with **zero RawGo MVC bootstrap, zero sibling primitives, and zero third-party packages**.

## Capabilities Demonstrated

- **64-shard scan-resistant Clock-TinyLFU** (`PolicyClockTinyLFU` + `RejectColdAdmissions: true`)
- **Typed generics & Stale-While-Revalidate** (`TypedCache[Product]`, `RememberTypedSWR`)
- **Negative caching & TTL jitter** (`NegativeTTL` + `TTLJitterRatio`)
- **Encrypted, compressed disk L2 persistence** (`FileBackend` + Gzip + key-bound `AES-256-GCM`)
- **Hierarchical tenant namespaces** (`c.Namespace("tenant:...").Sub("quotas")`)
- **Web-Cache-Deception-safe HTTP ETag middleware** (`c.HTTPMiddleware`)
- **Health & telemetry endpoint** (`c.CheckHealth`, `c.Stats`)

## Verification

```sh
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -race -v ./...
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go run ./cmd/cache-showcase --demo
```
