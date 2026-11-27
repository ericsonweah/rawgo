# rawgo-feature (`primitives/feature`)

`github.com/ericsonweah/rawgo/primitives/feature` is a 100% zero-third-party-dependency feature flag, progressive rollout, deterministic SHA-256 percentage bucketing, multivariate A/B/n experimentation, attribute targeting, and crash-safe WAL persistence engine for Go applications and RawGo MVC.

## Capabilities

- **Deterministic SHA-256 Consistent Bucketing**: `ComputeBucket(flagKey, salt, subjectKey)` maps subjects uniformly into `0..9999` basis points (`0.01%` granularity) without external state.
- **Attribute Targeting Rules**: `OpEquals`, `OpNotEquals`, `OpIn`, `OpNotIn`, `OpContains`, `OpPrefix`, `OpSuffix`, `OpSemVerGTE`, and `OpCIDR`.
- **Kill-Switches, Prerequisites & Time Schedules**: Instant kill-switch override (`ReasonKillSwitch`), cycle-safe flag prerequisites, and `ActiveFrom`/`ActiveUntil` windows.
- **Crash-Safe WAL & Snapshot Compaction**: `Open(dir)` persists updates in a CRC32-framed WAL with torn-tail recovery and atomic `.snapshot.json` compaction.

## Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
GOWORK=off GOPROXY=off go test -fuzz=FuzzEvaluateAndBucketing -fuzztime=3s ./...
```
