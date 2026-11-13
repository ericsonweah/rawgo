# `github.com/ericsonweah/rawgo/primitives/radau`

Zero-dependency standalone Go primitive implementing **Ernst Hairer & Gerhard Wanner's 3-Stage Order-5 Implicit `Radau IIA` (`RADAU5`) Collocation Runge-Kutta Integrator** for stiff ODEs and singular-mass-matrix **Index-1 Differential-Algebraic Equations (`DAE`s $M y' = f(t, y)$)**, featuring real/complex eigen-split Modified Newton-LU solving and $L$-stability ($|R(\infty)| = 0$) verification.

## Capabilities

- **Exact 3-Stage Order-5 `Radau IIA` Collocation Tableau (`VerifyRadauIIATableau`)**: Verifies Butcher simplifying assumptions $B(5)$, $C(3)$, and $D(2)$, Padé-$(2,3)$ $A$-stability along $z = \mathrm{i}\omega$, stiff accuracy $b^\top = e_3^\top A$ ($|R(\infty)| = 0$ $L$-stability), and exact $3 \times 3$ real/complex block diagonalization of $A^{-1}$.
- **Decoupled Real $\oplus$ Complex `RADAU5` Newton-LU Solver (`Integrate`, `IntegrateDAE`)**: Transforms the $3n \times 3n$ coupled stage system into one $n \times n$ real LU system $(\gamma h^{-1} M - J_f)$ and one $n \times n$ complex LU system $((\alpha + \mathrm{i}\beta) h^{-1} M - J_f)$.
- **Singular Mass-Matrix Index-1 `DAE` Support**: Natively solves $M y' = f(t, y)$ when $\det(M) = 0$ (e.g. Robertson autocatalytic kinetics in algebraic conservation form and Prothero-Robinson $\lambda = 10^5$ stiff test).
