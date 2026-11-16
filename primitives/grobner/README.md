# `github.com/ericsonweah/rawgo/primitives/grobner` (`v0.2.0`)

Zero-dependency **Faugère $F_4$ Symbolic-Preprocessing Macaulay Matrix Gröbner Basis Engine over Exact `math/big.Rat`**, **Rabinowitsch Radical Ideal Membership**, **Monomial Quotient Staircase / Companion Matrix Analyzer**, and **Buchberger Reduced Gröbner Basis** primitive.

## Highlights (`v0.2.0`)

- **Faugère $F_4$ Macaulay Matrix Gröbner Basis Engine (`RatPoly`, `SymbolicPreprocessing`, `ComputeGrobnerF4`)**:
  - Arbitrary-precision rational (`*big.Rat`) multivariate polynomials over `OrderLex`, `OrderGrLex`, and `OrderGrevLex` eliminating floating-point coefficient drift completely.
  - Gebauer–Möller (`B`, `M`, `F`, and disjoint-product) critical-pair pruning combined with lowest-sugar-degree batch selection.
  - `SymbolicPreprocessing` assembling sparse Macaulay matrices over ordered monomial columns, exact rational Gaussian RREF reduction, and canonical monic tail-interreduction (certified on `Cyclic-4`, `Katsura-3`, twisted cubic, and multi-asset polynomial no-arbitrage pricing ideals).
- **Rabinowitsch Radical Ideal Membership (`ProveRadicalIdealMembership`)**:
  - Constructive Hilbert Nullstellensatz decision $f \in \sqrt{\langle g_1, \dots, g_s \rangle} \iff \langle g_1, \dots, g_s, 1 - t \cdot f \rangle = \langle 1 \rangle$ in $\mathbb{Q}[x_1,\dots,x_n,t]$, with exact nilpotency exponent extraction.
- **Quotient Algebra Staircase & Companion Matrices (`AnalyzeQuotientAlgebra`)**:
  - Decides zero-dimensionality of $A = \mathbb{Q}[x]/I$ via pure-power leading monomials $x_i^{d_i}$, counts exact vector-space dimension $\dim_{\mathbb{Q}}(\mathbb{Q}[x]/I) = \#\text{standard monomials}$ (Bézout root count with multiplicity), and constructs pairwise-commuting exact rational multiplication companion matrices $M_{x_i}$.
