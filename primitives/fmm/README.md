# `github.com/ericsonweah/rawgo/primitives/fmm` (`v0.2.0`)

Zero-dependency standalone Go implementation of 2D & 3D **Adaptive Fast Multipole Methods (`FMM`)** for $O(N)$ electrostatic, gravitational, screened Yukawa/Debye–Hückel, and kernel-independent $N$-body evaluation.

## Key Capabilities

### `v0.2.0` — 3D Adaptive Octree Cartesian Taylor FMM & Fong–Darve Black-Box Chebyshev FMM
- **3D Laplace & Screened Yukawa Adaptive Octree FMM (`Solve3DLaplaceFMM`, `Solve3DScreenedYukawaFMM`)**:
  - Decomposes arbitrary clustered 3D point-charge distributions (`Particle3D{X, Y, Z, Charge}`) into an adaptive octree with tight bounding-sphere expansion centers and Dehnen's symmetric multipole acceptance criterion $(r_T + r_S) \le \theta \|\mathbf{c}_T - \mathbf{c}_S\|$.
  - Executes all 5 stages (`P2M`, `M2M`, symmetric well-separated `M2L`, `L2L`, and concurrent `L2P + P2P`) via degree-graded Cartesian multi-index Taylor expansions and Lindsay–Krasny three-term kernel derivative recurrences for both $\frac{1}{r}$ and $\frac{e^{-\kappa r}}{r}$, preserving exact Newton's Third Law conservation ($\sum_i \mathbf{F}_i = \mathbf{0}$) to machine precision and $< 10^{-7}$ relative $L^2$ potential & force error against `DirectEvaluate3D`.
- **Fong–Darve Black-Box Kernel-Independent 3D Chebyshev FMM (`Solve3DChebyshevFMM`)**:
  - Tensor-product $p^3$ Chebyshev barycentric anterpolation (`P2M`), $O(p^4)$ Kronecker `M2M` / `L2L` transfers, `M2L` node interactions, and division-free differentiated Chebyshev `L2P` evaluation supporting 3D Laplace, Screened Yukawa, Gaussian RBF ($e^{-\alpha r^2}$), and custom radial kernels.
- **Bounded Concurrency & Cancellation**: Lock-free per-target `M2L` and per-leaf `L2P + P2P` worker pools controlled by `Workers int` and `context.Context`.

### `v0.1.0` — 2D Greengard–Rokhlin Complex-Analytic Quadtree FMM
- **`Solve` & `DirectEvaluate`**: Complete 5-stage 2D complex-plane Laurent/Taylor quadtree FMM for $\Phi(z_i) = \operatorname{Re}\sum_{j \ne i} q_j \ln(z_i - z_j)$ and $-\nabla \Phi(z_i)$ with order-$p$ spectral convergence (`BuildOrderPConvergenceFMMBenchmark`).

## Standalone Verification

```bash
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -count=1 ./...
CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -count=1 ./...
```
