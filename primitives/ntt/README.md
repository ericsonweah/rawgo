# `primitives/ntt` — Exact Number-Theoretic Transform (`NTT`) & Cyclotomic Ring Arithmetic

Zero-dependency standalone Go primitive implementing:
- **Radix-2 Cooley-Tukey / Inverse Finite-Field `NTT`** (`NTTInPlace`) with Plancherel/Parseval & round-trip verification.
- **Garner 2-Prime CRT Exact Integer Convolution** (`ConvolveExactCRT`) modulo $P_1 = 998244353$ and $P_2 = 1004535809$.
- **Negacyclic Cyclotomic Ring Multiplication** (`MultiplyNegacyclic`) in $R_q = \mathbb{Z}_q[X]/(X^N + 1)$ via native $\psi$-twisted NTT ($2N \mid q-1$, e.g. FIPS 204 ML-DSA / Dilithium $q = 8380417$, Falcon $q = 12289$) and Garner CRT fallback (ML-KEM / Kyber $q = 3329, N = 256$).
