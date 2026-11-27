# `github.com/ericsonweah/rawgo/primitives/suurballe`

Zero-dependency standalone Go primitive implementing **J. W. Suurballe (1974) & Suurballe-Tarjan (1984) Minimum-Total-Cost Disjoint Shortest Path Pairs** ($O(E + V \log V)$ reduced-cost residual reweighting and interlacing path uncrossing for 1+1 diverse network protection routing) with Menger cut-separation and exhaustive/LP optimality cross-verification.

## Capabilities

- **Edge-Disjoint & Internally Vertex-Disjoint Path Pairs (`SolveDisjointPair`)**: Supports both `"edge_disjoint"` and `"vertex_disjoint"` (via exact internal vertex splitting $v_{\text{in}} \to v_{\text{out}}$) on general multi-graphs with parallel links and non-negative or conservative negative arc costs.
- **Reduced-Cost Residual Reweighting & Path Uncrossing**: Computes shortest-path potentials $d(v)$, constructs non-negative reduced costs $\tilde{c}(u, v) = c(u, v) + d(u) - d(v) \ge 0$, reverses tree path $P_1$ at zero reduced cost, runs binary-heap Dijkstra for $Q$, and uncrosses $P_1 \oplus Q$ into two simple $s \to t$ paths.
- **Menger Cut-Separation & Optimality Certificates**: Certifies `ReducedCostsNonNegativeVerified`, `DisjointnessVerified`, `GreedyTrapUncrossingVerified`, `MengerCutWitnessVerified` (when $< 2$ disjoint paths exist), and `ExhaustiveOptimalityVerified`.
