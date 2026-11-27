# `primitives/tensor` (`github.com/ericsonweah/rawgo/primitives/tensor`)

100% zero-dependency pure-Go scientific computing, numerical linear algebra, special functions, statistical inference, multi-way tensor decompositions, reverse-mode autograd, and INT8 quantized inference primitive (`CGO_ENABLED=0` compatible, zero background goroutines on import).

---

## Capabilities & Numerical Contracts

### 1. Dense & Sparse Numerical Linear Algebra (`scicomp_linalg.go`)
- **Direct Decompositions & Solvers**:
  - `DecomposeLU`: Partial-pivoting $PA = LU$ with `Solve`, `Determinant`, `LogAbsDet`, and Hager-Higham 1-norm `RCond`.
  - `DecomposeCholesky`: $A = LL^T$ for symmetric positive-definite matrices (`ErrNotPositiveDefinite` on asymmetry or non-positive pivots).
  - `DecomposeQR`: Householder QR (with optional column pivoting) and `SolveLeastSquares` for overdetermined $m \ge n$ systems.
  - `DecomposeSVD`: Golub-Kahan / one-sided Jacobi singular value decomposition (`ConditionNumber2`, `RCond2`, and truncated `PseudoInverseSolve`).
  - `EigenSymmetric`: Householder tridiagonalization + implicit Wilkinson-shifted QR for real symmetric matrices (`Values` ascending, orthonormal `Vectors`).
- **Sparse CSR & Krylov Iterative Solvers (`CSRMatrix`)**:
  - `NewCSRMatrix`, `DenseToCSR`, `MatVec`, `Transpose`.
  - `SolveSparseCG`: Jacobi-preconditioned Conjugate Gradient for SPD sparse systems.
  - `SolveSparseBiCGSTAB`: Jacobi-preconditioned BiCGSTAB for general non-symmetric sparse systems.
- **Conditioning, Singularity & Convergence Rules**:
  - All inputs validate finite `float64` entries (`ErrNonFiniteInput`), rectangular dimensions (`ErrInvalidDimensions`), and `MaxMatrixDim = 4096` (`ErrDimensionExceedsMax`).
  - Exact or working-precision rank deficiency returns `ErrSingularMatrix`. Systems with `RCond < IllConditionedRCondThreshold` (`1e-12`) remain solvable when non-singular but explicitly report `RCond` / `ConditionNumber2` (`flaggedIllConditioned == true`) alongside relative residual $\|Ax - b\|_2 / \|b\|_2$.
  - Iterative and spectral methods check true relative residuals and return `ErrNonConvergence` if `MaxIterations` is exhausted without meeting tolerance (`Default Tol = 1e-10`).

### 2. NIST DLMF Special Functions & Statistical Inference (`scicomp_special_stats.go`)
- **Special Functions**:
  - Gamma/Beta family: `Digamma`, `LogBeta`, regularized incomplete gamma `RegIncGammaP` / `RegIncGammaQ` (Taylor series + Lentz continued fractions so $P + Q = 1$), and `RegIncBeta` ($I_x(a,b)$).
  - Gaussian & Error: `NormalCDF`, Acklam rational + Halley-refined `NormalQuantile` ($p \in (0,1)$), and `ErfInv` ($x \in (-1,1)$).
  - Cylindrical & Modified Bessel: `BesselJ0`, `BesselJ1`, `BesselJn` (Miller backward recurrence + Hankel asymptotic), `BesselI0`, `BesselI1`, `BesselK0`, `BesselK1` ($x > 0$, DLMF 10.31/10.40).
  - Complete & Symmetric Elliptic Integrals: Carlson `CarlsonRF(x,y,z)`, `EllipticK(m)`, and `EllipticE(m)` ($m < 1$).
  - Out-of-domain arguments return `ErrDomain`; `NaN`/`±Inf` inputs return `ErrNonFiniteInput`.
- **Descriptive Statistics, Distributions, Regression & Hypothesis Tests**:
  - `SummarizeSample` (Neumaier compensated summation for mean/variance/skewness/excess kurtosis on ill-conditioned large-offset data), `Quantile` (Hyndman-Fan Type 7), `Median`, `IQR`.
  - Exact CDFs and upper-tail survival functions: `StudentTCDF`/`StudentTSurvival`, `ChiSquareCDF`/`ChiSquareSurvival`, `FDistCDF`/`FDistSurvival`.
  - SVD-backed `FitOLS` and Ridge $L_2$ `FitRidge` reporting coefficients, standard errors, $t$-stats, two-sided $p$-values, $R^2$, adjusted $R^2$, and `ConditionNumber`.
  - Two-sample tests: `WelchTTest` (Welch-Satterthwaite df, 95% CI, two-sided $p$-value) and exact/asymptotic `KolmogorovSmirnov2Sample`.

### 3. Tensor Autograd, Forward HyperDual & Implicit-Adjoint Linear Algebra
- Reverse-mode automatic differentiation (`Tensor`, `Backward`), `LinearLayer`, `ScaledDotProductAttention`, `AdamW` optimizer, symmetric `QuantizeInt8` / `QuantizedMatMul`, and portable computation graph serialization (`tensor.go`).
- **Forward-Mode `Dual` & Second-Order `HyperDual` (`autodiff_dual_and_linalg.go`)**:
  - `Dual` ($a + b\varepsilon$): `ForwardGrad` and `ForwardJacobian` across elementary functions (`Sin`, `Cos`, `Exp`, `Log`, `Sqrt`, `Tanh`, `Pow`, `Softplus`, `Sigmoid`).
  - `HyperDual` ($f_0 + f_1\varepsilon_1 + f_2\varepsilon_2 + f_{12}\varepsilon_1\varepsilon_2$, Fike & Alonso 2011): `HyperDualHessian` computes exact machine-precision symmetric Hessians in $\binom{n+1}{2}$ evaluations with zero step-size truncation and zero subtractive cancellation.
- **Differentiable Linear Algebra & Extended Wengert Tape (`autodiff_dual_and_linalg.go`)**:
  - Extended reverse-mode ops: `Sub`, `Neg`, `Scale`, `Div`, `Sum`, `TensorMean` / `(*Tensor).Mean`, `Transpose`, `Exp`, `Log`, `Tanh`, `Softplus`, numerically stable `LogSumExp`, and `QuadraticForm`.
  - Implicit-function adjoint linear algebra: `LinearSolve(A, b)` (supporting 1D `[N]` and 2D `[N, K]` RHS via `DecomposeLU` with $\bar{b} = A^{-\top}\bar{x},\; \bar{A} = -\bar{b}x^\top$ without unrolling pivot loops) and `CholeskyLogDet(S)` ($\nabla_S \ln\det S = S^{-1}$ for SPD matrices).
- Geometric Multigrid 2D/3D Poisson solver (`multigrid_poisson.go`), Non-Negative Matrix Factorization (`nmf_factorization.go`), Robust PCA via Principal Component Pursuit (`rpca_pcp.go`), and Tucker HOSVD multi-way tensor decomposition (`tucker_hosvd.go`).

---

## Limitations

- Dense decompositions operate in pure Go `float64` memory without BLAS/LAPACK/SIMD CGo bindings (`MaxMatrixDim = 4096`); very large dense factorizations should prefer sparse `CSRMatrix` Krylov solvers or reduced-rank decompositions.

---

## Isolated Verification

```sh
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test ./...
CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
```
