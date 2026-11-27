# `examples/session-showcase` — Standalone `rawgo-session` Demonstration

This example application consumes [`github.com/ericsonweah/rawgo/primitives/session`](../../primitives/session) directly in a standard library `net/http` server without importing `github.com/ericsonweah/rawgo/mvc` or any sibling RawGo primitive.

## Capabilities Demonstrated

1. **Bounded 32-Shard MemoryStore**: `session.NewBoundedMemoryStore(4096)` with automatic LRU capacity management and revocation tombstones.
2. **Pre-Auth Shopping Cart to Post-Auth Session Regeneration**: Preserves generic typed values (`session.SetTyped` / `session.GetTyped[CheckoutCart]`) across `Session.Regenerate` while rotating the session ID, rotating the session-bound CSRF secret, and preserving the original `AbsoluteExpiresAt` ceiling.
3. **Session-Bound BREACH-Resistant CSRF Middleware**: `mgr.CSRFMiddleware(nil)` protecting `POST` routes using one-time XOR-masked tokens from `Session.CSRFToken()`.
4. **Step-Up Authentication (`RequireRecentAuthMiddleware`)**: Protecting `/sudo/api-keys/rotate`.
5. **Server-Side Logout (`Session.Destroy`)**: Immediately deletes and tombstones the server-side session record and emits a clearing `Set-Cookie`.

## Verification

```sh
cd examples/session-showcase
GOWORK=off GOPROXY=off GOSUMDB=off go test -v -race ./...
GOWORK=off GOPROXY=off GOSUMDB=off go run .
```
