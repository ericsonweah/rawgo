# `primitives/mtl` — Zero-Dependency Interval Temporal Logic, Allen's 13 Interval Algebra Relations (`Path-Consistency` $O(N^3)$ Constraint Network Solver), Metric Temporal Logic (`MTL`) Quantitative Robustness & Fleet SLA Monitor (`v0.2.0`)

`primitives/mtl` provides a self-contained, zero-dependency implementation of:

1. **Allen's 13 Interval Algebra Relations & $O(N^3)$ Path-Consistency Solver (`AllenNetwork`)**:
   - Exact classification (`InferAllenRelation`), converse (`AllenConverse`), composition (`AllenCompose`), and fixed-point path-consistency propagation $R_{ij} \leftarrow R_{ij} \cap (R_{ik} \circ R_{kj})$.
2. **Metric Temporal Logic (`MTL`) Quantitative Robustness Semantics (`EvaluateMTLRobustness`)**:
   - Evaluates continuous real-valued robustness degree $\rho(\varphi, w, t)$ for atomic thresholds (`geq`, `leq`), Boolean connectives (`not`, `and`, `or`), bounded Always ($\Box_{[a,b]} \varphi$), bounded Eventually ($\Diamond_{[a,b]} \varphi$), and bounded Until ($\varphi_1 \mathcal{U}_{[a,b]} \varphi_2$).
3. **Fleet SLA Robustness Quantile & Breach Diagnostics (`EvaluateSLARobustnessBatch`, `BuildLinearSagaSLASpec`)**:
   - Aggregates quantitative temporal margins ($\rho_{\min}, p_{05}, p_{50}, p_{95}$, breach rates, and earliest violation timestamps) across distributed saga/workflow traces.
