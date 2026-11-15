# RawGo `primitives/oram` (`v0.2.0`)

Zero-dependency Oblivious RAM (`PathORAM` & multi-level `RecursivePathORAM` with authenticated AES-256-GCM bucket storage), statistical access-pattern indistinguishability auditing (`AuditORAMIndistinguishability`), Information-Theoretic Two-Server XOR Private Information Retrieval (`PIR`), and Curtmola Searchable Symmetric Encryption (`SSEIndex`).

## Capabilities

- **Multi-Level Recursive `PathORAM` (`RecursivePathORAM`, `NewRecursivePathORAM`)**: Stefanov et al.'s recursive position-map hierarchy shrinking client storage to an $O(1)$ root map (`ClientPositionMapBytes`) while encrypting and authenticating every server tree bucket via `AES-256-GCM` with node-bound AAD and fresh 96-bit per-eviction nonces (`StashHighWatermark`, `TotalBucketEvictions`, `RecursionDepth`).
- **Statistical Access-Pattern Indistinguishability Audit (`AuditORAMIndistinguishability`)**: Compares server-observed leaf-path transcripts between a skewed hot-key workload (`block 0` read 1,000 times) and a sequential scan (`0..N-1`), computing two-sample Pearson $\chi^2$ and Total Variation Distance (`TVD`) while verifying zero plaintext/block-ID leakage and zero nonce collisions.
- **Single-Tree `PathORAM`, 2-Server XOR PIR & SSE (`v0.1.0` preserved)**: `NewPathORAM`, `GenerateTwoServerPIRQueries`, `AnswerPIRQuery`, `ReconstructPIRBlock`, `NewSSEIndex`, `DeriveSSETrapdoor`, and `SearchTrapdoor`.
