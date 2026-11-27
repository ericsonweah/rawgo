# github.com/ericsonweah/rawgo/primitives/johnson

Zero-third-party-dependency standalone **Donald B. Johnson (1977) Sparse All-Pairs Shortest Paths (`APSP`) on Negatively-Weighted Digraphs ($O(V E + V^2 \log V)$)**, **Bellman-Ford Potential Reweighting**, **Negative-Cycle Witness Extraction**, **Richard Karp (1978) $O(V E)$ Minimum Mean-Weight Cycle $\mu^*(G)$**, and **Floyd-Warshall / Reduced-Cost Dual Verifier** primitive.

## Highlights

- **Johnson Potential Reweighting + $V \times$ Binary-Heap Dijkstra**: Computes feasible Bellman-Ford vertex potentials $h(v)$ such that $\hat{w}(u, v) = w(u, v) + h(u) - h(v) \ge 0$, runs $V$ binary-heap Dijkstra passes, and recovers exact shortest-path distances $d(u, v) = \hat{d}(u, v) - h(u) + h(v)$ and shortest paths.
- **Karp Minimum Mean Cycle (`ComputeKarpMinMeanCycle`)**: Decomposes into strongly connected components and evaluates $\mu^*(G) = \min_{C} \frac{w(C)}{|C|}$, providing an independent algebraic certificate that $\mu^*(G) < 0 \iff G$ contains a negative-weight directed cycle.
- **Verification**: Audits non-negative reduced costs, shortest-path Bellman optimality equations, exact negative-cycle witnesses, and cross-checks against Floyd-Warshall.
