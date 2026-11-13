# `github.com/ericsonweah/rawgo/primitives/pdr`

Zero-dependency **Aaron R. Bradley `IC3` / Een-Mishchenko-Brayton Property-Directed Reachability (`PDR`)** SAT-Based Symbolic Transition-System Safety Model Checker.

## Highlights

- **Tseitin Circuit Compiler & Incremental Assumption SAT Kernel**: Compiles synchronous Boolean state machines $S = \langle X, U, I(X), T(X,U,X'), P(X) \rangle$ into equisatisfiable CNF.
- **MIC Inductive Clause Generalization & Monotone Frame Propagation**: Synthesizes strengthened inductive invariants $Inv(X)$ for non-1-inductive hardware/protocol safety properties with independent `InitiationVerified`, `ConsecutionVerified`, and `SafetyEntailmentVerified` proofs, or verified multi-cycle counterexample traces.
