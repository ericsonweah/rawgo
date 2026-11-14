# `primitives/sim` (`github.com/ericsonweah/rawgo/primitives/sim`)

100% pure-Go, zero-dependency scientific simulation, physical PDE/ODE/continuum solvers, dimensional validation, parameter calibration, deterministic scenario sweeps, and queueing/scalability modeling primitive (`CGO_ENABLED=0` compatible, zero goroutines started on import).

---

## Capabilities, Stability Rules & Validity Contracts

### 1. 7-Base SI Dimensional Analysis & Unit Conversion (`modeling_units_and_sweeps.go`)
- `Dimension` (`L, M, T, I, Theta, N, J`), `ParseUnit`, `ConvertQuantity`, and `ValidateParameterUnits` validate physical parameter compatibility before running solvers (`ErrDimensionMismatch`, `ErrUnknownUnit`).
- Supports SI prefixes, derived units (`N`, `Pa`, `J`, `W`, `Hz`, `V`, `ohm`, `L`, `min`, `h`, `bar`, `atm`, etc.), compound expressions (`kg*m/s^2`, `m^2/s`), and standalone affine `degC <-> K` conversions (rejecting ambiguous compound `degC` expressions with `ErrNonAffineCompoundUnit`).

### 2. 1D Advection-Diffusion PDE Solver (`SimulateAdvectionDiffusion1D`, `ValidateAdvectionDiffusion1D`)
- Solves $\partial_t u + c\,\partial_x u = D\,\partial_{xx} u + S(x,t)$ on $[0, L]$ using either `"explicit"` (FTCS diffusion + first-order upwind advection) or `"crank_nicolson"` (second-order implicit Thomas tridiagonal solver).
- **Boundary & Stability Contracts**:
  - Supports `BoundaryDirichlet`, `BoundaryNeumann`, and `BoundaryPeriodic`, validating IC/BC corner and periodicity compatibility (`ErrInvalidBoundaryCondition`).
  - Explicit mode enforces strict Courant-Friedrichs-Lewy and Fourier stability (`CFL = |c|dt/dx <= 1`, `Fo = D*dt/dx^2 <= 0.5`, and combined cell budget `|c|dt/dx + 2*D*dt/dx^2 <= 1`), failing fast with `ErrUnstableDiscretization` rather than diverging silently. Crank-Nicolson is unconditionally $L_2$-stable for linear constant-coefficient runs (note: large Courant/Peclet steps without spatial refinement can still exhibit dispersive oscillations).
  - Tracks composite-trapezoid `InitialMass`, `FinalMass`, `MassDrift`, and $L_2$ energy diagnostics, and respects `context.Context` cancellation and `ProgressCallback`.

### 3. Reproducible Manifests, Deterministic Sweeps & Pareto Comparison
- **Provenance & Reproducibility (`BuildModelRunManifest`, `VerifyReproducibility`)**: Records SHA-256 digests of canonicalized config JSON, input dataset bytes, numerical outputs, `Seed`, `SolverName`, `SolverVersion`, Go runtime/arch, and stopping reason (`ErrReproducibilityMismatch` on drift).
- **Parameter Sweeps (`RunParameterSweep`, `CompareScenarios`)**: Supports `"cartesian"`, `"monte_carlo"`, and stratified `"lhs"` (Latin Hypercube Sampling) driven by deterministic `SplitMix64` seeding with bounded worker concurrency (`MaxConcurrency`), computing per-objective quantile distributions (`P5`, `P50`, `P95`), deltas vs. baseline, and non-dominated Pareto-front indices.

### 4. Local Sensitivity & Bounded Levenberg-Marquardt Calibration (`modeling_calibration.go`)
- `ComputeLocalSensitivity`: Central finite-difference Jacobian $J_{ij} = \partial y_i / \partial \theta_j$ and dimensionless elasticities $E_{ij}$.
- `CalibrateLevenbergMarquardt`: Damped Gauss-Newton nonlinear least squares with box bounds (`LowerBounds`, `UpperBounds`), `context.Context` cancellation, residual variance $s^2 = \text{SSE}/(m-p)$, covariance $\Sigma = s^2 (J^T J)^{-1}$, standard errors, and 95% Student-$t$ confidence intervals.
- **Collinearity & Validity Disclosure (`CalibrationValidityStatement`)**: Explicitly inspects normal-matrix conditioning `(J^T J)` (`NormalMatrixCond`, `IsIllConditioned` when $\kappa > 10^{10}$ or rank-deficient) and sets `CIValid = false` when degrees of freedom $m \le p$, parameters are pinned at bounds, or collinearity invalidates linearized Gaussian covariance approximations.

### 5. Queueing, Scalability & Continuum Physics Solvers
- **Queueing & Capacity (`sim.go`)**: Analytical Erlang-C $M/M/c$ (`SolveMMc`), Gunther's Universal Scalability Law (`EvaluateUSL`), and priority-heap discrete-event simulator (`SimulateMMcQueue`).
- **ODE & Continuum Fluid/Conservation Solvers**: Classical RK4 / Dormand-Prince ODE integration (`ode_dynamics.go`), 1D Finite-Volume conservation laws (`fvm_conservation.go`), D2Q9 Lattice Boltzmann flow (`lbm_flow.go`), Smoothed Particle Hydrodynamics (`sph_fluid.go`), and Biot-Savart vortex dynamics (`vortex_biotsavart.go`).

---

## Isolated Verification

```sh
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test ./...
CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
```
