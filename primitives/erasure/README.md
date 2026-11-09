# `primitives/erasure` — Zero-Dependency Reed-Solomon Erasure Coding, $\text{GF}(2^8)$ Cauchy Matrix & Bitrot-Self-Healing Engine

`primitives/erasure` provides a 100% pure-Go, zero-dependency Reed-Solomon $(k, m)$ erasure coding subsystem over Galois Field $\text{GF}(2^8)$ with systematic Cauchy encoding matrices, Gauss-Jordan matrix inversion, per-shard CRC32/SHA-256 bitrot scrubbing, and automatic self-healing reconstruction.

## Highlights

- **Galois Field $\text{GF}(2^8)$ Arithmetic**: Precomputed logarithm and anti-logarithm tables modulo the primitive polynomial $x^8 + x^4 + x^3 + x^2 + 1$ (`0x11D`).
- **Systematic Cauchy Encoding Matrix**: Top $k \times k$ identity block preserves unencoded data shards; bottom $m \times k$ Cauchy parity block guarantees every square submatrix is invertible.
- **Bitrot Scrubbing & Self-Healing (`Scrub`, `Reconstruct`)**: Detects silent bit flips via per-shard CRC32 + SHA-256 checksums, evicts corrupted shards, inverts the $k \times k$ surviving submatrix over $\text{GF}(2^8)$, and heals both data and parity shards in place.
