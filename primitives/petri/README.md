# `primitives/petri` — Zero-Dependency Petri-Net Formal Verification, State-Space Reachability Explorer & Deadlock/Safety Model Checker

`primitives/petri` provides a 100% pure-Go, zero-dependency Place/Transition Petri-Net execution and formal verification engine featuring weighted input/output arcs, zero-testing inhibitor arcs, BFS state-space reachability exploration, deadlock detection, $k$-boundedness proofs, quasi-liveness verification, and safety invariant model checking with shortest-path counterexample traces.

## Highlights

- **Place/Transition Petri-Net with Inhibitor Arcs**: Supports weighted input consumption, weighted output production, place capacity bounds, and inhibitor arcs.
- **Exhaustive BFS State-Space Explorer (`Explore`)**: Computes all reachable markings, identifies deadlock markings vs. designated terminal markings, tracks per-place token upper bounds ($k$-boundedness), and checks transition quasi-liveness.
- **Safety Invariant & Mutual-Exclusion Prover (`VerifyInvariant`)**: Verifies linear/safety invariants across all reachable markings and produces the shortest firing sequence counterexample if violated.
