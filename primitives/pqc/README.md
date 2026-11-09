# RawGo `primitives/pqc`

Zero-dependency Post-Quantum Lattice Cryptography engine implementing Module-LWE key encapsulation (`ML-KEM`/Kyber-style over $\mathbb{Z}_{3329}[X]/(X^N+1)$ with Fujisaki-Okamoto CCA transform) and lattice commitment signatures.

## Capabilities

- **Negacyclic Polynomial Ring $\mathbb{Z}_{3329}[X]/(X^N+1)$**: Exact modular polynomial addition, subtraction, negacyclic multiplication (`PolyMul`), and centered binomial noise sampling (`SampleCBD`).
- **CCA-Secure Module-LWE Key Encapsulation (`GenerateKeyPair`, `Encapsulate`, `Decapsulate`)**: Fujisaki-Okamoto transform with implicit rejection on tampered ciphertexts.
- **Post-Quantum Lattice Signatures (`Sign`, `Verify`)**: Deterministic lattice commitment and Fiat-Shamir challenge verification.
