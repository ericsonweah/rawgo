# `primitives/raft` — Zero-Dependency Distributed Raft Consensus, Replicated Log & Leases Engine

`primitives/raft` provides a pure-Go, zero-third-party-dependency implementation of the Raft consensus protocol, including:

- **Leader Election & Pre-Vote**: Term-based leader election with log up-to-date verification and optional Pre-Vote to prevent partitioned nodes from disrupting stable leaders.
- **Replicated Log & Quorum Commit**: `AppendEntries` replication with fast conflict-term/index rollback, majority quorum `commitIndex` advancement, and deterministic state machine application.
- **Compacted Snapshots (`InstallSnapshot`)**: Log compaction and snapshot installation for lagging or newly healed followers.
- **Linearizable `ReadIndex` & Leader Lease Reads**: Quorum heartbeat confirmation (`ReadIndex`) and time-bounded leader leases for zero-RTT linearizable local reads.
- **Replicated KV, Distributed Locks with Monotonic Fencing Tokens & Workflow State**: Built-in replicated state machine supporting KV (`put`, `delete`, `cas`), fenced distributed locks (`FencingToken = commitLogIndex`), and workflow state coordination.
