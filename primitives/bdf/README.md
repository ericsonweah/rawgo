# `github.com/ericsonweah/rawgo/primitives/bdf`

Zero-dependency standalone Go primitive implementing **C. William Gear's Stiff Backward Differentiation Formulas (`BDF1`–`BDF5`)** with exact variable-step Lagrange differentiation weights, variable-order adaptive step control, Modified Newton-LU implicit solving, Dahlquist $A(\alpha)$-stability root-locus wedge verification, and stiff chemical-kinetics conservation auditing.

## Capabilities

- **Normalized Gear Coefficients & Order-Condition Verifier (`GearCoefficients`, `VerifyGearOrderConditions`)**: Closed-form harmonic-normalized coefficients $\sum_{m=0}^k \alpha_m y_{n-m} = h \beta_0 f(t_n, y_n)$ for $1 \le k \le 6$ with exact polynomial degree-$k$ algebraic verification.
- **Dahlquist $A(\alpha)$-Stability Wedge Audit (`AuditDahlquistStability`)**: Boundary root-locus evaluation $z(\theta) = \beta_0^{-1} \sum_{m=0}^k \alpha_m e^{-\mathrm{i} m \theta}$ confirming $A$-stability ($\alpha = 90^\circ$) for `BDF1` and `BDF2` (Dahlquist's Second Barrier) and $A(\alpha)$-stability wedges ($\alpha_3 \approx 86.03^\circ$, $\alpha_4 \approx 73.35^\circ$, $\alpha_5 \approx 51.84^\circ$, $\alpha_6 \approx 17.84^\circ$), plus zero-stability breakdown at $k = 7$.
- **Exact Variable-Step / Variable-Order Implicit Solver (`Integrate`, `IntegrateFunc`)**: Direct variable-step Lagrange derivative weights $\ell'_m(\tau_0)$ with CVODE predictor-corrector local truncation error control $c_{\text{err}} = [\ell'_0(\tau_0)(\tau_0 - \tau_{k+1})]^{-1}$, Modified Newton iteration, partial-pivoting LU factorization, and analytical or scaled finite-difference Jacobians.
- **Built-In Stiff Benchmarks**: H. H. Robertson (1966) autocatalytic chemical kinetics ($k_2 = 3 \times 10^7$), Curtiss-Hirschfelder (1952) stiff boundary-layer ODE with exact closed-form solution, and stiff Van der Pol ($\mu = 100$) relaxation oscillation.
