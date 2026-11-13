# github.com/ericsonweah/rawgo/primitives/dinic

Zero-dependency standalone Go primitive implementing **Yefim Dinitz's Blocking-Flow Level-Graph Maximum Flow (`Dinic` + Capacity Scaling) & König Bipartite Minimum Vertex Cover**:

- **Level-Graph BFS & Current-Arc Pruning Blocking Flow**: Constructs shortest-augmenting-path layered networks (`level[v] = level[u] + 1`) and advances dead-end-pruned `ptr[u]` pointers to saturate blocking flows in $O(E \sqrt{V})$ on unit networks and $O(V^2 E)$ on general capacities, with optional $\Delta$-capacity scaling.
- **König Bipartite Minimum Vertex Cover**: Extracts maximum bipartite matchings and minimum vertex covers $K = (L \setminus Z) \cup (R \cap Z)$ from residual reachability, certifying $|M| = |K|$.
- **Strong Max-Flow Min-Cut Duality Verifier**: Certifies capacity bounds, flow conservation, absence of residual augmenting paths, and $|f^*| = \text{cap}(S, T)$.
