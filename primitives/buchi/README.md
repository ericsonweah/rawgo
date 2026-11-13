# `github.com/ericsonweah/rawgo/primitives/buchi`

Standalone zero-dependency Go primitive implementing **Linear Temporal Logic (`LTL`) to Generalized & Nondeterministic Büchi Automata (`GPVW` Tableau + Track Degeneralization)** and **Courcoubetis-Vardi-Wolper-Yannakakis Nested-DFS (`NDFS`) $\omega$-Regular Model Checking**.

## Highlights

- **Full LTL Syntax & NNF Transformation**: Recursive-descent parser and Negation Normal Form compiler supporting `!`, `&`, `|`, `->`, `X` (Next), `F` (Eventually), `G` (Globally), `U` (Until), and `R` (Release).
- **Gerth-Peled-Vardi-Wolper Tableau & Degeneralization**: Synthesizes Generalized Büchi Automata (`GBA`) over obligation sets and compiles multi-acceptance obligation tracks into standard Nondeterministic Büchi Automata (`NBA`).
- **Nested-DFS & Exact $\omega$-Lasso Verification**: Extracts minimal counterexample lassos $u \cdot v^\omega$ and independently verifies violation via exact finite-horizon periodic fixed-point semantics.
