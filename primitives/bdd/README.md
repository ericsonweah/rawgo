# `github.com/ericsonweah/rawgo/primitives/bdd` (`v0.2.0`)

Zero-dependency Decision Diagrams & Symbolic Formal Verification: Reduced Ordered BDDs (`ROBDD`), Minato Zero-Suppressed BDDs (`ZDD`), Symbolic `CTL` Model Checking (`RelProd` $\mu/\nu$ fixpoints), Rudell Dynamic Variable Sifting, and `IC3/PDR` Reachability.

## Capabilities (`v0.2.0`)
- **Minato Zero-Suppressed Binary Decision Diagrams (`ZDDManager`)**:
  - Canonical zero-suppressed reduction (`high == EmptyZDD` node elimination) for sparse subset families (`EmptyFamily`, `UnitFamily`, `Change`, `Subset1`, `Subset0`, `Union`, `Intersect`, `Difference`, `Product`).
  - $O(|G|)$ exact `uint64` (`CountSets`) and arbitrary-precision `*big.Int` (`CountSetsBig`) cardinality, plus fault-tree minimal cut-sets (`MinimalSets`) and Berge hypergraph transversals (`MinimalHittingSets`).
- **Symbolic CTL Model Checker (`SymbolicKripkeBDD`, `VerifySymbolicCTL`, `RelProd`)**:
  - Fused relational product (`RelProd`: $\exists \vec{x}'.\, T(\vec{x},\vec{x}') \land Z(\vec{x}')$) computing exact backward $\mu Z$ and $\nu Z$ fixpoints for `CTLAtom`, `CTLNot`, `CTLAnd`, `CTLOr`, `CTLEX`, `CTLAX`, `CTLEF`, `CTLAF`, `CTLEG`, `CTLAG`, `CTLEU`, and `CTLAU` with initial-state counterexample extraction.
- **Rudell Dynamic Variable Sifting (`SiftVariableOrder`)**:
  - In-place local adjacent level-swap sifting compacting exponential bad-order ROBDDs (e.g. `767 -> 26` nodes on separated 8-bit comparators and ripple-carry adders) while preserving exact Boolean semantics.
- **v0.1 Foundations Preserved**:
  - Hash-consed `ROBDD` `Manager` (`Mk`, `ITE`, `Restrict`, `Exists`, `Forall`, `SatCount`, `AnySat`, `CompileFormula`) and symbolic `ProveSafetyIC3PDR`.
