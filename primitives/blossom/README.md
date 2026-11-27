# github.com/ericsonweah/rawgo/primitives/blossom

Zero-dependency standalone Go primitive implementing Jack Edmonds' Blossom Shrinking algorithm for **Maximum-Cardinality** and **Maximum-Weight General-Graph Matching** over arbitrary undirected graphs with odd cycles.

## Capabilities
- **Primal-Dual Weighted Blossom Shrinking & Expansion (`SolveMatching`)**: Exact laminar nested odd-blossom contraction, rotation, and expansion with vertex potentials $y_v$ and odd-blossom dual variables $z_B \ge 0$, supporting both maximum-weight (`MaxCardinality: false`) and maximum-weight maximum-cardinality (`MaxCardinality: true`) modes.
- **Gallai-Edmonds Decomposition & Tutte-Berge Verifier**: Computes $(D(G), A(G), C(G))$ and certifies maximum cardinality via $|M^*| = \frac{1}{2}(|V| - (o(G \setminus A(G)) - |A(G)|))$.
- **Strong LP Duality Certificate**: Verifies $y_u + y_v + \sum_{B \ni u,v} z_B \ge w_e$ on every edge and exact primal-dual objective equality $\sum_{e \in M} w_e = \sum_{v \in V} y_v + \sum_{B \in \mathcal{O}} \frac{|B|-1}{2} z_B$.
