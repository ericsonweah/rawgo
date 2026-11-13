# `github.com/ericsonweah/rawgo/primitives/hopcroftkarp`

Zero-third-party-dependency **John E. Hopcroft & Richard M. Karp (1973)** $O(E \sqrt{V})$ shortest-augmenting-path maximum bipartite matching, **König** minimum vertex cover & maximum independent set, **Gallai** minimum edge cover, **Hall's Marriage Theorem** maximum-deficiency subset witness, and **Dulmage-Mendelsohn (Pothen-Fan)** canonical coarse & fine block-triangular structural decomposition.

## Public API

- `Solve(req MatchingRequest) (MatchingResult, error)`
- `BuildSparseDAEBlockTriangularBenchmark() MatchingRequest`
- `BuildOverconstrainedHallDeficiencyBenchmark() MatchingRequest`

## Verified Invariants

- Strictly increasing multi-source BFS augmenting phase lengths ($l_1 < l_2 < \dots < l_k$).
- König strong duality ($|C^*| = |M^*|$ with full edge coverage) and maximum independent set complement ($|I^*| = |L| + |R| - |M^*|$).
- Tight Hall violated subset witness $S^* \subseteq L$ achieving $|S^*| - |N(S^*)| = |L| - |M^*|$ whenever $|M^*| < |L|$.
- Dulmage-Mendelsohn coarse (`underdetermined`, `welldetermined`, `overdetermined`) and fine square SCC blocks satisfying exact block-upper-triangular zero structure.
