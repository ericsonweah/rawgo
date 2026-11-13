# `primitives/solver` — Zero-Dependency Linear/Integer Programming (Simplex + Branch-and-Bound), AC-3 Constraint Solver & SLA Bin-Packing Scheduler

`github.com/ericsonweah/rawgo/primitives/solver` provides a pure-Go mathematical optimization and constraint satisfaction engine with zero third-party dependencies:

- **Simplex Linear Programming (`SolveLP`) & Branch-and-Bound Mixed-Integer Linear Programming (`SolveMILP`)**: Solves continuous and integer-constrained optimization problems (`Maximize` / `Minimize` subject to `<=`, `>=`, `==` linear constraints).
- **Arc-Consistency (`AC-3`) + MRV Backtracking Constraint Satisfaction Solver (`CSPSolver`)**: Solves discrete finite-domain constraint problems with unary/binary constraints and `AllDifferent` global constraints using AC-3 domain pruning and Minimum Remaining Values (`MRV`) heuristics.
- **Multi-Dimensional SLA-Aware Bin-Packing & Pod Placement Optimizer (`SolvePlacement`)**: Assigns workloads (`WorkloadSpec` with CPU, Memory, GPU, required labels, and anti-affinity groups) onto cluster nodes (`NodeCapacity`) while minimizing resource fragmentation and respecting hard capacity and anti-affinity constraints.
