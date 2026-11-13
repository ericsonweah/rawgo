# `github.com/ericsonweah/rawgo/primitives/pade`

Zero-dependency **Henri Padé `[L/M]` Rational Function Approximation**, **Peter Wynn's $\varepsilon$-Algorithm**, and **Nicholas Higham's `[13/13]` Scaling-and-Squaring Matrix Exponential $\exp(A)$ & Sidje $\varphi_1(A)v$ Exponential-Integrator Operator**.

## Highlights

- **`ApproximateSeries` & `WynnEpsilonAccelerate`**: Exact `[L/M]` rational approximants $P_L(z)/Q_M(z)$ and diagonal Shanks/Wynn convergence acceleration beyond Taylor radii of convergence.
- **`MatrixExponential`, `Phi1Action`, & `Compute`**: Higham `[13/13]` Paterson-Stockmeyer matrix exponential with formal inverse ($\exp(A)\exp(-A)=I$), Liouville-Jacobi ($\det(\exp(A)) = e^{\operatorname{tr}(A)}$), semigroup, and singular-safe $\varphi_1(tA)b$ linear ODE certificates.
