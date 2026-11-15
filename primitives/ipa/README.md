# `primitives/ipa` (`v0.2.0`) — Halo-Style IPA Polynomial Commitment Accumulation (`FoldIPA`), Bulletproofs Inner-Product Arguments & Range Proofs

`primitives/ipa` provides a self-contained, zero-dependency implementation of logarithmic Inner-Product Arguments (`IPA`), Halo polynomial commitment opening & recursive accumulation, and bit-decomposition range proofs over safe-prime subgroups $\mathbb{G}_q \subset \mathbb{Z}_p^*$.

## v0.2.0 — Halo-Style Polynomial Commitment Accumulation (`halo_accumulation.go`)

1. **Succinct Challenge Polynomial Opening (`ProveOpeningWithSuccinctChallengePoly`, `SuccinctChallengePoly`)**:
   - Proves polynomial evaluation claims $p(z) = v \pmod q$ against $C = \text{Commit}(p(X)) = \prod_{i=0}^{d-1} G_i^{p_i} \bmod p$ in $\log_2 d$ rounds.
   - Extracts $b(X) = \prod_{j=1}^{\log_2 d} (1 + u_{\log_2 d - j} X^{2^{j-1}})$ satisfying $G_{\text{final}} = \text{Commit}(b(X))$, where `b.EvalSuccinct(z)` evaluates $b(z)$ in **$O(\log_2 d)$ field operations**.
2. **Halo Accumulation Scheme (`AccumulateIPAInstances`, `FoldIPA`, `VerifyAccumulatedIPA`)**:
   - Folds $m$ polynomial opening claims $\{(C_i, z_i, v_i, \pi_i)\}_{i=0}^{m-1}$ via Fiat–Shamir random linear combination $\alpha$ into a single accumulated commitment $C_{\text{acc}} = \prod_{i=0}^{m-1} G_{\text{final},i}^{\alpha^i} \bmod p$ and polynomial witness $b_{\text{acc}}(X) = \sum_{i=0}^{m-1} \alpha^i b_i(X) \bmod q$.
   - Verifies all $m$ openings with $O(m \log d)$ succinct algebraic checks plus **one single $O(d)$ multi-scalar multiplication** (`CommitPolynomial(params, b_acc) == C_acc`) instead of $m$ separate $O(d)$ verifiers.

## v0.1.0 — Pedersen Vector Commitments, Bulletproofs `IPA` & Range Proofs (`ipa.go`)

1. **Prime-Order Safe-Prime Subgroup ($\mathbb{G}_q \subset \mathbb{Z}_p^*$) & Basis Generators (`DefaultIPAParams`)**.
2. **Homomorphic Pedersen Vector Commitment (`CommitPedersenVector`)**: $P = \mathbf{g}^{\mathbf{a}} \mathbf{h}^{\mathbf{b}} U^{\langle \mathbf{a}, \mathbf{b} \rangle} \bmod p$.
3. **Logarithmic $O(\log_2 n)$ Recursive Inner-Product Argument (`ProveInnerProduct`, `VerifyInnerProduct`)**.
4. **Bit-Decomposition Range Proof (`ProveRangeBitDecomposition`, `VerifyRangeBitDecomposition`)**.
