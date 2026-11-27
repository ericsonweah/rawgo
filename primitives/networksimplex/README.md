# github.com/ericsonweah/rawgo/primitives/networksimplex

Zero-dependency standalone Go primitive implementing **William Cunningham, Barr–Glover–Klingman & Ahuja–Magnanti–Orlin's Strongly-Feasible Spanning-Tree Primal Network Simplex Algorithm** (`v0.2.0`) for minimum-cost network flow, transportation, transshipment, and circulation problems on directed multigraphs.

## Capabilities

- **Cunningham Strongly-Feasible Spanning-Tree Primal Network Simplex (`SolveNetworkSimplex`, `NetworkSimplexProblem`, `NetworkSimplexResult`)**:
  - Supports directed multigraphs (parallel arcs, self-loops, non-zero lower bounds `LowerBound`, finite or uncapacitated `InfiniteCapacity` upper bounds, and signed/negative `UnitCost`) with node `Supply` ($\sum b_v = 0$, reporting `ErrUnbalancedSupply`, `ErrInfeasibleNetwork`, and `ErrNegativeCostCycle` cleanly).
  - Maintains incremental rooted spanning-tree arrays (`parent`, `predArc`, `depth`, circular preorder `thread`, `revThread`, `lastSucc`, and `subtreeSize`), updating node potentials $\pi_i$ along **only the smaller subtree** on each pivot.
  - Configurable **Block-Search Pivot Pricing** (`BlockSize`) combined with Cunningham's strongly-feasible leaving-arc rule to eliminate degenerate cycling and accelerate large transportation and assignment instances.
- **Zero-Tolerance Primal-Dual Optimality Verifier (`VerifyComplementarySlackness`)**:
  - Certifies in overflow-free `math/big.Int` integer arithmetic primal bound feasibility ($l_e \le f_e \le u_e$), flow conservation ($\nabla \cdot f = b$), dual reduced-cost complementary slackness ($c_e^\pi \ge 0$ at $l_e$, $c_e^\pi \le 0$ at $u_e$, $c_e^\pi = 0$ on $(l_e, u_e)$), and zero LP duality gap.
- **Circulation API (`Solve`, `BuildGlobalSupplyChainCirculationBenchmark`, `BuildNegativeCycleArbitrageCirculationBenchmark`)**:
  - Full `v0.1.0` circulation and source-sink API preserved with 100% backward compatibility.
