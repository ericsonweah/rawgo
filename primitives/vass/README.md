# `primitives/vass` — Zero-Dependency Petri-Net / Vector Addition System (`VASS`) Karp-Miller Coverability Tree, Farkas Place/Transition Invariant Solver & Deadlock-Freedom Verifier

`primitives/vass` provides a self-contained, zero-dependency implementation of:

1. **Karp-Miller $\omega$-Coverability Tree (`BuildKarpMillerTree`)**:
   - Constructs the finite coverability tree over $(\mathbb{N} \cup \{\omega\})^{|P|}$ (guaranteed to terminate by Dickson's Lemma), accelerating strictly dominating ancestor markings ($M_{\text{anc}} < M_{\text{new}} \implies M_{\text{new}}[p] = \omega$) to decide place boundedness and deadlock freedom.
2. **Farkas Place-Invariant ($P$-Semiflow) Solver (`ComputePlaceInvariants`)**:
   - Computes minimal semipositive place invariants $y \ge 0, y \ne 0$ satisfying $y^T C = 0$ (where $C[p][t] = \text{Post}[t][p] - \text{Pre}[t][p]$), proving token-conservation laws $y^T M = y^T M_0$ across all reachable states.
