# github.com/ericsonweah/rawgo/primitives/gomory

Zero-dependency Ralph E. Gomory Fractional & Mixed-Integer (`GMI`) Cutting-Plane and Branch-and-Cut exact `ILP`/`MILP` solver using Two-Phase Primal Simplex, Lexicographic/Bland Dual-Simplex Cut Re-Optimization, and LP-to-IP Integrality-Gap Certificate Verification.

## Capabilities

- **Gomory Mixed-Integer (`GMI`) & Pure Fractional Cuts**: Generates strengthened Gomory Mixed-Integer cuts valid across mixed integer + continuous variables as well as classic Gomory (1958) fractional cuts for integral constraint systems, expressing every generated cut back in the original decision variables $d^\top x \ge \delta$ for independent validity auditing.
- **Dual-Simplex Warm-Start Re-Optimization**: Appends violated cuts directly to the optimal simplex tableau ($s_{\text{cut}} - \sum_{j \in N} \pi_j x_j = -1$) and restores primal feasibility via Bland-tie-broken Dual Simplex without restarting from scratch.
- **Branch-and-Cut Completeness**: Combines root and node-level Gomory cutting rounds with best-bound Branch-and-Cut search and verifies `LPBoundTightenedVerified`, `AllCutsValidForOptimumVerified`, `DualSimplexMonotoneBoundVerified`, and `GlobalIntegerOptimumVerified`.
