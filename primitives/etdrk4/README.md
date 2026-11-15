# `github.com/ericsonweah/rawgo/primitives/etdrk4` (`v0.2.0`)

Zero-dependency standalone Go primitive implementing **4th-Order Exponential Time-Differencing Runge–Kutta (`ETDRK4`)** and **Adaptive Embedded `ETDRK4(3)`** integrators for stiff semilinear ODEs, 1D/2D Fourier-pseudospectral reaction-diffusion PDEs, and non-local Lévy jump-diffusion PIDEs:

$$\frac{du}{dt} = \mathcal{L}u + \mathcal{N}(t, u)$$

## Key Capabilities

### `v0.2.0` — Adaptive `ETDRK4(3)`, 2D Reaction-Diffusion & Merton Lévy PIDE
- **Adaptive Embedded `IntegrateAdaptiveETDRK43` (`EvalEmbeddedETDRK43Coefficients`)**:
  - Pairs Krogstad's stiffly accurate 4th-order `ETDRK4` with an embedded 3rd-order `FSAL` exponential estimator sharing the same Cauchy-contour $\varphi_1, \varphi_2, \varphi_3$ evaluations.
  - Driven by a Gustafsson `PI` / constant-$h$ deadbeat retention step-size controller (`ATol`, `RTol`, step rejection/retry, and cached $\varphi$-tables when $h$ is held constant).
- **2D Periodic Pseudo-Spectral Reaction-Diffusion (`Solve2DAllenCahnETDRK4`, `Solve2DGrayScottETDRK4`)**:
  - Built-in 2D radix-2 Cooley–Tukey FFT (`fft2DRadix2`) evolving stiff 2D Allen–Cahn phase separation while certifying discrete Ginzburg–Landau free-energy monotonicity $\mathcal{E}(u(t_{n+1})) \le \mathcal{E}(u(t_n)) + \varepsilon_{\text{tol}}$ and $|u| \le 1$ maximum-principle bounds, plus 2-species 2D Gray–Scott pattern formation.
- **1D Fourier-Space Merton Jump-Diffusion Option PIDE (`SolveMertonJumpPIDEETDRK4`, `MertonExactEuropeanOption`)**:
  - Diagonalizes both diffusive stiffness ($\frac{1}{2}\sigma^2 \partial_{xx}$) and the non-local Lévy jump integral ($\lambda \int [u(x+y) - u(x)] \nu(dy)$) simultaneously in Fourier space via the Lévy–Khintchine characteristic exponent with $O(\Delta x^4)$ Euler–Maclaurin strike-kink correction, cross-validated to $< 10^{-5}$ error against Merton's exact closed-form series expansion.

### `v0.1.0` — Fixed-Step Kassam–Trefethen `ETDRK4` & 4th-Order Biharmonic / KS PDEs
- **Cauchy Contour Evaluation (`EvalETDRK4Coefficients`, `VerifyContourPhiCoefficients`)**: Eliminates catastrophic $O(z^{-3})$ $0/0$ cancellation near $z = 0$.
- **Modal & Real Integrators (`IntegrateDiagonalComplex`, `IntegrateSemilinearReal`, `Integrate`)**: 4th-order manufactured biharmonic and Kuramoto–Sivashinsky benchmarks stepping $> 10\times$–$40\times$ above explicit RK4 CFL limits with zero matrix factorizations.

## Standalone Verification

```bash
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -count=1 ./...
CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -count=1 ./...
```
