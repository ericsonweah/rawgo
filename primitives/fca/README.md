# `primitives/fca` — Zero-Dependency Formal Concept Analysis (`FCA`), Ganter's Next-Closure Concept Lattice & Implication Basis Engine

`primitives/fca` provides a 100% zero-dependency Formal Concept Analysis and Galois lattice discovery engine for RawGo:

1. **Galois Connection & Closure Operators (`FormalContext.PrimeObjects`, `PrimeAttributes`, `ClosureAttributes`)**:
   - Evaluates the polar derivation operators $A' = \{m \in M \mid \forall g \in A, gIm\}$ and $B' = \{g \in G \mid \forall m \in B, gIm\}$ and closure $B'' = (B')'$ over a formal context $\mathbb{K} = (G, M, I)$.
2. **Ganter's Lectic Next-Closure Algorithm (`ComputeConceptLattice`)**:
   - Enumerates all formal concepts $(A, B) \in \mathfrak{B}(G, M, I)$ in canonical lectic order without hash-table collisions and constructs the Hasse diagram covering relation ($\prec$).
3. **Canonical Attribute Implication & Role Mining Engine (`ExtractImplications`, `CloseUnderImplications`)**:
   - Extracts sound, non-redundant attribute implications $P \to Q$ ($Q = P'' \setminus P$) with object support and computes LinClosure/Armstrong closure under implication bases.
