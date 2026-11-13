# `primitives/absinterp` — Zero-Dependency Abstract Interpretation, Numerical Abstract Domains (`Interval` / `DBM` Zone), Widening/Narrowing Fixpoint & Bounds-Safety Verifier

`github.com/ericsonweah/rawgo/primitives/absinterp` provides a 100% zero-dependency abstract interpretation engine for static numerical invariant synthesis and array/division safety verification:

- **Interval Abstract Domain ($\text{Interval} = [l, u] \cup \{\bot\}$)**:
  - Exact extended-integer lattice with $-\infty$ and $+\infty$ bounds (`Join`, `Meet`, Cousot-Cousot `Widen` $\nabla$, and `Narrow` $\Delta$).
  - Sound abstract transfer arithmetic (`Add`, `Sub`, `Mul`, `Div`) with automatic division-by-zero detection (`Contains(0)`).
- **Relational Difference-Bound Matrix (`DBM` / Zone Domain)**:
  - Tracks relational invariants $v_i - v_j \le c_{ij}$ across program variables + special zero variable $v_0 = 0$.
  - $O(V^3)$ Floyd-Warshall canonical shortest-path closure (`CloseFloydWarshall`), consistency check (negative-cycle detection), interval projection (`ExtractInterval`), relational join (`JoinDBM`), and widening (`WidenDBM`).
- **Imperative Loop Fixpoint & Array Bounds Verifier (`AnalyzeLoopFixpoint`, `VerifyArrayBounds`)**:
  - Computes post-fixpoint loop invariants via Kleene iteration with widening ($\nabla$) followed by narrowing ($\Delta$) refinement, proving array index accesses $0 \le \text{idx} < \text{length}$ are out-of-bounds-free.
