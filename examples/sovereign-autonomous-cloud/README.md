# Self-Healing Sovereign Cloud Orchestrator, OCI Runtime, Reconcile Loops & Raft Control Plane (`examples/sovereign-autonomous-cloud`)

`sovereign-autonomous-cloud` is Flagship Application #19 in the RawGo ecosystem, uniting **8 standalone RawGo primitives** (`primitives/raft`, `primitives/deploy`, `primitives/reconcile`, `primitives/discovery`, `primitives/resilience`, `primitives/telemetry`, `primitives/router`, and `primitives/view`) into a zero-third-party-dependency self-healing cloud control plane and OCI container runtime orchestrator.

## Capabilities Demonstrated

1. **Raft Consensus Leader Election, Linearizable ReadIndex & Distributed Fencing Locks (`primitives/raft`)**:
   - Elects a 3-node control-plane leader with Pre-Vote protection, commits the cluster control epoch to the replicated log, and issues monotonic fencing tokens for the active controller-manager.
2. **Content-Addressable OCI Tar+Gzip LayerStore, Whiteout Tombstones & Sandbox Isolation (`primitives/deploy`)**:
   - Builds deterministic tar+gzip OCI layers with `sha256:` content digests, applies `.wh.` whiteout tombstones when assembling layered root filesystems, and strips sensitive host secrets (`AWS_SECRET_ACCESS_KEY`, `DATABASE_MASTER_PASSWORD`) via `SandboxSpec.FilterEnvironment`.
3. **Level-Triggered State-Convergence Reconcile Loop, Drift Healing & Finalizers (`primitives/reconcile`)**:
   - Converges declarative `CloudWorkloadDesired` specs (`Replicas: 3`), heals simulated out-of-band replica crashes via `RunResync`, and enforces clean finalizer-gated resource deletion.
4. **Generation-Fenced Service Discovery & Graceful Draining (`primitives/discovery`)**:
   - Registers pod instances with monotonic generation counters, fences out stale generation-1 zombie heartbeats (`ErrStaleGeneration`), and excludes draining pods from live traffic resolution.
5. **3-Axis Uncertain-Outcome Retry Refusal, Dedup Replay & Kalman-PID Concurrency (`primitives/resilience`)**:
   - Refuses blind retries when a non-idempotent volume attachment fails with an uncertain commit outcome, converges idempotent VIP allocations via `DeduplicationContract`, and adapts concurrency limits using `KalmanPIDConcurrencyController`.
6. **W3C Distributed Trace Waterfall & Brendan Gregg CPU Flamegraph (`primitives/telemetry`)**:
   - Assembles a multi-service critical-path span waterfall (`cloud-api-server` $\to$ `raft-consensus-engine` $\to$ `oci-runtime-daemon`) and aggregates stack samples into a hierarchical CPU flamegraph tree.

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
