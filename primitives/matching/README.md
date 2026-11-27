# `github.com/ericsonweah/rawgo/primitives/matching`

Zero-dependency general-graph maximum-cardinality matching (`Edmonds' Blossom` odd-cycle shrinking algorithm), Hopcroft-Karp $O(E\sqrt{V})$ bipartite matching, Kőnig's Theorem minimum vertex cover, and Tutte-Berge / Gallai-Edmonds exposed-vertex analysis.

## Highlights

- **Edmonds' Blossom Shrinking Algorithm ($O(V^3)$)**: `SolveEdmondsBlossomMatching` finds maximum-cardinality matchings on arbitrary general graphs containing odd cycles (blossoms) via alternating BFS trees, Lowest Common Ancestor (`LCA`) blossom base detection, odd-cycle contraction, and augmenting-path flipping.
- **Hopcroft-Karp $O(E\sqrt{V})$ Bipartite Matching & Kőnig Minimum Vertex Cover**: `SolveHopcroftKarpBipartite` finds maximum bipartite matchings via shortest-augmenting-path level graphs and extracts the exact Kőnig minimum vertex cover of cardinality $|M^*| = |C^*|$.
