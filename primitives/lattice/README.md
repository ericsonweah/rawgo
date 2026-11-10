# `primitives/lattice` — Zero-Dependency Algebraic Number Theory, Lenstra-Lenstra-Lovász (`LLL`) Basis Reduction, Babai Nearest-Plane CVP & Short Integer Solution (`SIS`) Collision Engine

`primitives/lattice` provides a 100% zero-dependency Euclidean lattice geometry and cryptographic basis reduction subsystem for RawGo:

1. **Gram-Schmidt Orthogonalization (`GramSchmidt`)**:
   - Computes orthogonal vectors $\mathbf{b}^*_i = \mathbf{b}_i - \sum_{j < i} \mu_{i,j} \mathbf{b}^*_j$, squared norms $B_i = \|\mathbf{b}^*_i\|^2$, Gram-Schmidt coefficients $\mu_{i,j} = \frac{\langle \mathbf{b}_i, \mathbf{b}^*_j \rangle}{\langle \mathbf{b}^*_j, \mathbf{b}^*_j \rangle}$, lattice determinant $\det(\Lambda) = \prod_i \|\mathbf{b}^*_i\|$, and Hadamard orthogonality defect $\frac{\prod_i \|\mathbf{b}_i\|}{\det(\Lambda)}$.
2. **Lenstra-Lenstra-Lovász (`LLL`) Lattice Basis Reduction (`LLLReduce`)**:
   - Performs polynomial-time lattice basis reduction with parameter $\delta \in (1/4, 1)$ (default $\delta = 0.75$), enforcing both the size-reduction condition $|\mu_{i,j}| \le \frac{1}{2}$ for $j < i$ and the Lovász condition $\|\mathbf{b}^*_k\|^2 \ge (\delta - \mu_{k,k-1}^2)\|\mathbf{b}^*_{k-1}\|^2$, while tracking the unimodular transformation matrix $\mathbf{U} \in \mathrm{GL}_n(\mathbb{Z})$ ($\det(\mathbf{U}) = \pm 1$) such that $\mathbf{B}_{\text{reduced}} = \mathbf{U}\mathbf{B}_{\text{initial}}$.
3. **Babai Nearest-Plane Closest Vector Problem Solver (`BabaiNearestPlane`)**:
   - Approximates the Closest Vector Problem (`CVP`) for any target vector $\mathbf{t} \in \mathbb{R}^d$ within exponential factor $2^{n/2}$ by iteratively projecting onto hyperplanes spanned by the LLL-reduced Gram-Schmidt basis.
4. **Short Integer Solution (`SIS`) Modular Lattice Collision Finder (`FindSISShortVector`)**:
   - Constructs the dual $q$-ary kernel lattice $\Lambda_q^\perp(\mathbf{A}) = \{ \mathbf{z} \in \mathbb{Z}^m : \mathbf{A}\mathbf{z} \equiv \mathbf{0} \pmod q \}$ via Hermite/modular kernel embedding and reduces it with `LLLReduce` to find short non-zero integer collision vectors $\mathbf{z} \neq \mathbf{0}$.
