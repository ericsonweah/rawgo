# Standalone `rawgo-reconcile` Showcase (`examples/reconcile-showcase`)

This standalone Go application consumes `github.com/ericsonweah/rawgo/primitives/reconcile` directly without RawGo MVC or any other RawGo primitive.

## What It Demonstrates

1. **`RunMinimalExample`**:
   - Converging desired replica state (`rev-1`),
   - Detecting out-of-band external drift via `Engine.RunResync`,
   - Repairing the drifted resource back to `rev-1`, and
   - Shutting down cleanly.
2. **`RunEdgeRoutingScenario`**:
   - Multi-resource reconciliation across `prod/TLSCertificate/edge-tls` and `prod/IngressRoute/checkout-route` with a durable `FileEffectLedger`,
   - Prerequisite blocking (`Attempt.WaitOnPrerequisite`) and automatic dependent wakeup when `TLSCertificate` converges,
   - External side-effect timeout (`Attempt.BeginEffect` -> `PhaseUncertain`) healed idempotently via `Config.EffectVerifier` without duplicate cloud mutation,
   - Duplicate trigger coalescing during burst updates,
   - Out-of-band drift detection and repair via resynchronization,
   - Permanent failure (`PhaseFailedPermanent`) halting retries on bad specification (`rev-3-bad`) and automatic recovery on `rev-4`,
   - Finalizer-aware deletion (`PhaseConvergedAbsent`), recreation under a new incarnation UID (`uid-route-2`), and fencing of stale triggers for the retired incarnation (`ErrIncarnationMismatch`).

## Verification

```bash
cd examples/reconcile-showcase
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=1 go test -race -v ./...
GOWORK=off GOPROXY=off GOSUMDB=off go run .
```
