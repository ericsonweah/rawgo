# `github.com/ericsonweah/rawgo/primitives/gametheory`

Zero-dependency Game-Theoretic Regret Minimization, Counterfactual Regret (`CFR`), Bimatrix Support-Enumeration Nash Equilibrium, and Evolutionary Replicator Dynamics Engine:
- **Regret Matching & Minimax Saddle-Point Solver (`SolveZeroSumRegretMatching`)**: Hart & Mas-Colell positive-regret matching with exact exploitability (NashConv) verification.
- **Extensive-Form Counterfactual Regret Minimization (`SolveInformationSetCFR`)**: Information-set CFR+ / CFR strategy profile convergence.
- **Exact Bimatrix Nash Equilibrium Solver (`SolveBimatrixNashEquilibria`)**: Support enumeration + indifference linear system solver for general-sum games $(A, B)$.
- **Evolutionary Replicator Dynamics (`SimulateReplicatorDynamics`)**: Simplex-preserving integration of $\dot{x}_i = x_i ((Ax)_i - x^T A x)$.
