# `primitives/matroid` — Zero-Dependency Matroid Theory, Edmonds-Lawler Matroid Intersection ($I_1 \cap I_2$), Rado-Edmonds Greedy Optimizer & Submodular Maximization Engine

`primitives/matroid` provides a 100% zero-dependency combinatorial optimization, matroid intersection, and submodular maximization engine for RawGo:

1. **Edmonds-Lawler Matroid Intersection ($\mathcal{I}_1 \cap \mathcal{I}_2$) Exchange-Graph Solver (`IntersectGraphicAndPartitionMatroids`)**:
   - Computes the maximum-cardinality common independent set $S \in \mathcal{I}_1 \cap \mathcal{I}_2$ of a Graphic Matroid $\mathcal{M}_1$ (cycle-free forests) and a Partition Matroid $\mathcal{M}_2$ (color/provider capacity constraints, e.g., Rainbow Spanning Forest) via shortest augmenting paths in the bipartite exchange digraph $D(S)$ ($S \leftarrow S \triangle V(P)$).
2. **Rado-Edmonds Weighted Matroid Greedy Algorithm (`SolveRadoEdmondsGreedy`)**:
   - Computes the exact maximum-weight independent basis under simultaneous graphic and partition independence oracles.
3. **Nemhauser-Wolsey-Fisher $(1 - 1/e)$ Monotone Submodular Coverage Maximizer (`MaximizeSubmodularCoverage`)**:
   - Selects up to $k$ sets maximizing weighted ground-element coverage with diminishing-returns marginal gain certificates.
