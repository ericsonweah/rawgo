# `primitives/fhe` — Zero-Dependency Homomorphic Encryption (Paillier Additive & Linear Ciphertext Evaluation) & Confidential Compute Engine

`primitives/fhe` provides a 100% pure-Go, zero-dependency Paillier additive and linear homomorphic encryption engine over $\mathbb{Z}_{N^2}^*$ supporting encrypted addition ($E(m_1) \otimes E(m_2) = E(m_1 + m_2)$), plaintext offset addition ($E(m_1) \oplus k = E(m_1 + k)$), encrypted scalar multiplication ($E(m_1)^k = E(k \cdot m_1)$), signed integer encoding, ciphertext re-randomization, and confidential encrypted tallying.

## Highlights

- **Exact Additive & Linear Homomorphism**: Evaluate sums, weighted linear combinations, and affine transformations directly on ciphertexts without secret-key decryption.
- **Signed Plaintext Encoding**: Transparently maps negative and positive integers into $\mathbb{Z}_N$ around the $N/2$ decision boundary.
- **Ciphertext Unlinkability (`Rerandomize`)**: Blinds any ciphertext with a fresh $r^N \bmod N^2$ factor while preserving the underlying plaintext.
