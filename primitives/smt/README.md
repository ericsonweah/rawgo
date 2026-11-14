# `primitives/smt` (`v0.2.0`) — `DPLL(T)` Satisfiability Modulo Theories (`QF_EUF` + `QF_IDL` + `QF_LRA` + `QF_LIA`)

Zero-dependency standalone Go primitive implementing lazy **`DPLL(T)`** SMT solving and standalone linear arithmetic decision procedures over exact `math/big.Rat` / `math/big.Int`:
- **`QF_EUF`**: Hash-consed congruence closure with proof-forest equality explanation lemmas.
- **`QF_IDL`**: Bellman-Ford integer difference logic ($x - y \le c$) with minimal negative-cycle conflict lemmas.
- **`QF_LRA` (`SolveLRA` & `LRAAtoms`)**: Dutertre–de Moura Simplex over exact infinitesimal rationals $\mathbb{Q}_\delta = \{c + k\delta \mid c, k \in \mathbb{Q}\}$ with Bland's anti-cycling rule, exact $\delta_0 \in \mathbb{Q}_{>0}$ model instantiation for strict/non-strict inequalities (`<`, `<=`, `==`, `>=`, `>`), and self-verifying **Farkas / Motzkin Dual Infeasibility Certificates** (`VerifyFarkasCertificate`).
- **`QF_LIA` (`SolveLIA` & `IntVars`)**: Chvátal–Gomory GCD divisibility tightening, Gomory fractional Simplex tableau cutting planes, and breadth-first most-fractional Branch-and-Bound over $\mathbb{Z}$.
- Independent model, `T`-lemma validity, and Farkas dual certificate verifiers.
