# primitives/gossip (`v0.2.0`)

Standalone zero-dependency cluster membership, failure detection, and state synchronization primitive for Go.

## Capabilities
- **Hayashibara Phi-Accrual Failure Detector (`PhiAccrualDetector`)**: Sliding-window inter-arrival heartbeat distribution (`-log10(P_later)`) with configurable minimum standard deviation floor.
- **SWIM Epidemic Membership (`SWIMNode`)**: Incarnation-based suspicion refutation, bounded infection-style piggyback queues (`SelectPiggybackFitting`), configurable `SuspectTimeout` (`StatusSuspect` -> `StatusDead`), `SweepTimeouts`, and graceful `Leave`.
- **`"RGS1"` UDP Datagram Transport (`ClusterAgent`)**: Real OS `net.UDPConn` SWIM failure detector with MTU-safe piggyback trimming (`MaxDatagramBytes`), direct `PING`/`ACK`, indirect `PING-REQ(k)` relay probing to prevent false suspicions under asymmetric packet loss, and optional constant-time HMAC-SHA256 cluster authentication.
- **Incremental Dirty-Bucket Merkle Anti-Entropy (`AntiEntropyStore` + `"RGST1"` TCP Sync)**: 16-bucket SHA-256 Merkle tree that rehashes only mutated buckets (`O(1)` clean digest), LWW `Delete` tombstones + `PruneTombstones`, `MaxEntries`/`MaxValueBytes` bounds, and bounded push-pull TCP delta synchronization (`SyncAntiEntropyTCP`).
- **Ergodic Mixing Analysis (`AnalyzeGossipErgodicMixingAndKemeny`)**: Stationary distribution, Kemeny constant, and total-variation mixing step diagnostics for peer walk matrices.

## Guarantees & Non-Goals
- Provides **eventual consistency** (LWW timestamp + origin tie-breaking) and weakly-consistent epidemic membership; use `primitives/raft` when linearizable quorum consensus is required.
- Zero third-party and zero sibling RawGo dependencies (`CGO_ENABLED=0` stdlib only).
