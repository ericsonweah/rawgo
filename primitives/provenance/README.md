# `primitives/provenance` — Zero-Dependency Datalog Stratified Negation, Semi-Naive Fixpoint Evaluation & Provenance Semiring (`Why`/`How`-Provenance Polynomials) Engine

`primitives/provenance` provides a 100% zero-dependency deductive database and provenance semiring engine for RawGo:

1. **Stratified Negation & Dependency Graph Analyzer (`StratifyRules`)**:
   - Partitions Datalog rules with negation (`not p(...)`) into ordered strata $S_0, S_1, \dots, S_k$ such that positive dependencies satisfy $\text{stratum}(H) \ge \text{stratum}(B)$ and negative dependencies satisfy $\text{stratum}(H) > \text{stratum}(B)$, rejecting programs with negative cycles (`ErrUnstratifiableNegation`).
2. **Semi-Naive Bottom-Up Fixpoint Evaluation over $\mathbb{N}[X]$ (`EvaluateStratifiedWithProvenance`)**:
   - Evaluates each stratum to fixpoint using delta-relation joins while annotating every EDB base fact with a provenance indeterminate $x_i \in X$ and propagating both:
     - **$\mathbb{N}[X]$ `How`-Provenance Polynomials**: Joint derivation multiplies polynomials ($\otimes$); alternative derivations add polynomials ($\oplus$).
     - **`Why`-Provenance Witness Sets ($\mathrm{PosBool}(X)$)**: Minimal sets of base EDB tokens sufficient to derive each IDB fact.
3. **Counterfactual Lineage Deletion & What-If Impact Analysis (`EvaluateCounterfactualDeletion`)**:
   - Evaluates provenance polynomials under token revocation ($x_i \leftarrow 0$ for $x_i \in X_{\text{deleted}}$) to determine surviving vs. invalidated derived facts and updated provenance polynomials without re-running joins.
