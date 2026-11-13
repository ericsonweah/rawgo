# github.com/ericsonweah/rawgo/primitives/gaussquad

Zero-third-party-dependency standalone Go implementation of **Gene H. Golub & John H. Welsch's (1969) Symmetric Tridiagonal Jacobi-Matrix Orthogonal Polynomial Quadrature** and **Piessens / Laurie Embedded Gauss-Kronrod `G7-K15` Priority-Queue Adaptive Quadrature**:

- **Golub-Welsch Jacobi-Matrix Eigensolver (`tql2` Wilkinson-Shift QR)**: Generates sorted nodes $x_i$ and strictly positive weights $w_i = \mu_0 v_{0,i}^2$ exact up to polynomial degree $2n - 1$ across **Gauss-Legendre**, **Gauss-Chebyshev** (Type 1 & Type 2), **Gauss-Laguerre** ($x^\alpha e^{-x}$), **Gauss-Hermite** ($e^{-x^2}$), and **Gauss-Jacobi** ($(1-x)^\alpha (1+x)^\beta$).
- **Embedded `G7-K15` Adaptive Quadrature**: Max-heap priority-queue adaptive interval bisection sharing 7 Legendre nodes inside 15 Kronrod nodes to resolve endpoint singularities, Lorentzian spikes, and high-frequency oscillations to prescribed tolerances.
