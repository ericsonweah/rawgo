# `primitives/datalog` — Zero-Dependency Datalog Deductive Database, Semi-Naive Stratified Fixpoint Evaluator & Recursive Rule Engine

`primitives/datalog` provides a 100% pure-Go, zero-dependency declarative Horn-clause Datalog deductive database featuring an EDB/IDB parser, range-restriction safety validation, predicate dependency stratification for negation-as-failure (`not`), semi-naive $\Delta$-relation bottom-up fixpoint evaluation, and derivation provenance trees.

## Highlights

- **Declarative Datalog Syntax (`ParseProgram`)**: Parses ground EDB facts (`edge("a", "b").`), recursive Horn rules (`reach(X, Z) :- edge(X, Y), reach(Y, Z).`), stratified negation (`not blocked(Y)`), and queries (`?- reach("a", Target).`).
- **Stratified Negation & Safety (`ComputeStrata`)**: Rejects unstratifiable negative cycles (`ErrUnstratifiableNegation`) and unsafe unbound variables (`ErrUnsafeRule`).
- **Semi-Naive Fixpoint Engine (`Evaluate`, `Query`)**: Evaluates each stratum to fixpoint using $\Delta$-relations from the prior iteration to avoid redundant joins on transitive closures.
