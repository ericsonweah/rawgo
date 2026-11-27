# `github.com/ericsonweah/rawgo/primitives/parareal` (`v0.2.0`)

**RawGo Standalone Primitive #300 (`v0.2.0`)**: Zero-third-party-dependency Go `1.27` implementation of **Parallel-in-Time (`PinT`) `Parareal`** and **Non-Intrusive Full Approximation Storage (`FAS`) Multigrid Reduction in Time (`MGRIT`)**:

- **Concurrent Bounded-Worker `Parareal` Engine (`SolvePararealConcurrent`)**:
  - Executes $N_{\text{slices}}$ expensive fine propagators $\mathcal{F}(t_n, t_{n+1}, U_n^k)$ concurrently across a persistent bounded Go worker pool (`Workers`, `context.Context` cancellation) writing into deterministic per-slice buffers `F_n^k` so IEEE-754 floating-point results are **100% bit-for-bit identical** regardless of goroutine scheduling order or worker count.
  - Couples concurrent fine propagation with sequential coarse predictor-corrector sweeps $U_{n+1}^{k+1} = \mathcal{F}(U_n^k) + (\mathcal{G}(U_n^{k+1}) - \mathcal{G}(U_n^k))$, certifying superlinear contraction in $k \ll N_{\text{slices}}$ iterations and exact finite-step termination $U_n^{N_{\text{slices}}} \equiv U_n^{\text{serial fine}}$ ($< 10^{-14}$).
- **Non-Intrusive Multi-Level `FAS` `MGRIT` (`SolveMGRITTwoLevel` & `SolveMGRITMultiLevel`)**:
  - Implements Falgout–Friedhoff–Kolev–MacLachlan–Schroder Multigrid Reduction in Time across $L \ge 2$ temporal grid levels with coarsening factor $m \ge 2$, nonlinear Full Approximation Storage (`FAS`), and both `F`-relaxation and `FCF`-relaxation (`F-relax -> C-relax -> F-relax`), tracking $L_\infty$ and $L_2$ discrete space-time residual histories.
  - `AdvectionDiffusionReactionPDE1D` & `VerifyPinTContractionSuite`: Zero-heap-allocation RK4 fine propagator paired with an unconditionally L-stable $O(N_x)$ Sherman–Morrison cyclic-tridiagonal Backward-Euler Newton coarse propagator on a 1D nonlinear Advection-Diffusion-Reaction PDE, certifying rapid `MGRIT` `FCF` contraction on advection-dominated regimes where plain `Parareal` (`F`-relaxation) slows down.
- **v0.1.0 Tercentennial API Preserved**: `Solve`, `BuildViscousHeatPararealBenchmark`, and `BuildNonlinearOscillatorFiniteTerminationBenchmark` remain 100% backward-compatible.
