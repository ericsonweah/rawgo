# `examples/discovery-showcase`

Standalone ordinary-Go showcase for **`github.com/ericsonweah/rawgo/primitives/discovery`** with zero MVC or third-party dependencies.

## Scenarios Demonstrated
1. **Direct Local Registry**: Multi-endpoint instance registration, generation replacement, stale deregistration rejection (`ErrStaleGeneration`), and filtered resolution.
2. **Cross-Process Network Registration & Discovery**: Spawns a separate OS child process that registers and renews over HTTP using `discovery.Client` and `HMACAuthenticator`, while the parent process resolves the service over HTTP using `TokenAuthenticator`.
3. **Leases, Readiness, Draining & Watch Resynchronization**: Verifies `ReadinessUnready -> ReadinessReady`, `LifecycleDraining` exclusion from normal resolution, rejection of late renewals after lease expiration (`ErrLeaseExpired`), and a `Watch` consumer recovering from `EventResyncRequired` (`ErrCursorExpired`).
4. **Coordinated Graceful Shutdown**: Verifies `Agent.Shutdown(ctx)` drains and deregisters only owned registrations while leaving peer registrations untouched.

## Run Commands

```sh
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go run .
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -race -v ./...
```
