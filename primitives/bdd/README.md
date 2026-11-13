# github.com/ericsonweah/rawgo/primitives/bdd

Zero-dependency Reduced Ordered Binary Decision Diagrams (`ROBDD`), symbolic Boolean equivalence prover, quantifier elimination (`Exists`/`Forall`), and $O(|G|)$ exact `#SAT` model counter.

## Capabilities
- Unique hash-consed ROBDD node table (`Manager`, `Mk`, `ITE`, `And`, `Or`, `Xor`, `Not`, `Implies`, `Equiv`)
- $O(1)$ canonical Boolean equivalence (`AreEquivalent`), tautology, and satisfiability checks
- Shannon cofactoring (`Restrict`), existential & universal quantification (`Exists`, `Forall`), and $O(|G|)$ exact `#SAT` model counting (`SatCount`, `AnySat`)
- Recursive-descent Boolean formula compiler (`CompileFormula`)
