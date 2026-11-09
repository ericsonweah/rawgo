# RawGo `primitives/sharding`

Zero-dependency distributed Consistent-Hashing Ring with Bounded-Load virtual nodes, Highest Random Weight (Rendezvous / HRW) sharding, Google Jump Consistent Hash, and minimal-movement live shard rebalancing planner.

## Capabilities

- **Bounded-Load Consistent Hash Ring (`ConsistentRing`)**: Virtual-node ring supporting standard `Locate(key)` and Mirrokni et al. $(1+\epsilon)$ `LocateBounded(key, loads, totalLoad, epsilon)` overflow routing.
- **Highest Random Weight / Rendezvous Hashing (`RendezvousTopK`)**: Stateless deterministic Top-$K$ replica selection without ring coordination.
- **Jump Consistent Hash (`JumpConsistentHash`)**: Lamping & Veach $O(\ln N)$ zero-memory uniform bucket assignment.
- **Minimal-Movement Rebalance Planner (`PlanRebalance`)**: Computes exact partition migrations when adding or draining nodes.
