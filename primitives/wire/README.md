# RawGo `primitives/wire`

Zero-dependency binary protocol compiler, schema evolution compatibility verifier, and Cap'n-Proto/FlatBuffers-style indexed zero-copy wire codec.

## Capabilities

- **Indexed Zero-Copy Binary Framing (`EncodeRecord`, `OpenZeroCopyView`)**: `RGWR` binary frame with a sorted tag-offset directory allowing $O(\log F)$ random field access (`GetUint64`, `GetFloat64`, `GetBytes`, `GetString`) directly from the underlying byte slice without full deserialization.
- **Schema Evolution Verifier (`CheckCompatibility`)**: Enforces forward and backward binary wire compatibility across schema versions (detecting wire-type mutations, reserved tag reuse, and unguarded required-field additions/removals).
