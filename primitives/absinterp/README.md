# `primitives/absinterp` — Zero-Dependency Abstract Interpretation, Numerical Abstract Domains (`Interval` / `DBM` Zone / Miné `Octagon`), Widening/Narrowing Fixpoint & Conservation/Bounds Verifier (`v0.2.0`)

`github.com/ericsonweah/rawgo/primitives/absinterp` provides a 100% zero-dependency abstract interpretation engine for static numerical invariant synthesis, dual-account conservation verification, and array/division safety checking:

- **Interval Abstract Domain ($\text{Interval} = [l, u] \cup \{\bot\}$)**:
  - Exact extended-integer lattice with $-\infty$ and $+\infty$ bounds (`Join`, `Meet`, Cousot-Cousot `Widen` $\nabla$, and `Narrow` $\Delta$).
  - Sound abstract transfer arithmetic (`Add`, `Sub`, `Mul`, `Div`) with automatic division-by-zero detection (`Contains(0)`).
- **Relational Difference-Bound Matrix (`DBM` / Zone Domain)**:
  - Tracks relational invariants $v_i - v_j \le c_{ij}$ across program variables + special zero variable $v_0 = 0$.
  - $O(V^3)$ Floyd-Warshall canonical shortest-path closure (`CloseFloydWarshall`), consistency check (negative-cycle detection), interval projection (`ExtractInterval`), relational join (`JoinDBM`), and widening (`WidenDBM`).
- **Imperative Loop Fixpoint & Array Bounds Verifier (`AnalyzeLoopFixpoint`)**:
  - Computes post-fixpoint loop invariants via Kleene iteration with widening ($\nabla$) followed by narrowing ($\Delta$) refinement, proving array index accesses $0 \le \text{idx} < \text{length}$ are out-of-bounds-free.
- **Miné's Relational Octagon Abstract Domain ($\pm x_i \pm x_j \le c$, `v0.2.0`)**:
  - **$2n \times 2n$ Signed-Variable Difference-Bound Matrix (`OctagonState`)**: Encodes unary ($x_i \in [l, u] \iff 2x_i \le 2u \land -2x_i \le -2l$) and full octagonal ($\pm x_i \pm x_j \le c$) integer constraints over $v_{2i} = +x_i, v_{2i+1} = -x_i$ (`OctagonBar`) with overflow-safe `int64` arithmetic and `PosInf` sentinel handling.
  - **Coherent Strong & Integer Tight Closure (`StrongClosure`)**: Enforces bar-symmetry ($m_{ij} = m_{\bar{j}\bar{i}}$), runs coherent $2n \times 2n$ shortest-path Floyd–Warshall, detects negative cycles (`IsBottom()`), tightens $\mathbb{Z}$-octagon unary parity ($m_{i\bar{i}} = 2 \lfloor m_{i\bar{i}} / 2 \rfloor$), and applies Miné's unary-to-binary strengthening $m_{ij} = \min\bigl(m_{ij}, \lfloor (m_{i\bar{i}} + m_{\bar{j}j}) / 2 \rfloor\bigr)$.
  - **Abstract Transformers & Termination-Safe Fixpoint Engine (`AnalyzeOctagonLoop`, `VerifyConservationLoopOctagon`)**: Supports invertible (`AssignAddConst`, `AssignNegate`) and non-invertible (`AssignConst`, `AssignVarOffset`) octagonal assignments, relational guards, `Join` $\sqcup$, `Meet` $\sqcap$, Miné's widening $\nabla$ (applied strictly prior to strong closure per Miné's Theorem 5 to guarantee termination), and narrowing $\Delta$ — certifying relational balance conservation ($a + b == S_0 \land 0 \le a, b \le S_0$) across dual-account transfer loops where non-relational Interval analysis loses coupling.
