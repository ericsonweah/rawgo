# Sovereign Higham `[13/13]` Matrix Exponential & Rational Padé Studio (Flagship #129)

Sovereign Flagship Application **#129** uniting **7 standalone RawGo primitives** (`pade`, `ode`, `radau`, `arnoldi`, `live`, `router`, `view`) with zero third-party dependencies:

1. **`github.com/ericsonweah/rawgo/primitives/pade`**: Nicholas Higham `[13/13]` scaling-and-squaring matrix exponential $\exp(tA)$, Sidje $\varphi_1(tA)b$ exact linear ODE propagator, Liouville-Jacobi $\det(\exp(tA)) = e^{\operatorname{tr}(tA)}$ & semigroup verifiers, univariate `[L/M]` rational Padé approximation, and Peter Wynn $\varepsilon$-algorithm sequence acceleration.
2. **`github.com/ericsonweah/rawgo/primitives/ode`**: Companion parity bridge (`MatrixExponentialPade13`).
3. **`github.com/ericsonweah/rawgo/primitives/radau`** & **`github.com/ericsonweah/rawgo/primitives/arnoldi`**: Hairer-Wanner 3-stage Order-5 $L$-stable `RADAU5` stiff integrator and two-pass DGKS Arnoldi `GMRES(m)`.
4. **`github.com/ericsonweah/rawgo/primitives/live`**, **`github.com/ericsonweah/rawgo/primitives/router`** & **`github.com/ericsonweah/rawgo/primitives/view`**: RawGo Live Thermosphere v0.9 + Exobase v1.0, HTTP routing, and SHA-256 CSP import-map verification.
