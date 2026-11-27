# github.com/ericsonweah/rawgo/primitives/imex

Zero-dependency Implicit-Explicit Additive Runge-Kutta (`IMEX-ARK`) adaptive time integrators (`ARS(4,4,3)` Order 3(2) & `ARS(2,3,2)` Order 2(1), Ascher, Ruuth & Spiteri 1997) for stiff partitioned ODEs and semi-discrete advection-diffusion-reaction PDEs $y'(t) = f_{\text{exp}}(t, y) + g_{\text{imp}}(t, y)$.

## Capabilities

- **Partitioned Explicit / Implicit Time-Stepping**: Treats convective or nonlinear non-stiff terms $f_{\text{exp}}(t, y)$ explicitly (zero Jacobian evaluations of $f_{\text{exp}}$) while integrating stiff diffusive or reactive terms $g_{\text{imp}}(t, y)$ implicitly with an $A$-stable and $L$-stable DIRK tableau ($R_{\text{imp}}(\infty) = 0$).
- **Shared-Stage-LU Modified Newton Solver**: Reuses a single real $n \times n$ LU factorization of $W = I - h\gamma J_g(t_n, y_n)$ across all implicit stages per step AND filters the embedded local truncation error estimate through $W^{-1}(y_{n+1} - \hat{y}_{n+1})$ for $L$-damped adaptive PI step-size control.
- **Exact Coupled Butcher-Tree & Stability Verification**: Certifies pure and cross-coupled order conditions ($\tilde{b}^\top \tilde{A} c = \tilde{b}^\top A c = b^\top \tilde{A} c = b^\top A c = 1/6$ for `ARS(4,4,3)`), imaginary-axis $A$-stability, and algebraic $L$-stability.
- **Built-in PDE & Stiff Split Benchmarks**: Periodic 1D nonlinear viscous Burgers PDE (6th-order conservative spatial discretization verified against the exact Cole-Hopf analytical solution and discrete mass conservation) and stiff nonlinear reaction-transport split systems.
