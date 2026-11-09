# `primitives/ipa` — Zero-Dependency Homomorphic Pedersen Vector Commitments, Bulletproofs-Style Recursive Inner-Product Argument (`IPA`) & Bit-Decomposition Range Proof Engine

`primitives/ipa` provides a self-contained, zero-dependency implementation of:

1. **Prime-Order Safe-Prime Subgroup ($\mathbb{G}_q \subset \mathbb{Z}_p^*$) & Independent Basis Generators**:
   - Deterministic derivation of nothing-up-my-sleeve vector generator bases $\mathbf{g} = (g_0, \dots, g_{n-1})$, $\mathbf{h} = (h_0, \dots, h_{n-1})$, binding generator $U$, and blinding generator $B$.
2. **Homomorphic Pedersen Vector Commitment**:
   - $P = \mathbf{g}^{\mathbf{a}} \mathbf{h}^{\mathbf{b}} U^{\langle \mathbf{a}, \mathbf{b} \rangle} \bmod p$.
3. **Bulletproofs-Style Logarithmic $O(\log_2 n)$ Recursive Inner-Product Argument (`ProveInnerProduct` / `VerifyInnerProduct`)**:
   - Halves vector dimension $n \to n/2$ each round via cross-commitments $(L_k, R_k)$, Fiat-Shamir challenges $x_k \in \mathbb{Z}_q^*$, vector folding $\mathbf{a}' = x_k \mathbf{a}_L + x_k^{-1} \mathbf{a}_R$, $\mathbf{b}' = x_k^{-1} \mathbf{b}_L + x_k \mathbf{b}_R$, and generator folding $g'_i = g_{L,i}^{x_k^{-1}} g_{R,i}^{x_k} \bmod p$, $h'_i = h_{L,i}^{x_k} h_{R,i}^{x_k^{-1}} \bmod p$.
4. **Bit-Decomposition Range Proof (`ProveRangeBitDecomposition` / `VerifyRangeBitDecomposition`)**:
   - Proves a committed scalar $v \in [0, 2^n)$ satisfies $\langle \mathbf{b}, (1, 2, 4, \dots, 2^{n-1}) \rangle = v$ with binary bit commitments and a recursive IPA proof.
