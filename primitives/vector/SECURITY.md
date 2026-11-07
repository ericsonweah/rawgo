# Security Policy — `primitives/vector`

- **Dimension Enforcement & Bounded WAL Frames**: Mismatched vector dimensions are rejected with `ErrInvalidDimension`, and WAL frames exceeding `8 MiB` or failing interior CRC32 verification fail closed with `ErrCorruptWAL`.
