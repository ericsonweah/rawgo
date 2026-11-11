# Sovereign `SDIRK4` & `ESDIRK32` Shared-Stage-LU Stiff Index-1 DAE Lab (Flagship #138)

Sovereign Flagship Application **#138** uniting **7 standalone RawGo primitives** (`dirk`, `ode`, `rosenbrock`, `radau`, `live`, `router`, `view`) with zero third-party dependencies:

1. **`rawgo.local/primitives/dirk`**: Hairer-Wanner 5-stage Order-4(3) stiffly-accurate $L$-stable Singly-Diagonally-Implicit Runge-Kutta (`SDIRK4`, $\gamma = 1/4$) and 4-stage Stage-Order-2 FSAL $L$-stable Explicit-First-Stage `ESDIRK32` sharing **1 real $n \times n$ shifted LU factorization** of $(M - h \gamma J)$ across all Modified-Newton implicit stages for stiff ODEs and singular-mass Index-1 DAEs $M y' = f(t, y)$.
2. **`rawgo.local/primitives/ode`**: Companion parity bridge (`IntegrateSDIRK4`).
3. **`rawgo.local/primitives/rosenbrock`** & **`rawgo.local/primitives/radau`**: Cross-family verification against linearly-implicit `RODAS4` and Order-5 collocation `RADAU5`.
4. **`rawgo.local/primitives/live`**, **`rawgo.local/primitives/router`** & **`rawgo.local/primitives/view`**: RawGo Live Thermosphere v0.9 + Exobase v1.0, HTTP routing, and SHA-256 CSP import-map verification.
