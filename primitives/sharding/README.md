# RawGo `primitives/sharding` (`v0.2.0`)

Zero-dependency distributed sharding, consistent routing, minimum-cost cluster rebalancing, data-sovereignty placement, Google `Maglev` $O(1)$ permutation tables, Lamping–Veach `JumpConsistentHash`, and zero-downtime online range-split orchestration.

## Capabilities (`v0.2.0`)

- **Google `MaglevTable` (`DefaultMaglevTableSize = 65537`)**:
  - Prime-slot $O(1)$ zero-allocation consistent lookup table (`NewMaglevTable`, `NewWeightedMaglevTable`) with smooth heterogeneous weight turns and minimal slot disruption (`< 1.1 / N`) on backend addition or removal.
- **Lamping–Veach Jump Consistent Hash (`JumpConsistentHash`, `JumpConsistentHashBuckets`, `JumpConsistentHashKey`)**:
  - $O(\ln N)$ zero-allocation uniform bucket assignment across `int32`, `int`, and string partition keys.
- **Zero-Downtime Online Shard Range-Split State Machine (`ShardSplitOrchestrator`, `RangeShard`)**:
  - Deterministic `READ_OLD -> BACKFILL_SHADOW -> DUAL_WRITE_CATCHUP -> ATOMIC_CUTOVER` migration pipeline with causal LSN watermarks (`applyIfNewer`), CDC delta replay, and idempotency ledger guaranteeing zero lost writes and zero duplicate writes under concurrent mutations.
- **Bounded-Load Virtual-Node Ring (`ConsistentRing`), Rendezvous HRW (`RendezvousTopK`), Sovereign Placement (`SovereignRingRouter`), & Min-Cost Flow Rebalancing (`ComputeMinCostShardRebalanceSchedule`)**.
