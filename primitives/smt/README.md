# `primitives/smt` (`v0.3.0`) — `DPLL(T)`, Nelson–Oppen `QF_UFLRA` & McCarthy Extensional Arrays (`QF_AUFLRA`)

Zero-dependency standalone Go primitive implementing lazy **`DPLL(T)`** SMT solving, exact rational/integer linear arithmetic, bidirectional **Nelson–Oppen Convex Theory Combination (`QF_UFLRA`)**, and **McCarthy's Extensional Theory of Arrays (`QF_AX` / `QF_AUFLRA`)** over exact `math/big.Rat` / `math/big.Int`:

- **`QF_EUF`**: Hash-consed congruence closure with proof-forest equality explanation lemmas.
- **`QF_IDL`**: Bellman-Ford integer difference logic ($x - y \le c$) with minimal negative-cycle conflict lemmas.
- **`QF_LRA` (`SolveLRA` & `LRAAtoms`)**: Dutertre–de Moura Simplex over exact infinitesimal rationals $\mathbb{Q}_\delta = \{c + k\delta \mid c, k \in \mathbb{Q}\}$ with Bland's anti-cycling rule, exact $\delta_0 \in \mathbb{Q}_{>0}$ model instantiation for strict/non-strict inequalities (`<`, `<=`, `==`, `>=`, `>`), and self-verifying **Farkas / Motzkin Dual Infeasibility Certificates** (`VerifyFarkasCertificate`).
- **`QF_LIA` (`SolveLIA` & `IntVars`)**: Chvátal–Gomory GCD divisibility tightening, Gomory fractional Simplex tableau cutting planes, and breadth-first most-fractional Branch-and-Bound over $\mathbb{Z}$.
- **`QF_UFLRA` (`SolveUFLRA`, `VerifyUFLRAModel`, `VerifyUFLRAUnsatCertificate`)**:
  - **Oppen Variable Purification**: Flattens arbitrarily nested mixed arithmetic and uninterpreted function subterms into conservative linear and function proxy definitions (`PurificationDef`).
  - **Bidirectional Nelson–Oppen (`EUF ⇄ LRA`)**: Performs model-pool-filtered implied interface equality detection in exact `QF_LRA` (certifying $u = v$ via dual Farkas refutations of $u - v > 0$ and $v - u > 0$) and propagates congruence equalities back from `EUF` to `LRA` until fixed point.
  - **Certificates & Convex Separation**: Returns either a convexly separated collision-free `(RatModel, FuncInterpretation)` verified by `VerifyUFLRAModel`, or a machine-checked `UFLRAUnsatCertificate` verified step-by-step by `VerifyUFLRAUnsatCertificate`.
- **`QF_AX` / `QF_AUFLRA` (`Select`, `Store`, `SolveArrayUFLRA`, `VerifyArrayUFLRAModel`, `VerifyArrayUFLRAUnsatCertificate`)**:
  - Lazily instantiates McCarthy's Read-Over-Write axioms ($i = j \implies \text{select}(\text{store}(a,i,v),j) = v$ and $i \ne j \implies \text{select}(\text{store}(a,i,v),j) = \text{select}(a,j)$) and Array Extensionality ($a \ne b \implies \text{select}(a, \text{diff}(a,b)) \ne \text{select}(b, \text{diff}(a,b))$) integrated with `SolveUFLRA` to verify smart-contract and ledger map-update conservation and frame invariants.
