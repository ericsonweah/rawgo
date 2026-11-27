# github.com/ericsonweah/rawgo/primitives/chebyshev

Zero-dependency standalone Go primitive implementing **Lloyd N. Trefethen's Chebyshev Pseudospectral Collocation, Clenshaw-Curtis Quadrature, Barycentric Interpolation & Spectral PDE Solvers**:

- **Chebyshev-Gauss-Lobatto (`CGL`) Differentiation Matrices ($D_N, D_N^{(2)}$)**: Half-angle trigonometric difference formulation with Baltensperger-Trummer negative-sum diagonal stabilization ($\|D_N \mathbf{1}\|_\infty \le 10^{-14}$).
- **Salzer Barycentric Interpolation, `DCT-I` Modal Expansion & Clenshaw-Curtis Quadrature**: Runge-phenomenon-free $O(N)$ evaluation, Type-I Discrete Cosine Transform modal decay diagnostics, and exact degree-$N$ polynomial quadrature.
- **1D & 2D Kronecker-Sum Pseudospectral BVP & Sturm-Liouville Eigenvalue Solvers**: Exponential $O(\rho^{-N})$ spectral accuracy on 1D advection-diffusion-reaction BVPs, 2D elliptic Helmholtz/Poisson PDEs, and Dirichlet operator eigenvalues.
