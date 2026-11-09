# RawGo `primitives/zkp`

Zero-dependency Zero-Knowledge Succinct Arithmetic Circuit Compiler, Rank-1 Constraint System (`R1CS`), Quadratic Arithmetic Program (`QAP`) Lagrange interpolator, and Fiat-Shamir polynomial divisibility prover & verifier over $\mathbb{F}_p$ ($p = 2^{31}-1$).

## Capabilities

- **R1CS Arithmetic Circuit Compiler (`Circuit`)**: Builds Rank-1 constraints $(\sum a_i w_i) \cdot (\sum b_i w_i) = (\sum c_i w_i) \pmod p$ over public inputs and secret witnesses.
- **QAP Polynomial Reduction**: Interpolates constraint matrices over $\mathbb{F}_p[X]$ via Lagrange polynomials and computes the exact quotient $H(X) = (A(X)B(X) - C(X)) / Z(X)$.
- **Succinct Non-Interactive Proof (`Prove`, `Verify`)**: Verifies $A(\tau) \cdot B(\tau) - C(\tau) \equiv H(\tau) \cdot Z(\tau) \pmod p$ and transcript commitments in $O(1)$ field operations.
