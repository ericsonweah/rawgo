# `primitives/smt` — `DPLL(T)` Satisfiability Modulo Theories (`QF_EUF` + `QF_IDL`)

Zero-dependency standalone Go primitive implementing lazy **`DPLL(T)`** SMT solving:
- **`QF_EUF`** hash-consed congruence closure with proof-forest equality explanation lemmas.
- **`QF_IDL`** Bellman-Ford integer difference logic ($x - y \le c$) with minimal negative-cycle conflict lemmas.
- Independent model and `T`-lemma validity verifiers plus canonical Nelson-Oppen $f^3(a)=a \land f^5(a)=a \land f(a)\neq a$ and disjunctive Job-Shop scheduling benchmarks.
