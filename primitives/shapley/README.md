# `primitives/shapley` — Zero-Dependency Cooperative Game Theory, Exact Shapley Value Attribution, Banzhaf / Shapley-Shubik Power Index & Core Stability Engine

`primitives/shapley` provides a 100% zero-dependency cooperative game theory, fair attribution, and coalitional stability engine for RawGo:

1. **Exact Shapley Value Attribution & Convexity / Core Analyzer (`ComputeShapleyValues`, `VerifyCoreAllocation`)**:
   - Evaluates the exact Shapley value $\phi_i(v) = \sum_{S \subseteq N \setminus \{i\}} \frac{|S|!(n-|S|-1)!}{n!}[v(S \cup \{i\}) - v(S)]$, verifies the Efficiency axiom, tests submodularity/supermodularity (`IsConvex`), and checks whether any allocation $\mathbf{x}$ lies in the **Core** ($\sum_{i \in S} x_i \ge v(S)$ for all $S \subseteq N$) by computing the maximum coalitional excess.
2. **Banzhaf & Shapley-Shubik Weighted Voting Power Engine (`ComputeWeightedVotingPower`)**:
   - Computes swing counts, raw Banzhaf indices, normalized Banzhaf power indices, and Shapley-Shubik power indices for weighted quorum / governance voting games.
