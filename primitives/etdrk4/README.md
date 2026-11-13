# `github.com/ericsonweah/rawgo/primitives/etdrk4`

Zero-dependency standalone Go primitive implementing the **Cox–Matthews (2002) & Kassam–Trefethen (2005) 4th-Order Exponential Time-Differencing Runge–Kutta (`ETDRK4`)** integrator for stiff semilinear ODEs and Fourier-pseudospectral PDEs:

$$\frac{du}{dt} = \mathcal{L}u + \mathcal{N}(t, u)$$

## Key Capabilities

- **Kassam–Trefethen Cauchy Contour Integral Operator Evaluation (`EvalETDRK4Coefficients`)**: Evaluates the stiff exponential Runge–Kutta weights $\kappa(z)$, $\alpha(z)$, $\beta(z)$, and $\gamma(z)$ via a 64-point complex trapezoidal rule on a Cauchy circle $\Gamma = \{z + R e^{i\theta}\}$ around $z = h\lambda_k \in \mathbb{C}$, completely eliminating the $O(z^{-3})$ $0/0$ catastrophic cancellation of naive Cox–Matthews formulas near $z = 0$ (including exact zero modes $\lambda_0 = 0$).
- **Modal & Real Semilinear Integrators (`IntegrateDiagonalComplex`, `IntegrateSemilinearReal`)**: Exact propagation of stiff linear dynamics $e^{h\mathcal{L}}$ with zero matrix factorizations per time step and full 4th-order temporal accuracy.
- **Fourier-Pseudospectral Stiff PDE Benchmarks (`Integrate`)**:
  - `BuildManufacturedFourthOrderBiharmonicBenchmark` — 4th-order stiff biharmonic reaction-diffusion PDE $u_t = u_{xx} - \nu u_{xxxx} - u^3 + s(x,t)$ stepping $> 40\times$ above the explicit RK4 CFL limit while certifying empirical Richardson convergence order $\approx 4.00$.
  - `BuildKuramotoSivashinskyETDRK4Benchmark` — Kassam–Trefethen 4th-order Kuramoto–Sivashinsky equation $u_t + u u_x + u_{xx} + u_{xxxx} = 0$ with built-in radix-2 FFT/IFFT and Orszag $2/3$-rule spectral dealiasing, cross-verified against a fine $h/2$ reference trajectory and exact spatial-mean conservation.

## Standalone Verification

```bash
GOWORK=off GOPROXY=off go test -race -count=1 ./...
```
