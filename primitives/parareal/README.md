# github.com/ericsonweah/rawgo/primitives/parareal

**RawGo Standalone Primitive #300 — Tercentennial Milestone**: Zero-third-party-dependency Go implementation of **Jacques-Louis Lions, Yvon Maday & Gabriel Turbinici's (2001) Parallel-in-Time `Parareal` Multigrid-in-Time Predictor-Corrector**:

- **Concurrent Fine Propagator $\mathcal{F}$ + Serial Coarse Propagator $\mathcal{G}$**: Decomposes $[t_0, T]$ into $P$ time slices $[T_n, T_{n+1}]$, executing high-accuracy fine slice propagators (`RK4` or A-stable `Trapezoidal`) concurrently across Go worker goroutines while propagating rapid serial corrections (`BackwardEuler`, `ForwardEuler`, or `RK2`) via:
  $$U_{n+1}^{k+1} = \mathcal{F}(T_{n+1}, T_n, U_n^k) + \bigl(\mathcal{G}(T_{n+1}, T_n, U_n^{k+1}) - \mathcal{G}(T_{n+1}, T_n, U_n^k)\bigr)$$
- **Formal Convergence & Finite-Step Termination Certificates**: Certifies superlinear defect contraction in $k \ll P$ sweeps, exact finite-step termination $U_n^P \equiv U_n^{\mathrm{fine\text{-}serial}}$ at $k = P$, concurrent goroutine slice determinism under `-race`, and closed-form analytical PDE/ODE accuracy.
