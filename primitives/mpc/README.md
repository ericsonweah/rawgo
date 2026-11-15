# `primitives/mpc` (`v0.2.0`) — Maliciously-Secure `SPDZ` Arithmetic MPC, `ECDH-PSI`, Beaver Triples & Yao Garbled Circuits

`primitives/mpc` provides a 100% pure-Go, zero-dependency Secure Multi-Party Computation engine supporting active/maliciously-secure `SPDZ` over $\mathbb{F}_{2^{127}-1}$, Elliptic-Curve Diffie–Hellman Private Set Intersection (`ECDH-PSI`) over NIST P-256, semi-honest Beaver-triple arithmetic over $\mathbb{F}_{2^{31}-1}$, and Point-and-Permute Yao Garbled Circuits.

## v0.2.0 — Active `SPDZ` Engine ($\mathbb{F}_{2^{127}-1}$) & `ECDH-PSI` (`spdz_and_psi.go`)

- **Maliciously-Secure `SPDZ` Arithmetic over Mersenne Prime $\mathbb{F}_{2^{127}-1}$ (`SPDZEngine`)**:
  - 128-bit limb (`math/bits.Mul64`) Mersenne arithmetic modulo $p = 2^{127} - 1$.
  - Additive global MAC key $\alpha = \sum_{k=1}^N \alpha_k \bmod p$ with authenticated secret shares $\langle x \rangle_k = (x_k, m_k)$ maintaining $\sum m_k \equiv \alpha \cdot (\sum x_k) \pmod p$ across `SPDZAdd`, `SPDZSub`, `SPDZScale`, `SPDZAddConst`, and Beaver-triple multiplication (`SPDZGenerateTriples`, `SPDZMultiply`).
  - **Commit-then-Open `SPDZMACCheck`**: Verifies $\sigma = \sum_k \sum_j r_j (\alpha_k \hat{x}_j - m_{j,k}) \equiv 0 \pmod p$ via two-phase SHA-256 commitments before revealing $\sigma_k$, defeating rushing adversaries and catching any share or product tampering with soundness $1 - (2^{127}-1)^{-1}$ (`ErrSPDZMACVerificationFailed`).
  - **Confidential Multiparty Risk Clearing (`ComputeConfidentialNetExposureSPDZ`)**: Computes bilateral/counterparty net positions, quadratic net exposure $\sum \text{Net}_c^2$, and Herfindahl–Hirschman Index (`HHIConcentrationBps`) without revealing individual party books.
- **Elliptic-Curve Diffie–Hellman Private Set Intersection (`RunECDHPrivateSetIntersection`)**:
  - Direct try-and-increment SHA-256 hash-to-P-256 (`HashToP256Point`) without known discrete logarithms + commutative CSPRNG-shuffled blinding $H(x)^a \mapsto H(x)^{ab}$ discovering exact counterparty/trade intersections with zero leakage of non-intersecting elements.

## v0.1.0 — Beaver-Triple Arithmetic ($\mathbb{F}_{2^{31}-1}$) & Yao Garbled Circuits (`mpc.go`)

- **Beaver-Triple Secret-Shared Arithmetic (`ShareSecret`, `AddShares`, `MultiplyWithBeaverTriple`)**: Evaluates arithmetic polynomials $(x + y, c \cdot x, x \cdot y)$ across $N$ parties.
- **Point-and-Permute Yao Garbled Circuits (`GarbledCircuit`, `Garble`, `EvaluateGarbled`)**: Oblivious $O(1)$ gate evaluation over 128-bit wire labels.
