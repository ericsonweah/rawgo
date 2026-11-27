# `github.com/ericsonweah/rawgo/primitives/treewidth`

Zero-dependency Robertson-Seymour Tree Decomposition, Minimum-Fill-In / Minimum-Degree chordal triangulation elimination ordering, Running-Intersection Property verifier, and exact Fixed-Parameter Tractable ($O(2^{\text{tw}} \cdot n)$) Maximum Weight Independent Set (`MWIS`) dynamic programming solver.

## Highlights

- **Minimum-Fill-In Chordal Triangulation & Tree Decomposition**: `BuildTreeDecomposition` eliminates vertices in minimum-fill-in order, adds chordal fill edges, constructs tree-decomposition bags $X_t \subseteq V$, connects bags into a tree $T$, and verifies vertex coverage, edge coverage, and the Running Intersection Property.
- **Exact $O(2^{\text{tw}} \cdot n)$ Fixed-Parameter Tractable MWIS**: `SolveExactMWISOnTreeDecomposition` solves Maximum Weight Independent Set via bottom-up subset-state dynamic programming over the tree decomposition bags.
