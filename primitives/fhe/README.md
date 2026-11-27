# `primitives/fhe` (`v0.2.0`) — Ring-LWE `BFV` Homomorphic Encryption (Negacyclic `NTT`, CRT SIMD Batching, Gadget Relinearization & Galois Rotations) + Paillier Engine

`primitives/fhe` provides a 100% pure-Go, zero-dependency homomorphic encryption engine combining leveled Ring-LWE Brakerski–Fan–Vercauteren (`BFV`) over $\mathcal{R}_q = \mathbb{Z}_q[X]/(X^N+1)$ with Paillier additive/linear homomorphic encryption over $\mathbb{Z}_{N^2}^*$.

## v0.2.0 — Ring-LWE `BFV` with Negacyclic `NTT`, SIMD Batching, Relinearization & Rotations (`bfv_ntt_simd_relin.go`)

- **Negacyclic $O(N \log N)$ Number-Theoretic Transform (`NTTForward`, `NTTInverse`)**: Hardware-exact `math/bits.Mul64` / `bits.Div64` arithmetic over NTT-friendly primes $q \equiv 1 \pmod{2N}$ and $t \equiv 1 \pmod{2N}$ ($N = 256, 512, \dots$), evaluating at the $N$ odd powers $\{\psi^1, \psi^3, \dots, \psi^{2N-1}\}$ of a primitive $2N$-th root of unity.
- **CRT SIMD Slot Packing (`BFVEncoder`: `EncodeSIMD`, `DecodeSIMD`, `DecodeSIMDSigned`)**: Packs $N$ independent `int64` values modulo $t$ into a single polynomial via $\mathbb{Z}_t[X]/(X^N+1) \cong \mathbb{Z}_t^N$ ordered by Galois orbits $\{5^j \bmod 2N\}$ and $\{-5^j \bmod 2N\}$.
- **Homomorphic Multiplication & Base-$W$ Gadget Relinearization (`BFVKeyGen`, `RelinKey`, `BFVMulRelin`)**: Exact $O(N \log N)$ 3-prime auxiliary NTT + Garner CRT reconstruction of $\lfloor \frac{t}{q}(c_i c'_j) \rceil \bmod q$ with generous noise budget for depth $\ge 2$ SIMD multiplications, relinearizing $(c_0, c_1, c_2) \mapsto (c'_0, c'_1)$.
- **Galois Slot Rotations & Encrypted Portfolio Inner Products (`RotationKeys`, `BFVRotateSlots`, `BFVSwapRows`, `BFVEncryptedSum`, `BFVEncryptedInnerProduct`)**: Applies $X \mapsto X^{5^k \bmod 2N}$ and $X \mapsto X^{2N-1}$ with logarithmic butterfly reductions to compute exact encrypted dot-products $\langle \mathbf{w}, \mathbf{x} \rangle \bmod t$ across all $N$ slots.

## v0.1.0 — Paillier Additive & Linear Homomorphic Encryption (`fhe.go`)

- **Exact Additive & Linear Homomorphism (`Encrypt`, `Decrypt`, `AddCiphertexts`, `ScalarMul`, `LinearCombination`, `Rerandomize`)**: Signed integer encoding around $N/2$ and 1-of-2 binary ballot validity proofs (`EncryptBinaryBallot`, `VerifyBinaryBallot`).
