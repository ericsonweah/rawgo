# `primitives/lattice` — Zero-Dependency Euclidean/Cryptographic Integer Lattices (`LLL`, `CVP`, `SIS`) & Order-Theoretic Complete Heyting Algebras, Knaster–Tarski Fixed Points & Galois Connections (`v0.2.0`)

`primitives/lattice` unifies both geometric/cryptographic integer lattice reduction and algebraic/order-theoretic complete lattice & Heyting semantics in 100% pure Go:

1. **Gram-Schmidt Orthogonalization (`GramSchmidt`)**:
   - Computes orthogonal vectors $\mathbf{b}^*_i$, Gram-Schmidt coefficients $\mu_{i,j}$, lattice determinant $\det(\Lambda)$, and Hadamard orthogonality defect.
2. **Lenstra-Lenstra-Lovász (`LLL`) Lattice Basis Reduction (`LLLReduce`)**:
   - Polynomial-time basis reduction enforcing size-reduction $|\mu_{i,j}| \le \frac{1}{2}$ and the Lovász condition $\|\mathbf{b}^*_k\|^2 \ge (\delta - \mu_{k,k-1}^2)\|\mathbf{b}^*_{k-1}\|^2$ while tracking unimodular $\mathbf{U} \in \mathrm{GL}_n(\mathbb{Z})$.
3. **Babai Nearest-Plane CVP (`BabaiNearestPlane`) & Modular `SIS` Kernel Collisions (`FindSISShortVector`)**:
   - Solves approximate `CVP` and finds short non-zero vectors $\mathbf{z} \in \Lambda_q^\perp(\mathbf{A})$ satisfying $\mathbf{A}\mathbf{z} \equiv \mathbf{0} \pmod q$.
4. **Complete Lattices & Complete Heyting Algebras (`NewFiniteLattice`, `NewCompleteHeytingAlgebra`, `NewKripkeOpenSetHeytingAlgebra` — `v0.2.0`)**:
   - Verifies poset & complete-lattice axioms, constructs exact Heyting residuation $(a \Rightarrow b) = \bigvee \{ c \mid c \wedge a \le b \}$ and intuitionistic pseudo-complements $\neg a = (a \Rightarrow \bot)$, separates intuitionistic logic from classical Boolean algebras via Kripke upward-closed topological opens ($U \vee \neg U \neq \top$ and $\neg\neg U \neq U$), and certifies Glivenko's Theorem ($\neg\neg(a \vee \neg a) = \top$) and Brouwer's Law ($\neg\neg\neg a = \neg a$).
5. **Knaster–Tarski Fixed-Point Solver & Cousot–Cousot Galois Connections (`SolveKnasterTarskiFixedPoints`, `VerifyGaloisConnection` — `v0.2.0`)**:
   - Computes least ($\mu F$) and greatest ($\nu F$) fixed points of monotone operators with exact Tarski pre/post-fixed-point duality checks, and certifies abstract-interpretation Galois connections $\alpha(c) \le_A a \iff c \le_C \gamma(a)$ with global fixed-point soundness $\alpha(\mu F_C) \le_A \mu F_A$.
