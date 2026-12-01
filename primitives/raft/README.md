# `github.com/ericsonweah/rawgo/primitives/raft` (`v0.3.0`)

Standalone, zero-dependency Raft consensus, Ongaro §6 two-phase joint-consensus dynamic cluster membership (`ProposeMembershipChange`, `AddVoter`, `RemoveServer`, `AddLearner`, `PromoteLearner`), Ongaro §6.4 lease-free coalesced linearizable `ReadIndex` (`ReadIndex`, `ReadIndexLeaseFree`, `LinearizableGetReadIndex`), durable write-ahead log (`WALStorage`), real network RPC (`TCPTransport` & `HTTPTransport`), linearizable state machine, and fenced distributed lock coordinator built exclusively on the Go standard library.

## Capabilities & Distributed Guarantees

- **Ongaro §6 Two-Phase Joint-Consensus Dynamic Cluster Membership (`v0.3.0`)**:
  - Online cluster reconfiguration via `(*Node).AddVoter(ctx, nodeID, addr)`, `(*Node).RemoveServer(ctx, nodeID)`, `(*Node).AddLearner(ctx, nodeID, addr)`, `(*Node).PromoteLearner(ctx, nodeID)`, `(*Node).ProposeMembershipChange(ctx, req)`, and `(*Node).ClusterConfiguration()`.
  - **Immediate Uncommitted Activation & Dual-Majority Quorums**: Phase 1 appends `C_old,new` (`Joint: true`); immediately upon log append (even before commit, per Raft §6), election and replication quorums require **dual majorities** (`majority(C_old) && majority(C_new)`), preventing split-brain elections across disjoint configurations and rolling back cleanly if an uncommitted suffix is truncated.
  - **Concurrency Guard & Automatic Phase 2 Completion**: Concurrent membership changes while `C_old,new` is active or uncommitted are rejected with `ErrMembershipChangeInProgress`. Once `C_old,new` commits, the leader automatically appends and commits `C_new` (including across mid-reconfiguration leader failover). If the active leader removes itself in `C_new`, it commits `C_new` across `C_new`'s majority without counting itself and steps down cleanly to `RoleFollower`.
  - **Non-Voting Learners (`Learners`)**: Receive `AppendEntries` and `InstallSnapshot` catch-up replication without counting toward election or commit quorums (`ErrLearnerCannotCampaign` if asked to campaign) before promotion via `PromoteLearner`.
  - **Durable WAL & Snapshot Configuration Recovery**: `ClusterConfig` (`Voters`, `VotersOld`, `Learners`, `Addresses`, `Joint`) persists across `WALStorage` (`EntryConfigChange`) and `SnapshotMetadata.ClusterConfig`, automatically registering peer addresses on `TCPTransport` and `HTTPTransport`.
- **Ongaro §6.4 Lease-Free Linearizable `ReadIndex` Quorum Barrier + Coalescing (`v0.3.0`)**:
  - `(*Node).ReadIndex(ctx)`, `(*Node).ReadIndexLeaseFree(ctx)`, and `(*Node).LinearizableGetReadIndex(ctx, key)` ensure the leader has committed an entry in its current term, record `readIndex = commitIndex`, confirm leadership via a lightweight **quorum heartbeat round** (never relying on wall-clock leases in `LinearizableGetReadIndex` or when `LeaseReadEnabled: false`), and wait until `lastApplied >= readIndex` (or `ctx.Done()`).
  - **Concurrent Caller Coalescing & Zero WAL Disk Writes**: Concurrent `ReadIndex` callers attach to a shared `readIndexBatch` (`Config.ReadIndexCoalesceWindow`, default `150µs`) so 64 concurrent linearizable reads share a single quorum heartbeat round, append **0 log entries**, and incur **0 WAL disk writes** across both leader and up-to-date followers, while partitioned stale minority leaders fail closed (`ErrQuorumUnreachable` / `ErrNotLeader`).
- **Durable Pre-ACK Consensus State, Binary WAL & Group Commit (`WALStorage` & `OpenNode`)**:
  - Persists `HardState` (`term`, `votedFor`, `commitIndex`), log entries, and truncations in CRC32C-framed `"RWFTWAL1"` records (`SyncAlways` / `SyncGroupCommit` by default) **before** granting votes (`HandleRequestVote`), acknowledging `HandleAppendEntries`/`HandleInstallSnapshot`, or broadcasting elections/proposals — preventing double-voting and committed-entry loss across restarts.
  - Encodes `HardState` and `LogEntry` batches using zero-reflection binary frames (`walRecordHardStateBin`, `walRecordAppendEntriesBin`) while remaining 100% replay-compatible with legacy JSON frames, and streams WAL replay through `bufio.Reader` without loading the entire file onto the heap.
  - Work-conserving leader-follower group commit coalesces concurrent `SaveState` and `Propose`/`ProposeRaw` callers (plus explicit `ProposeBatch(ctx, ops)`) into a single batched binary WAL write + `fsync` + quorum replication round.
  - Includes standalone static `CGO_ENABLED=0` CLI `cmd/rawgo-raft` (`RunCLI`: `inspect`, `self-test`, `bench-wal`).
  - Enforces single-writer directory locking (`LOCK` via `syscall.Flock` on Unix + in-process path registry on all platforms, returning `ErrStorageLocked`).
  - Automatically truncates incomplete torn tail frames on crash recovery (`WALStats.RecoveredTornTail`) while failing closed (`ErrCorruptWAL`) on interior bit-rot or snapshot checksum mismatch.
  - `SaveSnapshot` atomically persists CRC32C-verified snapshots (`snapshot.json`) and compacts `raft.wal`.
- **Concurrent Majority Quorum, Bounded Admission & Linearizable Client Sessions**:
  - `Campaign` (`PreVote` + `RequestVote`) and `BroadcastAppendEntries` fan out RPCs concurrently across peers with per-peer single-flight serialization and majority early return.
  - Enforces `MaxInFlightProposals` (`ErrOverloaded`), distinguishes pre-append rejections from `*UncertainProposalError` (`ErrProposalOutcomeUnknown` / `IsUncertainProposal`), and replicates bounded `(ClientID, SequenceNum)` client sessions across snapshots and restarts.
- **Network & Programmable Transports**:
  - `TCPTransport` (`"RFT1"` length-prefixed binary frames with persistent per-peer socket pooling, `SetPeer` / `RemovePeer`, `MaxFrameBytes` bounds, deadlines, and optional HMAC-SHA256 `ClusterSecret` peer authentication).
  - `HTTPTransport` + `Node.HTTPHandler` (`SetPeer` / `RemovePeer`, `MaxRPCBytes` body limits, `X-RawGo-Raft-Signature` HMAC-SHA256 authentication, and `/raft/status`).
  - `MemoryTransport` for deterministic partition/isolation fault-injection tests, plus optional `BFTQuorumGuard` (`3f+1` equivocation slashing).

## Representative Benchmarks (`v0.3.0`)

Measured with `CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -run=^$ -bench 'Benchmark(ReadIndex|JointConsensus)' -benchmem -count=3 ./...` on `darwin/amd64` (`Intel(R) Core(TM) i9-9980HK CPU @ 2.40GHz`; medians of 3 runs):

| Benchmark | Latency (`ns/op`) | Memory (`B/op`) | Allocations (`allocs/op`) | Notes |
|---|---:|---:|---:|---|
| `BenchmarkReadIndexCoalesced-16` | `2,232` (`2.23 µs`) | `98` | `2` | Coalesced Ongaro §6.4 lease-free `LinearizableGetReadIndex` on 3-node durable `WALStorage` (`SyncAlways`) cluster (`0` WAL disk writes) — **44,613x faster**, **73.0x less memory** than log-proposing read |
| `BenchmarkReadIndexLogProposeComparison-16` | `99,576,670` (`99.58 ms`) | `7,154` | `93` | Log-appending `ProposeRaw` linearizable read barrier on the same 3-node durable `WALStorage` (`SyncAlways`) cluster |
| `BenchmarkJointConsensusReconfig-16` | `245,702` (`0.246 ms`) | `45,431` | `495` | Full `AddVoter` + `RemoveServer` cycle (`2` two-phase $C_{\text{old,new}} \to C_{\text{new}}$ joint-consensus reconfigurations = `4` committed config transitions) |

## Known Scope & Operational Limits

- Single-group Raft replication per `Node`; multi-Raft shard routing is composed by higher-level callers.
- `LinearizableGetReadIndex` and default `ReadIndex` (`LeaseReadEnabled: false`) require zero clock-skew assumptions; optional leader lease reads (`LeaseReadEnabled: true`) assume bounded clock drift across nodes.
- Cross-process advisory `LOCK` enforcement uses `syscall.Flock` on `unix` targets (`darwin`, `linux`, `*bsd`); `!unix` targets enforce in-process directory exclusivity only.

## Canonical Isolated Verification

```sh
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
