# `github.com/ericsonweah/rawgo/primitives/vf2`

Zero-dependency **Cordella-Foggia-Sansone-Vento `VF2` Exact Graph Isomorphism, Induced Subgraph Isomorphism, & Subgraph Monomorphism** paired with **1-Dimensional Weisfeiler-Leman (`1-WL`) Color Refinement** and **Automorphism Group Orbit Enumeration (`|Aut(G)|`)**.

## Highlights

- **`Refine1WL`**: Canonical 1-WL vertex/edge-labeled color refinement with deterministic partition digests and orbit classes.
- **`Match`**: Full `VF2` terminal-set lookahead rules (`R_pred`, `R_succ`, `R_in`, `R_out`, `R_new`) across `"isomorphism"`, `"induced_subgraph"`, and `"monomorphism"`, separating `1-WL`-indistinguishable regular graphs such as Petersen `GP(5,2)` vs Pentagonal Prism `C_5 x K_2` and enumerating `|Aut(GP(5,2))| = 120`.
