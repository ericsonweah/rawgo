# `github.com/ericsonweah/rawgo/primitives/chordal`

Zero-dependency Chordal Graph Recognition (`LexBFS` Rose-Tarjan-Lueker Linear-Time Perfect Elimination Ordering), Chordality Verifier, Blair-Peyton Maximal Clique Tree (`Running-Intersection`), and Exact Linear-Time Minimum Vertex Coloring ($\chi(G) = \omega(G)$) & Maximum Clique Solver.

## Highlights

- **Lexicographic Breadth-First Search (`LexBFS`) & Perfect Elimination Ordering (`PEO`)**: `LexBFSOrdering` computes the Rose-Tarjan-Lueker lexicographic breadth-first ordering in $O(V + E)$ and reverses it into a candidate Perfect Elimination Ordering $\sigma = (v_1, \dots, v_n)$.
- **Chordal Graph Verification & Maximal Clique Tree**: `AnalyzeChordalGraph` verifies whether every vertex's later neighbors $N^+(v_i)$ form a clique (proving $G$ is chordal with zero chordless cycles $C_{\ge 4}$), extracts all maximal cliques, and links them into a Running-Intersection Clique Tree.
- **Exact Perfection Duality ($\chi(G) = \omega(G)$)**: Computes the exact minimum vertex coloring and maximum clique in linear time on chordal graphs via reverse-PEO greedy coloring.
