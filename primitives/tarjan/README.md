# github.com/ericsonweah/rawgo/primitives/tarjan

Zero-dependency standalone Go primitive implementing **Robert Tarjan's Linear-Time $O(V + E)$ Graph Connectivity & Decomposition Suite**:

- **Directed Strongly Connected Components (`SCC`) & Condensation DAG**: Stack-safe `dfn`/`lowlink` decomposition producing topological reverse-postorder SCCs, condensation DAG edges, and cross-verification against Cheriyan-Mehlhorn-Gabow's path-based two-stack algorithm.
- **Linear-Time `2-SAT` Implication Solver**: Skew-symmetric $2N$-vertex implication graph construction, unsatisfiability contradiction witness detection ($x_i \leftrightarrow \neg x_i$), topological truth assignment, and clause-by-clause satisfaction verification.
- **Undirected Biconnected Components (`BCC`), Articulation Cut-Vertices, Bridges & Block-Cut Tree**: Multi-edge-aware Tarjan-Hopcroft DFS identifying cut-vertices, bridge edges, edge-partitioned 2-connected blocks, and bipartite block-cut forest edges, cross-verified by independent vertex/edge deletion component counting.
