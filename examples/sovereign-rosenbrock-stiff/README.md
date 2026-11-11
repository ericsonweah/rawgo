# Sovereign Hairer-Wanner Rosenbrock `RODAS4` & Zero-Newton Index-1 DAE Lab (Flagship #134)

Sovereign Flagship Application **#134** uniting **7 standalone RawGo primitives** (`rosenbrock`, `ode`, `radau`, `pade`, `live`, `router`, `view`) with zero third-party dependencies:

1. **`rawgo.local/primitives/rosenbrock`**: Ernst Hairer & Gerhard Wanner 5-stage Order-4(3) stiffly-accurate $L$-stable linearly-implicit Rosenbrock-Wanner (`RODAS4`) and Lang-Verwer 3-stage Order-3(2) (`ROS3P`) integrators for stiff ODEs and singular-mass Index-1 DAEs $M y' = f(t, y)$ using **1 real LU factorization per step and 0 nonlinear Newton iterations**.
2. **`rawgo.local/primitives/ode`**: Companion parity bridge (`IntegrateRosenbrockRODAS4`).
3. **`rawgo.local/primitives/radau`** & **`rawgo.local/primitives/pade`**: 3-stage Order-5 $L$-stable `RADAU5` collocation and Higham `[13/13]` scaling-and-squaring matrix exponential $\exp(tA)$.
4. **`rawgo.local/primitives/live`**, **`rawgo.local/primitives/router`** & **`rawgo.local/primitives/view`**: RawGo Live Thermosphere v0.9 + Exobase v1.0, HTTP routing, and SHA-256 CSP import-map verification.
