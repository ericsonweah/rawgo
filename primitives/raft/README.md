# `github.com/ericsonweah/rawgo/primitives/raft` (`v0.2.0`)

Standalone, zero-dependency Raft consensus, durable write-ahead log (`WALStorage`), real network RPC (`TCPTransport` & `HTTPTransport`), linearizable state machine, and fenced distributed lock coordinator built exclusively on the Go standard library.

## Capabilities & Distributed Guarantees

- **Durable Pre-ACK Consensus State (`WALStorage` & `OpenNode`)**:
  - Persists `HardState` (`term`, `votedFor`, `commitIndex`), log entries, and truncations in CRC32C-framed `"RWFTWAL1"` records (`SyncAlways` by default) **before** granting votes (`HandleRequestVote`), acknowledging `HandleAppendEntries`/`HandleInstallSnapshot`, or broadcasting elections/proposals — preventing double-voting and committed-entry loss across restarts.
  - Enforces single-writer directory locking (`LOCK` via `syscall.Flock` on Unix + in-process path registry on all platforms, returning `ErrStorageLocked`).
  - Automatically truncates incomplete torn tail frames on crash recovery (`WALStats.RecoveredTornTail`) while failing closed (`ErrCorruptWAL`) on interior bit-rot or snapshot checksum mismatch.
  - `SaveSnapshot` atomically persists CRC32C-verified snapshots (`snapshot.json`) and compacts `raft.wal`.
- **Concurrent Majority Quorum & Bounded Admission**:
  - `Campaign` (`PreVote` + `RequestVote`) and `BroadcastAppendEntries` fan out RPCs concurrently across peers with per-peer single-flight serialization and majority early return so one slow or unreachable follower does not stall quorum latency.
  - Enforces `MaxInFlightProposals` (`ErrOverloaded`), prunes `applyHistory` (`MaxApplyHistory` and on snapshot), and drains owned callback workers on `Node.Close()`.
- **Explicit Commit Uncertainty & Linearizable Client Sessions**:
  - Distinguishes pre-append rejections (`ErrNotLeader`, `ErrOverloaded`, `ErrStorageSync`) from post-append uncertain commit outcomes (`*UncertainProposalError` / `ErrProposalOutcomeUnknown` / `IsUncertainProposal(err)`).
  - `ReplicatedStateMachine` replicates bounded `(ClientID, SequenceNum)` client sessions across snapshots and restarts so retrying an uncertain proposal returns the original deterministic `ApplyResult` (`Deduplicated: true`) without duplicate side effects.
- **Network & Programmable Transports**:
  - `TCPTransport` (`"RFT1"` length-prefixed binary frames with persistent per-peer socket pooling, `MaxFrameBytes` bounds, deadlines, and optional HMAC-SHA256 `ClusterSecret` peer authentication).
  - `HTTPTransport` + `Node.HTTPHandler` (`MaxRPCBytes` body limits, `X-RawGo-Raft-Signature` HMAC-SHA256 authentication, and `/raft/status`).
  - `MemoryTransport` for deterministic partition/isolation fault-injection tests, plus optional `BFTQuorumGuard` (`3f+1` equivocation slashing).

## Known Scope & Operational Limits

- Single-group Raft replication per `Node`; multi-Raft shard routing is composed by higher-level callers.
- Leader lease reads (`LeaseReadEnabled`) assume bounded clock drift across nodes; set `LeaseReadEnabled: false` to force quorum `ReadIndex` round-trips when clock skew is unbounded.
- Cross-process advisory `LOCK` enforcement uses `syscall.Flock` on `unix` targets (`darwin`, `linux`, `*bsd`); `!unix` targets enforce in-process directory exclusivity only.

## Canonical Isolated Verification

```sh
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
