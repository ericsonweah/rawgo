# `github.com/ericsonweah/rawgo/primitives/egraph`

Zero-dependency Term-Rewriting System (`TRS`), E-Graph Congruence Closure (`Equality Saturation`), Categorical String Diagrams, and Equational Proof Witness Synthesis (`v0.2.0`):
- **Tarjan Union-Find & Upward-Merging Congruence Closure**: Hashcons canonicalization and deferred `Rebuild()` worklist preserving congruence invariants across equivalence classes, plus Knuth–Bendix completion (`knuth_bendix.go`).
- **First-Order E-Matching & Equality Saturation (`Saturate`, `SaturateGuarded`)**: Non-destructive bidirectional and guarded rewrite rule application (`?x` metavariables) eliminating compiler phase-ordering problems.
- **Bottom-Up Dynamic Programming Cost Extractor (`ExtractOptimal`)**: Extracts the globally minimal-cost equivalent expression tree from any E-class.
- **Categorical String Diagrams & Proof-Producing Saturation (`v0.2.0`)**: Strict Symmetric Monoidal Category (`SMC`), Compact-Closed (`cup`/`cap` Yank/Snake wire straightening), and Special Commutative Frobenius Algebra (`SCFA` / ZX-style spider fusion) string diagrams (`TypecheckDiagram`, `OptimizeAndProveStringDiagram`) with boundary-type-preserving E-class signatures and step-by-step verified `EquationalProofCertificate` generation.
