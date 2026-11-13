# `github.com/ericsonweah/rawgo/primitives/egraph`

Zero-dependency Term-Rewriting System (`TRS`), E-Graph Congruence Closure (`Equality Saturation`), and Cost-Optimal AST Extractor:
- **Tarjan Union-Find & Upward-Merging Congruence Closure**: Hashcons canonicalization and deferred `Rebuild()` worklist preserving congruence invariants across equivalence classes.
- **First-Order E-Matching & Equality Saturation (`Saturate`)**: Non-destructive bidirectional and algebraic rewrite rule application (`?x` metavariables) eliminating compiler phase-ordering problems.
- **Bottom-Up Dynamic Programming Cost Extractor (`ExtractOptimal`)**: Extracts the globally minimal-cost equivalent expression tree from any E-class.
