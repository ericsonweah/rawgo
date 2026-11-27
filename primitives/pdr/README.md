# `github.com/ericsonweah/rawgo/primitives/pdr`

Zero-dependency **Aaron R. Bradley `IC3` / Property-Directed Reachability (`PDR`), TLA+-Style Guarded-Action Distributed Protocol Verifier & Temporal $k$-Induction Engine (`v0.2.0`)**.

## Highlights

- **Tseitin Circuit Compiler & Incremental Assumption SAT Kernel (`Prove`)**: Compiles synchronous Boolean state machines $S = \langle X, U, I(X), T(X,U,X'), P(X) \rangle$ into equisatisfiable CNF and synthesizes strengthened inductive invariants $Inv(X)$ or verified multi-cycle counterexample traces.
- **TLA+-Style Guarded-Action Distributed Protocol Compiler & Minimal Inductive Core (`ProveProtocolPDR`, `MinimizeInductiveInvariant` — `v0.2.0`)**: Compiles non-deterministic guarded protocol actions (`UNCHANGED` frame preservation + stuttering semantics), synthesizes distributed consensus invariants (e.g. $n=4, f=1, q=3$ BFT quorum-lock safety vs $f=2$ split-brain falsification), and shrinks invariants to an **irreducible minimal inductive core**.
- **Sheeran–Singh–Stålmarck Temporal $k$-Induction (`ProveKInduction` — `v0.2.0`)**: Sound and complete finite-state $k$-induction with pairwise simple-path loop-freedom constraints $\bigwedge_{s < r} (X_s \neq X_r)$.
