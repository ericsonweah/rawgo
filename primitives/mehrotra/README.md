# `github.com/ericsonweah/rawgo/primitives/mehrotra`

Standalone zero-dependency Go primitive implementing **Sanjay Mehrotra's (1992) Predictor-Corrector Primal-Dual Path-Following Interior-Point Solver** for Linear and Separable Convex Quadratic Programs.

## Highlights

- **Single-Cholesky Predictor-Corrector Iteration**: Factors the symmetric positive-definite normal-equations matrix $M = A \Theta A^\top$ once per iteration via exact Cholesky $L L^\top$, reusing $L$ for both the affine-scaling predictor and the cubic-centered second-order $-\Delta X_{\text{aff}} \Delta s_{\text{aff}} + \sigma \mu e$ corrector.
- **Full KKT & Strong Duality Certificates**: Certifies primal feasibility $\|A x^* - b\|_\infty$, dual feasibility $\|A^\top y^* + s^* - Q x^* - c\|_\infty$, pairwise complementary slackness $\max_i |x_i^* s_i^*|$, and zero duality gap.
