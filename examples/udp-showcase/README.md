# `udp-showcase` — Standalone `rawgo-udp` Reference Application

Demonstrates direct, standalone consumption of `github.com/ericsonweah/rawgo/primitives/udp` (`v0.1.0`) without `mvc`:
- Parameterized UDP routing (`METRIC :region :service`)
- Correlated request–response (`Client.Call`) and `IdempotencyMiddleware`
- Explicit receipt acknowledgements (`Client.SendWithAck` -> `StageAckReceived`)
- Stateless HMAC-SHA256 source-address verification (`CookieChallengeMiddleware`) & anti-amplification release
- Multi-datagram fragmentation & reassembly (`Client.CallFragmented` + `FragmentAssemblerMiddleware`)
- Multi-response service discovery (`Client.CallMulti`)

## Verification

```sh
cd examples/udp-showcase && GOWORK=off go test -race -v ./...
```
