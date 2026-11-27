# `github.com/ericsonweah/rawgo/primitives/tucker` (`v0.2.0`)

Zero-dependency standalone Go multilinear algebra, **Oseledets Tensor-Train (`TT-SVD`, `TT-Rounding`, `TT-ALS`)**, **Tucker Higher-Order SVD (`HOSVD`)**, **CANDECOMP/PARAFAC (`CP-ALS`)**, and **Nuclear-Norm Matrix Completion (`Soft-Impute`)** engine.

## Key Capabilities

### `v0.2.0` — Oseledets Tensor-Train (`TTTensor`) Algebra & High-Dimensional `TT-ALS` PDE Solver
- **Oseledets Tensor-Train (`TTTensor`) Compression & Algebra**:
  - Represents $d$-dimensional tensors $\mathcal{X} \in \mathbb{R}^{n_1 \times \dots \times n_d}$ as $d$ order-3 TT cores $G_k \in \mathbb{R}^{r_{k-1} \times n_k \times r_k}$ ($r_0 = r_d = 1$) in $O(d n r^2)$ storage instead of $O(n^d)$.
  - `TTSVD` with Householder QR + One-Sided Hestenes–Jacobi SVD guaranteeing Oseledets Theorem 2.2 quasi-optimal error $\|\mathcal{X} - \tilde{\mathcal{X}}\|_F \le \varepsilon \|\mathcal{X}\|_F$.
  - `LeftOrthogonalize`, `RightOrthogonalize`, $O(d n r^3)$ `TTRound` (never materializing dense $O(n^d)$), `TTAdd`, `TTScale`, `TTHadamard`, `TTDot`, orthogonalized cancellation-free `TTNorm`, and $O(d r^2)$ `EvalEntry`.
- **Matrix-Product Operators (`TTOperator`) & `SolveTTALS` High-Dimensional Basket PDE Solver**:
  - Exact rank-2 Kronecker-sum (`NewKroneckerSumTTOperator`), rank-1 Kronecker-product (`NewRank1TTOperator`), and rank-3/rank-4 coupled convection-diffusion-correlation-potential basket PDE operators (`NewCoupledBasketEllipticTTOperator`) in $d \in [4, 10+]$ dimensions.
  - Holtz–Rohwedder–Schneider Alternating Linear Scheme (`SolveTTALS`) solving 6D ($16^6 = 16,777,216$ grid points) and 10D ($16^{10} > 1.099 \times 10^{12}$ grid points) elliptic / basket pricing PDEs to $< 10^{-11}$ relative error using $< 0.01\%$ of dense storage (`CompressionRatio > 10,000x`).

### `v0.1.0` — 3-Way Tucker `HOSVD`, `CP-ALS` & `Soft-Impute` Matrix Completion
- **`DecomposeTuckerHOSVD` & `UnfoldMode` / `ModeProduct`**: Orthonormal Tucker factor matrices and core projection.
- **`DecomposeCPALS`**: Khatri–Rao normal-equations Alternating Least Squares.
- **`CompleteMatrixSoftImpute`**: Iterative Singular Value Thresholding (`SVT`) nuclear-norm matrix completion.

## Standalone Verification

```bash
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -count=1 ./...
CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -count=1 ./...
```
