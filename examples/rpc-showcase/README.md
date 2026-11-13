# `rpc-showcase` (`github.com/ericsonweah/rawgo/examples/rpc-showcase`)

Standalone reference application demonstrating `rawgo-rpc` (`github.com/ericsonweah/rawgo/primitives/rpc`) in an ordinary Go application **without** RawGo MVC or any sibling primitives.

## What It Demonstrates

1. **Multiplexed Binary Wire Protocol v1 with mTLS & Verified Peer Identity**:
   - Mutual TLS (`BuildServerTLSConfig` / `BuildClientTLSConfig`) with verified peer certificate extraction (`VerifiedPeerFromContext` -> `"checkout-caller.local"`).
2. **Versioned Contract Negotiation**:
   - Client requests `"v1.0"` against a method registered at `"v1.2"` (`MinCompatibleVersion: "v1.0"`), negotiating `"v1.2"`.
3. **Payload-Verified Idempotency Deduplication**:
   - Replaying `"idem-res-001"` with the identical payload returns the cached `"RES-1"` reservation without re-executing the handler (`rpc-idempotent-replayed: true`), while reusing `"idem-res-001"` with a different unit count is deterministically rejected with `ErrIdempotencyConflict`.
4. **Cooperative Wire Cancellation (`FrameCancel`)**:
   - Canceling an in-flight call's `context.Context` transmits `FrameCancel` to abort the remote handler immediately.
5. **Dual Binary + Standard `net/http` (`ServeHTTP`) Serving**:
   - The exact same `rpc.Server` serves both binary multiplexed TCP/TLS connections and standard HTTP `POST /rpc/<Service>/<Method>` calls.

## Run & Test

```sh
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go run .
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -race -v ./...
```
