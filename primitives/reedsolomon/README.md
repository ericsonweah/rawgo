# `primitives/reedsolomon` — Zero-Dependency Algebraic Coding Theory, Reed-Solomon ($\text{GF}(2^8)$ Berlekamp-Massey Syndrome Decoder, Chien Search & Forney Error Evaluator) & BCH Syndrome Engine

`primitives/reedsolomon` provides a self-contained, zero-dependency implementation of:

1. **Galois Field $\text{GF}(2^8)$ Arithmetic (`0x11d` Primitive Polynomial $x^8 + x^4 + x^3 + x^2 + 1$)**:
   - Constant-table `GFAdd`, `GFMul`, `GFDiv`, `GFPow`, `GFInv`, and polynomial ring operations over $\text{GF}(2^8)[x]$.
2. **Systematic Reed-Solomon Encoder (`EncodeSystematic`)**:
   - Divides message polynomial $m(x) \cdot x^{2t}$ by generator polynomial $g(x) = \prod_{i=0}^{2t-1} (x - \alpha^i)$ to append $2t$ parity bytes.
3. **Berlekamp-Massey Syndrome Decoder, Chien Search & Forney Error Evaluator (`DecodeAndCorrect`)**:
   - Computes syndrome sequence $S_0, \dots, S_{2t-1}$, synthesizes the minimal error-locator polynomial $\Lambda(z)$ via **Berlekamp-Massey**, locates corrupted byte indices via **Chien Search**, and evaluates exact error magnitudes $e_l = \frac{X_l \Omega(X_l^{-1})}{\Lambda'(X_l^{-1})}$ via **Forney's Algorithm** to heal up to $t = \lfloor nsym / 2 \rfloor$ arbitrary unknown symbol corruptions without erasure hints.
