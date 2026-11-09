# `primitives/mpc` — Zero-Dependency Multi-Party Computation (Beaver-Triple Secret-Shared Arithmetic & Point-and-Permute Yao Garbled Circuits)

`primitives/mpc` provides a 100% pure-Go, zero-dependency Secure Multi-Party Computation engine combining additive secret sharing & Beaver multiplication triples over $\mathbb{F}_{2^{31}-1}$ with Point-and-Permute Yao Garbled Circuits for oblivious boolean circuit evaluation.

## Highlights

- **Beaver-Triple Secret-Shared Arithmetic (`ShareSecret`, `AddShares`, `MultiplyWithBeaverTriple`)**: Evaluates arbitrary arithmetic polynomials $(x + y, c \cdot x, x \cdot y)$ across $N$ mutually distrusting parties without revealing private inputs.
- **Point-and-Permute Yao Garbled Circuits (`GarbledCircuit`, `Garble`, `EvaluateGarbled`)**: Encrypts boolean `AND`, `XOR`, and `OR` gates into 4-entry point-and-permute cipher tables using 128-bit wire labels with opposite select bits for $O(1)$ oblivious gate evaluation.
