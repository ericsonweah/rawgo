# `github.com/ericsonweah/rawgo/primitives/rosenbrock`

Zero-third-party-dependency **Hairer & Wanner (1996, Ch. IV.7 & VI.3)** 4th-order stiffly-accurate $L$-stable **Linearly-Implicit Rosenbrock-Wanner (`RODAS4` / `ROS3P`)** integrator for stiff ODEs and singular-mass-matrix Index-1 Differential-Algebraic Equations $M y' = f(t, y)$.

Unlike implicit multi-step (`BDF`) or implicit Runge-Kutta (`Radau IIA`) solvers, Rosenbrock-Wanner linearizes the implicit stage system directly into **one single real $n \times n$ matrix LU factorization per step** ($E = \frac{1}{h\gamma} M - J$) with Hairer-Wanner's $J$-free stage transformation (zero nonlinear Newton loops and zero $J \cdot v$ matrix-vector products).

## Public API

- `Integrate(req IntegrateRequest) (IntegrateResult, error)`
- `IntegrateDAE(f RHSFunc, jac JacobianFunc, ft TimeDerivFunc, req IntegrateRequest) (IntegrateResult, error)`
- `VerifyRosenbrockTableau(method string) (TableauAudit, error)`
- `BuildRobertsonRosenbrockDAEBenchmark() IntegrateRequest`
- `BuildVanDerPolAndProtheroBenchmarks() (IntegrateRequest, IntegrateRequest)`
