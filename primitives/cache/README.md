# `rawgo.local/primitives/cache`

Standalone, zero-dependency concurrent TTL cache primitive for Go with prefix/tag invalidation and singleflight stampede protection.

## Capabilities

- **TTL Expiration & Capacity Eviction**: Per-entry TTLs and bounded entry counts.
- **Selective Invalidation**: `Delete`, `InvalidatePrefix`, and `InvalidateTag`.
- **Stampede-Coalesced `Remember`**: Coalesces concurrent misses for the same key into a single loader execution while ensuring failed loader calls are never cached.

## Isolated Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
```
