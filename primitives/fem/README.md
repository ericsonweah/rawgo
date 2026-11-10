# `primitives/fem` — Zero-Dependency 2D Finite Element Method (`P1` Galerkin Triangular Mesh) & Elliptic PDE Solver

`primitives/fem` provides a 100% zero-dependency 2D piecewise-linear Courant `P1` Galerkin Finite Element Method solver for elliptic reaction-diffusion / Poisson-Helmholtz equations $-\nabla \cdot (\alpha \nabla u) + \kappa u = f$ with Dirichlet boundary enforcement, stiffness/mass matrix assembly, energy norm computation, and $L^2$/$L^\infty$ convergence verification.
